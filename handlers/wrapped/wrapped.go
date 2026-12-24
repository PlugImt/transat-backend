// Package wrapped sums up a year on the campus: for everybody, and for oneself alone. It only counts what the app
// already keeps. OL'IMT'PE is left out entirely, and so is the bassine game: drinks are nothing to celebrate.
package wrapped

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/handlers/restaurant"
	"github.com/plugimt/transat-backend/utils"
)

// Edition is a year: a calendar one ("2026", out in December) or a school one ("2025-2026", out in June).
type Edition struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Final is false while the year goes on: the numbers still move.
	Final bool `json:"final"`
}

// The first year Transat kept anything.
const firstYear = 2025

func calendar(year int) Edition {
	return Edition{ID: strconv.Itoa(year), Kind: "calendar", Start: time.Date(year, 1, 1, 0, 0, 0, 0, utils.ParisLocation), End: time.Date(year+1, 1, 1, 0, 0, 0, 0, utils.ParisLocation)}
}

func school(year int) Edition {
	return Edition{ID: fmt.Sprintf("%d-%d", year, year+1), Kind: "school", Start: time.Date(year, 9, 1, 0, 0, 0, 0, utils.ParisLocation), End: time.Date(year+1, 9, 1, 0, 0, 0, 0, utils.ParisLocation)}
}

// Editions out at that moment, the latest first.
func Editions(now time.Time) []Edition {
	now = now.In(utils.ParisLocation)
	out := []Edition{}
	for year := now.Year(); year >= firstYear; year-- {
		if out0 := time.Date(year, 12, 1, 0, 0, 0, 0, utils.ParisLocation); !now.Before(out0) {
			out = append(out, calendar(year))
		}
		if out0 := time.Date(year, 6, 1, 0, 0, 0, 0, utils.ParisLocation); !now.Before(out0) && year > firstYear {
			out = append(out, school(year-1))
		}
	}
	for i := range out {
		out[i].Final = !now.Before(out[i].End)
	}
	return out
}

type Named struct {
	ID    int     `json:"id"`
	Name  string  `json:"name"`
	Count float64 `json:"count"`
	Image string  `json:"image,omitempty"`
}

type Campus struct {
	Events       int    `json:"events"`
	TopEvent     *Named `json:"top_event"`
	TopClub      *Named `json:"top_club"`
	Photos       int    `json:"photos"`
	TopAlbum     *Named `json:"top_album"`
	Reviews      int    `json:"reviews"`
	BestDish     *Named `json:"best_dish"`
	ServedDish   *Named `json:"served_dish"`
	Votes        int    `json:"votes"`
	Predictions  int    `json:"predictions"`
	CarpoolKm    int    `json:"carpool_km"`
	Reservations int    `json:"reservations"`
	NewMembers   int    `json:"new_members"`
	Usage        *Usage `json:"usage,omitempty"`
	// Pictures of the year, for the backgrounds.
	Pictures []string `json:"pictures"`
}

type Personal struct {
	Events    int     `json:"events"`
	TopClub   *Named  `json:"top_club"`
	FirstOne  *Named  `json:"first_event"`
	Entries   int     `json:"entries"`
	Reviews   int     `json:"reviews"`
	Average   float64 `json:"average_rating"`
	BestDish  *Named  `json:"best_dish"`
	Photos    int     `json:"photos"`
	Votes     int     `json:"votes"`
	Right     int     `json:"predictions_right"`
	Guesses   int     `json:"predictions"`
	Points    int     `json:"points"`
	CarpoolKm int     `json:"carpool_km"`
	Rides     int     `json:"rides"`
	Hours     int     `json:"reservation_hours"`
	Clubs     int     `json:"clubs"`
	Usage     *Usage  `json:"usage,omitempty"`
	// Pictures one is in, then those of the events one went to.
	Pictures []string `json:"pictures"`
	// Top is the share of people who did at least as much, from 1 to 100; 0 when it means nothing.
	EventsTop  int `json:"events_top"`
	ReviewsTop int `json:"reviews_top"`
	// Profile sums the year up in a word: explorer, foodie, oracle, traveller, maker, voter, regular or discreet.
	Profile string `json:"profile"`
}

type entry struct {
	value Campus
	at    time.Time
}

type Handler struct {
	db   *sql.DB
	now  func() time.Time
	mu   sync.Mutex
	kept map[string]entry
}

func NewHandler(db *sql.DB) *Handler {
	return &Handler{db: db, now: time.Now, kept: map[string]entry{}}
}

// reader runs small queries over a period and remembers the first error. Dates without a zone are in UTC.
type reader struct {
	ctx      context.Context
	db       *sql.DB
	from, to time.Time
	// plain leaves the pictures out: the year before is only there to compare figures.
	plain bool
	err   error
}

func (r *reader) scan(query string, args []any, into ...any) bool {
	if r.err != nil {
		return false
	}
	err := r.db.QueryRowContext(r.ctx, query, append([]any{r.from.UTC(), r.to.UTC()}, args...)...).Scan(into...)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	r.err = err
	return err == nil
}

func (r *reader) count(into *int, query string, args ...any) { r.scan(query, args, into) }

func (r *reader) named(query string, args ...any) *Named {
	var n Named
	if r.scan(query, args, &n.ID, &n.Name, &n.Count) {
		return &n
	}
	return nil
}

// drive is where the gallery finds a photo, a reduced one: under a veil and a sentence, nobody sees the difference.
const drive = `'https://lh3.googleusercontent.com/d/' || %s || '=w720'`

var cover = fmt.Sprintf(drive, "a.cover_photo_id")

const (
	shownAlbum = `a.visibility = 'published' AND a.deleted_at IS NULL AND NOT a.hidden`
	shownPhoto = `x.deleted_at IS NULL AND x.duplicate_of IS NULL AND x.media_type = 'image' AND x.has_thumbnail AND NOT x.is_cover`
)

// illustrate finds a picture for something: the first that gives one.
func (r *reader) illustrate(n *Named, queries ...string) *Named {
	for _, q := range queries {
		if n != nil && n.Image == "" && r.err == nil && !r.plain {
			err := r.db.QueryRowContext(r.ctx, q, n.ID).Scan(&n.Image)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				r.err = err
			}
		}
	}
	return n
}

// The album of an event shows it better than its poster.
var ofEvent = []string{
	`SELECT ` + cover + ` FROM event_albums l JOIN photo_albums a ON a.id_photo_albums = l.album_id WHERE l.id_events = $1 AND a.cover_photo_id IS NOT NULL AND ` + shownAlbum,
	`SELECT COALESCE(picture, '') FROM events WHERE id_events = $1`,
}

const ofClub = `SELECT COALESCE(picture, '') FROM clubs WHERE id_clubs = $1`

func (r *reader) pictures(query string, args ...any) []string {
	out := []string{}
	if r.plain {
		return out
	}
	r.scan(`SELECT COALESCE(array_agg(url), '{}') FROM (`+query+`) p`, args, pq.Array(&out))
	return out
}

func dish(n *Named) *Named {
	if n != nil {
		n.Name = restaurant.DishName(n.Name)
	}
	return n
}

const during = ` >= $1 AND %s < $2`

func in(column string) string { return column + fmt.Sprintf(during, column) }

func (h *Handler) campus(ctx context.Context, e Edition, plain bool) (Campus, error) {
	key := fmt.Sprint(e.ID, plain)
	h.mu.Lock()
	if k, ok := h.kept[key]; ok && h.now().Sub(k.at) < time.Hour {
		h.mu.Unlock()
		return k.value, nil
	}
	h.mu.Unlock()
	r := &reader{ctx: ctx, db: h.db, from: e.Start, to: e.End, plain: plain}
	var c Campus
	// Only what already happened: next week's party is not part of the year yet.
	past := in("e.start_date") + ` AND e.start_date < now()`
	r.count(&c.Events, `SELECT count(*) FROM events e WHERE `+past)
	c.TopEvent = r.named(`SELECT e.id_events, e.name, count(*) FROM events e JOIN events_attendents a ON a.id_events = e.id_events WHERE ` + past + ` GROUP BY e.id_events ORDER BY count(*) DESC, e.id_events LIMIT 1`)
	c.TopClub = r.named(`SELECT c.id_clubs, c.name, count(*) FROM events e JOIN clubs c ON c.id_clubs = e.id_club WHERE ` + past + ` GROUP BY c.id_clubs ORDER BY count(*) DESC, c.id_clubs LIMIT 1`)
	albums := `a.visibility = 'published' AND a.deleted_at IS NULL AND NOT a.hidden AND a.parent_album_id IS NULL AND a.photo_count > 0 AND ` + in("a.event_date")
	r.count(&c.Photos, `SELECT COALESCE(sum(a.photo_count), 0) FROM photo_albums a WHERE `+albums)
	c.TopAlbum = r.named(`SELECT a.id_photo_albums, a.title, a.photo_count FROM photo_albums a WHERE ` + albums + ` ORDER BY a.photo_count DESC, a.id_photo_albums LIMIT 1`)
	r.illustrate(c.TopEvent, ofEvent...)
	r.illustrate(c.TopClub, ofClub)
	r.illustrate(c.TopAlbum, `SELECT `+cover+` FROM photo_albums a WHERE a.id_photo_albums = $1 AND a.cover_photo_id IS NOT NULL`)
	// The cover of the ten biggest albums, then two more pictures of each: always the same ones.
	c.Pictures = r.pictures(`WITH big AS (SELECT a.id_photo_albums, a.cover_photo_id, a.photo_count FROM photo_albums a WHERE ` + albums + ` ORDER BY a.photo_count DESC, a.id_photo_albums LIMIT 10)
		SELECT url FROM (
			SELECT 0 AS turn, a.photo_count AS size, ` + cover + ` AS url FROM big a WHERE a.cover_photo_id IS NOT NULL
			UNION ALL SELECT y.turn, a.photo_count, ` + fmt.Sprintf(drive, "y.drive_file_id") + ` FROM big a CROSS JOIN LATERAL (
				SELECT x.drive_file_id, row_number() OVER (ORDER BY md5(x.drive_file_id)) AS turn FROM photos x
				WHERE x.album_id = a.id_photo_albums AND x.drive_file_id IS DISTINCT FROM a.cover_photo_id AND ` + shownPhoto + ` ORDER BY md5(x.drive_file_id) LIMIT 2) y
		) z ORDER BY turn, size DESC LIMIT 24`)
	r.count(&c.Reviews, `SELECT count(*) FROM restaurant_articles_notes n WHERE `+in("n.date"))
	// A dish needs a few opinions to be the favourite of the campus.
	c.BestDish = dish(r.named(`SELECT a.id_restaurant_articles, a.name, round(avg(n.note), 1) FROM restaurant_articles_notes n JOIN restaurant_articles a USING (id_restaurant_articles)
		WHERE ` + in("n.date") + ` GROUP BY a.id_restaurant_articles, a.name HAVING count(*) >= 5 ORDER BY avg(n.note) DESC, count(*) DESC LIMIT 1`))
	c.ServedDish = dish(r.named(`SELECT a.id_restaurant_articles, a.name, count(DISTINCT m.date_served) FROM restaurant_meals m JOIN restaurant_articles a USING (id_restaurant_articles)
		WHERE ` + in("m.date_served") + ` GROUP BY a.id_restaurant_articles, a.name ORDER BY count(DISTINCT m.date_served) DESC, a.name LIMIT 1`))
	r.count(&c.Votes, `SELECT count(DISTINCT (o.id_poll, v.email)) FROM poll_votes v JOIN poll_options o ON o.id = v.id_option WHERE `+in("v.voted_at"))
	r.count(&c.Predictions, `SELECT count(*) FROM prediction_bets b WHERE `+in("b.placed_at"))
	// Kilometres nobody had to drive on their own: the way, once per passenger.
	r.count(&c.CarpoolKm, `SELECT COALESCE(sum(t.distance::bigint * q.seats) / 1000, 0)::int FROM carpool_trips t JOIN carpool_requests q ON q.id_trip = t.id AND q.status = 'accepted'
		WHERE t.cancelled_at IS NULL AND t.departs_at < now() AND `+in("t.departs_at"))
	r.count(&c.Reservations, `SELECT count(*) FROM reservation s WHERE s.start_date < now() AND `+in("s.start_date"))
	r.count(&c.NewMembers, `SELECT count(*) FROM newf n WHERE n.email <> 'deleted-account@transat.invalid' AND `+in("n.creation_date"))
	c.Usage = r.campusUsage()
	if r.err != nil {
		return c, r.err
	}
	if before := lastYear(e, h.now()); before != nil && c.Usage != nil && !plain {
		var err error
		if c.Usage.Versus, err = h.versus(ctx, e, *before, `SELECT count(DISTINCT u.email) FROM app_usage u WHERE `+usageDays); err != nil {
			return c, err
		}
	}
	h.mu.Lock()
	h.kept[key] = entry{c, h.now()}
	h.mu.Unlock()
	return c, nil
}

func (h *Handler) personal(ctx context.Context, e Edition, who string, plain bool) (Personal, error) {
	r := &reader{ctx: ctx, db: h.db, from: e.Start, to: e.End, plain: plain}
	var p Personal
	mine := `events e JOIN events_attendents a ON a.id_events = e.id_events AND a.email = $3 WHERE e.start_date < now() AND ` + in("e.start_date")
	r.count(&p.Events, `SELECT count(*) FROM `+mine, who)
	p.FirstOne = r.named(`SELECT e.id_events, e.name, 1 FROM `+mine+` ORDER BY e.start_date LIMIT 1`, who)
	p.TopClub = r.named(`SELECT c.id_clubs, c.name, count(*) FROM clubs c JOIN events x ON x.id_club = c.id_clubs JOIN (SELECT e.id_events FROM `+mine+`) m ON m.id_events = x.id_events
		GROUP BY c.id_clubs ORDER BY count(*) DESC, c.id_clubs LIMIT 1`, who)
	r.illustrate(p.FirstOne, ofEvent...)
	r.illustrate(p.TopClub, ofClub)
	r.count(&p.Entries, `SELECT count(*) FROM event_tickets t WHERE t.email = $3 AND `+in("t.scanned_at"), who)
	r.scan(`SELECT count(*), COALESCE(round(avg(n.note), 1), 0) FROM restaurant_articles_notes n WHERE n.email = $3 AND `+in("n.date"), []any{who}, &p.Reviews, &p.Average)
	p.BestDish = dish(r.named(`SELECT a.id_restaurant_articles, a.name, n.note FROM restaurant_articles_notes n JOIN restaurant_articles a USING (id_restaurant_articles)
		WHERE n.email = $3 AND n.note >= 4 AND `+in("n.date")+` ORDER BY n.note DESC, n.date DESC LIMIT 1`, who))
	// Only for those who asked to find the photos they are in.
	r.count(&p.Photos, `SELECT count(DISTINCT f.drive_file_id) FROM face_matches f JOIN photos x ON x.drive_file_id = f.drive_file_id WHERE f.email = $3 AND f.rejected_at IS NULL AND `+in("x.taken_at"), who)
	p.Pictures = r.pictures(`SELECT url FROM (
			(SELECT 0 AS turn, md5(x.drive_file_id) AS key, `+fmt.Sprintf(drive, "x.drive_file_id")+` AS url FROM photos x JOIN photo_albums a ON a.id_photo_albums = x.album_id AND `+shownAlbum+`
				WHERE `+shownPhoto+` AND `+in("x.taken_at")+` AND EXISTS (SELECT 1 FROM face_matches f WHERE f.drive_file_id = x.drive_file_id AND f.email = $3 AND f.rejected_at IS NULL)
				ORDER BY md5(x.drive_file_id) LIMIT 12)
			UNION ALL (SELECT 1, md5(a.cover_photo_id), `+cover+` FROM event_albums l JOIN photo_albums a ON a.id_photo_albums = l.album_id AND a.cover_photo_id IS NOT NULL AND `+shownAlbum+`
				WHERE l.id_events IN (SELECT e.id_events FROM `+mine+`) LIMIT 12)
		) z ORDER BY turn, key LIMIT 16`, who)
	r.count(&p.Votes, `SELECT count(DISTINCT o.id_poll) FROM poll_votes v JOIN poll_options o ON o.id = v.id_option WHERE v.email = $3 AND `+in("v.voted_at"), who)
	r.scan(`SELECT count(*), count(*) FILTER (WHERE b.id_option = p.result), COALESCE(sum(p.points) FILTER (WHERE b.id_option = p.result), 0)
		FROM prediction_bets b JOIN predictions p ON p.id = b.id_prediction WHERE b.email = $3 AND p.result IS NOT NULL AND `+in("p.resolved_at"), []any{who}, &p.Guesses, &p.Right, &p.Points)
	r.scan(`SELECT count(*), COALESCE(sum(t.distance::bigint) / 1000, 0)::int FROM carpool_trips t WHERE t.cancelled_at IS NULL AND t.departs_at < now() AND `+in("t.departs_at")+`
		AND (EXISTS (SELECT 1 FROM carpool_requests q WHERE q.id_trip = t.id AND q.status = 'accepted' AND (q.email = $3 OR t.driver = $3)))`, []any{who}, &p.Rides, &p.CarpoolKm)
	r.count(&p.Hours, `SELECT COALESCE(sum(extract(epoch FROM LEAST(s.end_date, s.start_date + interval '1 day') - s.start_date)) / 3600, 0)::int FROM reservation s WHERE s.email = $3 AND s.start_date < now() AND `+in("s.start_date"), who)
	r.count(&p.Clubs, `SELECT count(*) FROM clubs_members WHERE email = $3 AND $1::timestamptz < $2::timestamptz`, who)
	top := func(from string, have int) (share int) {
		if have > 0 {
			r.scan(`SELECT CASE WHEN count(*) < 10 THEN 0 ELSE GREATEST(1, round(100.0 * count(*) FILTER (WHERE n >= $3) / count(*)))::int END FROM (`+from+`) x`, []any{have}, &share)
		}
		return share
	}
	p.EventsTop = top(`SELECT count(*) AS n FROM events_attendents a JOIN events e ON e.id_events = a.id_events WHERE e.start_date < now() AND `+in("e.start_date")+` GROUP BY a.email`, p.Events)
	p.ReviewsTop = top(`SELECT count(*) AS n FROM restaurant_articles_notes n WHERE `+in("n.date")+` GROUP BY n.email`, p.Reviews)
	p.Usage = r.usage(who)
	if p.Usage != nil {
		p.Usage.Top = top(`SELECT sum(u.seconds) AS n FROM app_usage u WHERE `+usageDays+` GROUP BY u.email`, p.Usage.Seconds)
	}
	p.Profile = Portrait(p)
	if before := lastYear(e, h.now()); r.err == nil && before != nil && p.Usage != nil && !plain {
		p.Usage.Versus, r.err = h.versus(ctx, e, *before, `SELECT count(*) FROM app_usage u WHERE u.email = $3 AND `+usageDays, who)
	}
	return p, r.err
}

// lastYear is the same period a year before, stopping at the same date while the year goes on; nil when Transat did
// not exist for all of it.
func lastYear(e Edition, now time.Time) *Edition {
	b := calendar(e.Start.Year() - 1)
	if e.Kind == "school" {
		b = school(e.Start.Year() - 1)
	}
	if b.Start.Before(calendar(firstYear).Start) {
		return nil
	}
	if same := now.AddDate(-1, 0, 0); same.Before(b.End) {
		b.End = same
	}
	return &b
}

// Portrait picks what stands out in a year, each habit measured against what is already a lot of it.
func Portrait(p Personal) string {
	best, name := 0.3, "discreet"
	days := 0
	if p.Usage != nil {
		days = p.Usage.Days
	}
	for _, x := range []struct {
		name  string
		value float64
	}{
		{"explorer", float64(p.Events) / 15}, {"foodie", float64(p.Reviews) / 25}, {"oracle", float64(p.Right) / 6},
		{"traveller", float64(p.Rides) / 6}, {"maker", float64(p.Hours) / 25}, {"voter", float64(p.Votes) / 10}, {"regular", float64(days) / 250},
	} {
		if x.value > best {
			best, name = x.value, x.name
		}
	}
	return name
}

// List returns the editions that are out: GET /wrapped.
func (h *Handler) List(c *fiber.Ctx) error { return c.JSON(Editions(h.now())) }

var editionID = regexp.MustCompile(`^\d{4}(-\d{4})?$`)

// Get returns an edition, the campus's and the caller's own, which nobody else can ask for: GET /wrapped/:edition.
func (h *Handler) Get(c *fiber.Ctx) error {
	id := c.Params("edition")
	if !editionID.MatchString(id) {
		return campus.NotFound(c)
	}
	for _, e := range Editions(h.now()) {
		if e.ID != id {
			continue
		}
		all, err := h.campus(c.UserContext(), e, false)
		if err != nil {
			return campus.ServerError(c, "wrapped", err)
		}
		me, err := h.personal(c.UserContext(), e, campus.Email(c), false)
		if err != nil {
			return campus.ServerError(c, "wrapped", err)
		}
		out := fiber.Map{"edition": e, "campus": all, "me": me}
		if before := lastYear(e, h.now()); before != nil {
			was, err := h.campus(c.UserContext(), *before, true)
			if err != nil {
				return campus.ServerError(c, "wrapped", err)
			}
			mine, err := h.personal(c.UserContext(), *before, campus.Email(c), true)
			if err != nil {
				return campus.ServerError(c, "wrapped", err)
			}
			out["previous"] = fiber.Map{"edition": before, "campus": was, "me": mine}
		}
		return c.JSON(out)
	}
	return campus.NotFound(c)
}
