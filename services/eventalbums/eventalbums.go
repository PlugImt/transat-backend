// Package eventalbums links events to their photo albums, and tells the people interested in an event that its
// photos are out, once.
package eventalbums

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lib/pq"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
)

// tooOld: photos published this long after an event are not worth a notification.
const tooOld = 60 * 24 * time.Hour

// Album is a candidate, or the album of an event.
type Album struct {
	ID         int     `json:"id"`
	Title      string  `json:"title"`
	EventDate  *string `json:"event_date"`
	PhotoCount int     `json:"photo_count"`
	// Match is how sure the link is, in percent; absent when somebody chose the album.
	Match *int `json:"match,omitempty"`
}

type State struct {
	Album *Album `json:"album"`
	// Source is "auto" when nobody chose the album.
	Source      string  `json:"source"`
	Suggestions []Album `json:"suggestions"`
}

const shown = `a.visibility = 'published' AND a.deleted_at IS NULL AND NOT a.hidden AND a.photo_count > 0 AND a.parent_album_id IS NULL`

// albums reads those which may belong to the event, or to any event when it is 0.
func albums(ctx context.Context, db *sql.DB, event int) ([]Shots, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT a.id_photo_albums, a.title, a.photo_count, a.event_date, a.first_taken_at, a.last_taken_at FROM photo_albums a
		WHERE `+shown+` AND ($1 = 0 OR EXISTS (SELECT 1 FROM events e WHERE e.id_events = $1
			AND (a.event_date BETWEEN e.start_date::date - 2 AND COALESCE(e.end_date, e.start_date)::date + 2
				OR (a.first_taken_at < COALESCE(e.end_date, e.start_date) AT TIME ZONE 'UTC' + interval '1 day' AND a.last_taken_at > e.start_date AT TIME ZONE 'UTC' - interval '1 day'))))
		ORDER BY a.id_photo_albums`, event)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Shots
	for rows.Next() {
		var a Shots
		var day, first, last sql.NullTime
		if err := rows.Scan(&a.ID, &a.Title, &a.Count, &day, &first, &last); err != nil {
			return nil, err
		}
		a.Day, a.First, a.Last = day.Time, first.Time, last.Time
		out = append(out, a)
	}
	return out, rows.Err()
}

func parties(ctx context.Context, db *sql.DB, event int) ([]Party, error) {
	rows, err := db.QueryContext(ctx, `SELECT id_events, name, start_date, end_date FROM events
		WHERE ($1 = 0 OR id_events = $1) AND start_date < now() AT TIME ZONE 'UTC' + interval '1 day' ORDER BY id_events`, event)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Party
	for rows.Next() {
		var p Party
		var end sql.NullTime
		if err := rows.Scan(&p.ID, &p.Name, &p.Start, &end); err != nil {
			return nil, err
		}
		p.End = end.Time
		out = append(out, p)
	}
	return out, rows.Err()
}

// linking keeps two passes from undoing each other.
var linking sync.Mutex

// LinkAll links every event, old ones too, to the album that is surely its own. What the organizers chose is never
// touched. Nobody is told: see Published.
func LinkAll(ctx context.Context, db *sql.DB) error {
	linking.Lock()
	defer linking.Unlock()
	events, err := parties(ctx, db, 0)
	if err != nil {
		return err
	}
	list, err := albums(ctx, db, 0)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT id_events, COALESCE(album_id, 0), source = 'manual' FROM event_albums`)
	if err != nil {
		return err
	}
	chosen, taken, before := map[int]bool{}, map[int]bool{}, map[int]int{}
	for rows.Next() {
		var event, album int
		var manual bool
		if err := rows.Scan(&event, &album, &manual); err != nil {
			rows.Close()
			return err
		}
		if manual {
			chosen[event], taken[album] = true, true
		} else {
			before[event] = album
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	events = slices.DeleteFunc(events, func(p Party) bool { return chosen[p.ID] })
	list = slices.DeleteFunc(list, func(a Shots) bool { return taken[a.ID] })
	links := Links(events, list)
	for event := range before {
		if _, still := links[event]; !still {
			if _, err := db.ExecContext(ctx, `DELETE FROM event_albums WHERE id_events = $1 AND source = 'auto'`, event); err != nil {
				return err
			}
		}
	}
	for event, l := range links {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO event_albums (id_events, album_id, source, match) SELECT id_events, $2, 'auto', $3 FROM events WHERE id_events = $1
			ON CONFLICT (id_events) DO UPDATE SET album_id = EXCLUDED.album_id, match = EXCLUDED.match, updated_at = now()
			WHERE event_albums.source = 'auto' AND (event_albums.album_id, event_albums.match) IS DISTINCT FROM (EXCLUDED.album_id, EXCLUDED.match)`, event, l.Album, l.Percent); err != nil {
			return err
		}
	}
	return nil
}

// Link is an album with the name of its event.
type Link struct {
	Event int    `json:"event_id"`
	Name  string `json:"event_name"`
	Album int    `json:"album_id"`
}

// All returns every link, so that the gallery knows which event an album is about.
func All(ctx context.Context, db *sql.DB) ([]Link, error) {
	rows, err := db.QueryContext(ctx, `SELECT e.id_events, trim(e.name), l.album_id FROM event_albums l JOIN events e USING (id_events)
		JOIN photo_albums a ON a.id_photo_albums = l.album_id WHERE `+shown+` ORDER BY e.start_date DESC, e.id_events`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.Event, &l.Name, &l.Album); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// Get returns the album of an event. Suggestions are for its organizers.
func Get(ctx context.Context, db *sql.DB, event int, suggest bool) (State, error) {
	st := State{Source: "auto", Suggestions: []Album{}}
	var a Album
	var id, count, match sql.NullInt64
	var title, date sql.NullString
	err := db.QueryRowContext(ctx, `
		SELECT l.source, a.id_photo_albums, a.title, to_char(a.event_date, 'YYYY-MM-DD'), a.photo_count, CASE WHEN l.source = 'auto' THEN l.match END
		FROM event_albums l LEFT JOIN photo_albums a ON a.id_photo_albums = l.album_id AND a.visibility = 'published' AND a.deleted_at IS NULL AND NOT a.hidden
		WHERE l.id_events = $1`, event).Scan(&st.Source, &id, &title, &date, &count, &match)
	if err != nil && err != sql.ErrNoRows {
		return st, err
	}
	if id.Valid {
		a.ID, a.Title, a.PhotoCount = int(id.Int64), title.String, int(count.Int64)
		if date.Valid {
			a.EventDate = &date.String
		}
		if match.Valid {
			percent := int(match.Int64)
			a.Match = &percent
		}
		st.Album = &a
	}
	if !suggest {
		return st, nil
	}
	events, err := parties(ctx, db, event)
	if err != nil || len(events) == 0 {
		return st, err
	}
	list, err := albums(ctx, db, event)
	if err != nil {
		return st, err
	}
	for _, s := range list {
		if st.Album != nil && st.Album.ID == s.ID {
			continue
		}
		percent := Percent(events[0], s)
		c := Album{ID: s.ID, Title: s.Title, PhotoCount: s.Count, Match: &percent}
		if !s.Day.IsZero() {
			day := s.Day.Format("2006-01-02")
			c.EventDate = &day
		}
		st.Suggestions = append(st.Suggestions, c)
	}
	slices.SortStableFunc(st.Suggestions, func(x, y Album) int { return *y.Match - *x.Match })
	if len(st.Suggestions) > 8 {
		st.Suggestions = st.Suggestions[:8]
	}
	return st, nil
}

type Announcer interface {
	Announce(ctx context.Context, a services.Announcement) (push.EnqueueResult, error)
}

// Published is called when an album is ready to be announced: events are linked again now that it is there, and the
// people interested in its own are told.
func Published(ctx context.Context, db *sql.DB, announce Announcer, album int) error {
	if err := LinkAll(ctx, db); err != nil {
		return err
	}
	var events pq.Int64Array
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(array_agg(id_events), '{}') FROM event_albums WHERE album_id = $1`, album).Scan(&events); err != nil {
		return err
	}
	for _, id := range events {
		if err := tell(ctx, db, announce, int(id)); err != nil {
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
		ON CONFLICT (id_events) DO UPDATE SET album_id = EXCLUDED.album_id, source = 'manual', match = NULL, updated_at = now()`, event, id); err != nil {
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
