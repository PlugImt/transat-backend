// Package eventalbums links events to their photo albums, and tells the people interested in an event that its
// photos are out, once.
package eventalbums

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/lib/pq"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// sure is the similarity from which a link is made without asking anybody.
const sure = 0.6

// tooOld: photos published this long after an event are not worth a notification.
const tooOld = 60 * 24 * time.Hour

var words = regexp.MustCompile(`[a-z0-9]+`)

// Words that say nothing about which event it is.
var empty = map[string]bool{"de": true, "du": true, "des": true, "la": true, "le": true, "les": true, "l": true, "d": true, "a": true, "au": true,
	"aux": true, "et": true, "en": true, "un": true, "une": true, "the": true, "of": true, "photo": true, "photos": true, "soiree": true, "imt": true, "nantes": true, "x": true}

func tokens(name string) map[string]bool {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	plain, _, err := transform.String(t, strings.ToLower(name))
	if err != nil {
		plain = strings.ToLower(name)
	}
	out := map[string]bool{}
	for _, w := range words.FindAllString(plain, -1) {
		// Numbers are dates or years: the date is compared apart.
		if !empty[w] && strings.Trim(w, "0123456789") != "" {
			out[w] = true
		}
	}
	return out
}

// Similarity of two names, from 0 to 1: the share of the shorter name's words found in the other.
func Similarity(a, b string) float64 {
	x, y := tokens(a), tokens(b)
	if len(x) == 0 || len(y) == 0 {
		return 0
	}
	common := 0
	for w := range x {
		if y[w] {
			common++
		}
	}
	return float64(common) / float64(min(len(x), len(y)))
}

// Album is a candidate, or the album of an event.
type Album struct {
	ID         int     `json:"id"`
	Title      string  `json:"title"`
	EventDate  *string `json:"event_date"`
	PhotoCount int     `json:"photo_count"`
	score      float64
}

type State struct {
	Album *Album `json:"album"`
	// Source is "auto" when nobody chose the album.
	Source      string  `json:"source"`
	Suggestions []Album `json:"suggestions"`
}

const shown = `a.visibility = 'published' AND a.deleted_at IS NULL AND NOT a.hidden AND a.photo_count > 0 AND a.parent_album_id IS NULL`

// candidates are the albums dated within a day of the event (parties end after midnight), best names first.
func candidates(ctx context.Context, db *sql.DB, event int) ([]Album, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT a.id_photo_albums, a.title, to_char(a.event_date, 'YYYY-MM-DD'), a.photo_count, e.name
		FROM events e JOIN photo_albums a ON a.event_date BETWEEN (e.start_date AT TIME ZONE 'UTC' AT TIME ZONE 'Europe/Paris')::date - 1
			AND (e.end_date AT TIME ZONE 'UTC' AT TIME ZONE 'Europe/Paris')::date + 1
		WHERE e.id_events = $1 AND `+shown+`
		ORDER BY abs(a.event_date - (e.start_date AT TIME ZONE 'UTC' AT TIME ZONE 'Europe/Paris')::date), a.id_photo_albums`, event)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Album{}
	for rows.Next() {
		var a Album
		var name string
		if err := rows.Scan(&a.ID, &a.Title, &a.EventDate, &a.PhotoCount, &name); err != nil {
			return nil, err
		}
		a.score = Similarity(name, a.Title)
		out = append(out, a)
	}
	// Stable insertion by score keeps the closest dates first among equals.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].score > out[j-1].score; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, rows.Err()
}

// guess is the album that is surely the event's: a close name, and no other as close.
func guess(list []Album) *Album {
	if len(list) == 0 || list[0].score < sure || (len(list) > 1 && list[1].score == list[0].score) {
		return nil
	}
	return &list[0]
}

// Get returns the album of an event. Suggestions are for its organizers.
func Get(ctx context.Context, db *sql.DB, event int, suggest bool) (State, error) {
	st := State{Suggestions: []Album{}}
	var album sql.NullInt64
	var a Album
	var title, date sql.NullString
	var count sql.NullInt64
	err := db.QueryRowContext(ctx, `
		SELECT l.source, l.album_id, a.title, to_char(a.event_date, 'YYYY-MM-DD'), a.photo_count
		FROM event_albums l LEFT JOIN photo_albums a ON a.id_photo_albums = l.album_id AND a.visibility = 'published' AND a.deleted_at IS NULL AND NOT a.hidden
		WHERE l.id_events = $1`, event).Scan(&st.Source, &album, &title, &date, &count)
	decided := err == nil
	if err != nil && err != sql.ErrNoRows {
		return st, err
	}
	if album.Valid && title.Valid {
		a.ID, a.Title, a.PhotoCount = int(album.Int64), title.String, int(count.Int64)
		if date.Valid {
			a.EventDate = &date.String
		}
		st.Album = &a
	}
	if decided && !suggest {
		return st, nil
	}
	list, err := candidates(ctx, db, event)
	if err != nil {
		return st, err
	}
	if !decided {
		st.Album, st.Source = guess(list), "auto"
	}
	if suggest {
		for _, c := range list {
			if len(st.Suggestions) < 8 && (st.Album == nil || st.Album.ID != c.ID) {
				st.Suggestions = append(st.Suggestions, c)
			}
		}
	}
	return st, nil
}

type Announcer interface {
	Announce(ctx context.Context, a services.Announcement) (push.EnqueueResult, error)
}

// Published is called when an album is ready to be announced: the events it surely belongs to are linked to it and
// the people interested are told.
func Published(ctx context.Context, db *sql.DB, announce Announcer, album int) error {
	rows, err := db.QueryContext(ctx, `
		SELECT e.id_events FROM events e JOIN photo_albums a ON a.id_photo_albums = $1
			AND a.event_date BETWEEN (e.start_date AT TIME ZONE 'UTC' AT TIME ZONE 'Europe/Paris')::date - 1 AND (e.end_date AT TIME ZONE 'UTC' AT TIME ZONE 'Europe/Paris')::date + 1
		UNION SELECT id_events FROM event_albums WHERE album_id = $1`, album)
	if err != nil {
		return err
	}
	var events []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		events = append(events, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range events {
		st, err := Get(ctx, db, id, false)
		if err != nil {
			return err
		}
		if st.Album == nil || st.Album.ID != album {
			continue
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO event_albums (id_events, album_id, source) VALUES ($1, $2, 'auto') ON CONFLICT (id_events) DO NOTHING`, id, album); err != nil {
			return err
		}
		if err := tell(ctx, db, announce, id); err != nil {
			return err
		}
	}
	return nil
}

// Set is the organizers' choice; album 0 says the event has none of the guessed albums.
func Set(ctx context.Context, db *sql.DB, announce Announcer, event, album int) error {
	var id any
	if album > 0 {
		id = album
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO event_albums (id_events, album_id, source) VALUES ($1, $2, 'manual')
		ON CONFLICT (id_events) DO UPDATE SET album_id = EXCLUDED.album_id, source = 'manual', updated_at = now()`, event, id); err != nil {
		return err
	}
	if album == 0 {
		return nil
	}
	return tell(ctx, db, announce, event)
}

// tell announces the photos of an event, the first time only. People who follow every album already got the
// general announcement and are left out.
func tell(ctx context.Context, db *sql.DB, announce Announcer, event int) error {
	var name, title string
	var album int64
	var ended time.Time
	err := db.QueryRowContext(ctx, `
		UPDATE event_albums l SET notified_at = now() FROM events e, photo_albums a
		WHERE l.id_events = $1 AND l.notified_at IS NULL AND e.id_events = l.id_events AND a.id_photo_albums = l.album_id AND `+shown+`
		RETURNING e.name, a.title, a.id_photo_albums, e.end_date`, event).Scan(&name, &title, &album, &ended)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if announce == nil || time.Since(ended) > tooOld {
		return nil
	}
	var emails []string
	if err := db.QueryRowContext(ctx, `
		SELECT COALESCE(array_agg(DISTINCT x.email), '{}') FROM (SELECT email FROM events_attendents WHERE id_events = $1
			UNION SELECT email FROM event_tickets WHERE id_events = $1 AND status = 'valid') x
		WHERE NOT EXISTS (SELECT 1 FROM notifications nt JOIN services s ON s.id_services = nt.id_services WHERE nt.email = x.email AND s.name = 'PHOTOS')`, event).
		Scan(pq.Array(&emails)); err != nil {
		return err
	}
	if len(emails) == 0 {
		return nil
	}
	_, err = announce.Announce(ctx, services.Announcement{
		Kind: "event_photos", Category: models.NotificationEventPhotos, DedupeKey: fmt.Sprintf("event_photos:%d", event),
		Audience: push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceUsers, Emails: emails}},
		Compose: func(_ string, l *i18n.Localizer) (string, string) {
			return name, appI18n.Localize(l, "event_photos_notification.message", "The photos are out!", nil)
		},
		Navigation: models.PhotoAlbumNavigation(album, title),
	})
	if err != nil {
		// Not queued: the next call may try again.
		_, _ = db.ExecContext(ctx, `UPDATE event_albums SET notified_at = NULL WHERE id_events = $1`, event)
	}
	return err
}
