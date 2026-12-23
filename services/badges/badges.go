// Package badges works out the badges of people from what they did on the campus. There is none about alcohol (the
// bassine game, the bar) nor about OL'IMT'PE, on purpose.
package badges

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/lib/pq"
)

const MaxFeatured = 4

// Badge has one to three levels, reached at these counts. The app owns the wording and the pictures.
type Badge struct {
	ID     string
	Levels []int
	// count is SQL for one number about the person $1.
	count string
}

var Catalog = []Badge{
	{"pioneer", []int{1}, `SELECT (id_newf <= 100)::int FROM newf WHERE email = $1`},
	{"club_leader", []int{1}, `SELECT count(*) FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles JOIN clubs c ON r.name = lower(replace(c.name, ' ', '')) || '_respo' WHERE nr.email = $1`},
	{"identity", []int{1}, `SELECT count(*) FROM newf n JOIN user_profiles p ON p.email = n.email WHERE n.email = $1 AND COALESCE(n.profile_picture, '') <> '' AND p.bio <> '' AND cardinality(p.interests) >= 3`},
	{"critic", []int{10, 30, 75}, `SELECT count(*) FROM restaurant_articles_notes WHERE email = $1`},
	{"curious", []int{5, 15, 40}, `SELECT count(*) FROM events_attendents a JOIN events e ON e.id_events = a.id_events WHERE a.email = $1 AND e.start_date < now()`},
	{"present", []int{1, 5, 15}, `SELECT count(*) FROM event_tickets WHERE email = $1 AND scanned_at IS NOT NULL`},
	{"organizer", []int{1, 5, 15}, `SELECT count(*) FROM events WHERE creator = $1 AND end_date < now()`},
	{"member", []int{1, 3, 6}, `SELECT count(*) FROM clubs_members WHERE email = $1`},
	{"voter", []int{3, 10, 30}, `SELECT count(DISTINCT o.id_poll) FROM poll_votes v JOIN poll_options o ON o.id = v.id_option WHERE v.email = $1`},
	{"oracle", []int{1, 5, 20}, `SELECT count(*) FROM prediction_bets b JOIN predictions p ON p.id = b.id_prediction WHERE b.email = $1 AND b.id_option = p.result`},
	{"driver", []int{1, 5, 20}, `SELECT count(*) FROM carpool_trips t WHERE t.driver = $1 AND t.cancelled_at IS NULL AND t.departs_at < now()
		AND EXISTS (SELECT 1 FROM carpool_requests r WHERE r.id_trip = t.id AND r.status = 'accepted')`},
	{"rider", []int{1, 5, 20}, `SELECT count(*) FROM carpool_requests r JOIN carpool_trips t ON t.id = r.id_trip WHERE r.email = $1 AND r.status = 'accepted' AND t.cancelled_at IS NULL AND t.departs_at < now()`},
	{"borrower", []int{1, 10, 40}, `SELECT count(*) FROM reservation WHERE email = $1 AND start_date < now()`},
	{"veteran", []int{1, 2, 3}, `SELECT extract(year FROM age(now(), creation_date))::int FROM newf WHERE email = $1`},
}

// Find returns a badge of the catalogue by its id.
func Find(id string) *Badge {
	for i := range Catalog {
		if Catalog[i].ID == id {
			return &Catalog[i]
		}
	}
	return nil
}

// Level reached with a count, 0 for none.
func (b Badge) Level(count int) int {
	n := 0
	for _, need := range b.Levels {
		if count >= need {
			n++
		}
	}
	return n
}

// Progress of somebody on one badge.
type Progress struct {
	ID     string `json:"id"`
	Count  int    `json:"count"`
	Level  int    `json:"level"`
	Levels []int  `json:"levels"`
	// New is true until the person has been shown that they reached this level.
	New        bool       `json:"new"`
	UnlockedAt *time.Time `json:"unlocked_at"`
}

// Update counts everything again and keeps what is newly reached: badges already earned before this existed too.
func Update(ctx context.Context, db *sql.DB, email string) ([]Progress, error) {
	out := make([]Progress, len(Catalog))
	at := map[string]*Progress{}
	for i, b := range Catalog {
		out[i] = Progress{ID: b.ID, Levels: b.Levels}
		at[b.ID] = &out[i]
		if err := db.QueryRowContext(ctx, b.count, email).Scan(&out[i].Count); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if level := b.Level(out[i].Count); level > 0 {
			if _, err := db.ExecContext(ctx, `INSERT INTO user_badges (email, badge, level) VALUES ($1, $2, $3)
				ON CONFLICT (email, badge) DO UPDATE SET level = EXCLUDED.level, unlocked_at = now() WHERE user_badges.level < EXCLUDED.level`, email, b.ID, level); err != nil {
				return nil, err
			}
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT badge, level, unlocked_at, seen_level < level FROM user_badges WHERE email = $1`, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var level int
		var when time.Time
		var fresh bool
		if err := rows.Scan(&id, &level, &when, &fresh); err != nil {
			return nil, err
		}
		if p := at[id]; p != nil {
			p.Level, p.UnlockedAt, p.New = min(level, len(p.Levels)), &when, fresh
		}
	}
	return out, rows.Err()
}

// Seen records that the person was shown their new badges.
func Seen(ctx context.Context, db *sql.DB, email string) error {
	_, err := db.ExecContext(ctx, `UPDATE user_badges SET seen_level = level WHERE email = $1`, email)
	return err
}

// Shown is a badge on a profile.
type Shown struct {
	ID    string `json:"id"`
	Level int    `json:"level"`
}

// Featured returns the badges somebody puts forward: those they chose, else their best ones.
func Featured(ctx context.Context, db *sql.DB, email string) ([]Shown, error) {
	var chosen []string
	var decided bool
	err := db.QueryRowContext(ctx, `SELECT featured_badges, featured_badges IS NOT NULL FROM user_profiles WHERE email = $1`, email).Scan(pq.Array(&chosen), &decided)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT badge, level FROM user_badges WHERE email = $1`, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	levels := map[string]int{}
	for rows.Next() {
		var id string
		var level int
		if err := rows.Scan(&id, &level); err != nil {
			return nil, err
		}
		if Find(id) != nil {
			levels[id] = level
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Shown{}
	if decided {
		for _, id := range chosen {
			if l := levels[id]; l > 0 {
				out = append(out, Shown{id, l})
			}
		}
		return out, nil
	}
	for _, b := range Catalog {
		if l := levels[b.ID]; l > 0 {
			out = append(out, Shown{b.ID, l})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Level > out[j].Level })
	return out[:min(len(out), MaxFeatured)], nil
}

// Choose sets the badges put forward. Those not earned are left out.
func Choose(ctx context.Context, db *sql.DB, email string, ids []string) error {
	seen := map[string]bool{}
	kept := []string{}
	for _, id := range ids {
		if Find(id) != nil && !seen[id] && len(kept) < MaxFeatured {
			seen[id] = true
			kept = append(kept, id)
		}
	}
	_, err := db.ExecContext(ctx, `INSERT INTO user_profiles (email, featured_badges) VALUES ($1, $2) ON CONFLICT (email) DO UPDATE SET featured_badges = EXCLUDED.featured_badges`, email, pq.Array(kept))
	return err
}
