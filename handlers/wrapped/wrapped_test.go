package wrapped

import (
	"strings"
	"testing"
	"time"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/utils"
)

type m = campustest.M

func TestEditions(t *testing.T) {
	at := func(y int, mo time.Month, d int) string {
		var ids []string
		for _, e := range Editions(time.Date(y, mo, d, 12, 0, 0, 0, utils.ParisLocation)) {
			ids = append(ids, e.ID+map[bool]string{true: "!", false: ""}[e.Final])
		}
		return strings.Join(ids, " ")
	}
	for want, got := range map[string]string{
		"": at(2025, 11, 30), "2025": at(2025, 12, 23), "2025!": at(2026, 5, 31), "2025-2026 2025!": at(2026, 6, 1), "2026 2025-2026! 2025!": at(2026, 12, 1),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestPortrait(t *testing.T) {
	if p := Portrait(Personal{Events: 2}); p != "discreet" {
		t.Error(p)
	}
	if p := Portrait(Personal{Events: 10, Reviews: 30}); p != "foodie" {
		t.Error(p)
	}
}

func TestWrapped(t *testing.T) {
	f := campustest.New(t, "a", "b")
	h := NewHandler(f.DB)
	now := time.Now()
	h.now = func() time.Time { return time.Date(now.Year(), 12, 20, 12, 0, 0, 0, time.UTC) }
	f.App.Get("/wrapped", h.List)
	f.App.Get("/wrapped/:edition", h.Get)
	year := calendar(now.Year()).ID
	// One event an hour ago, one last year, one to come.
	f.Exec(`UPDATE events SET start_date = now() at time zone 'utc' - interval '1 minute'`)
	f.Exec(`INSERT INTO events (id_events, name, location, picture, start_date, end_date, creator, id_club) VALUES
		(801, 'Ancien', 'x', '', now() - interval '400 days', now() - interval '399 days', 'orga@example.org', $1), (802, 'Futur', 'x', '', now() + interval '1 hour', now() + interval '2 hours', 'orga@example.org', $1)`, campustest.Club)
	f.Exec(`INSERT INTO events_attendents (email, id_events) SELECT e, i FROM unnest(ARRAY['a@example.org', 'b@example.org']) e, unnest(ARRAY[$1::int, 801, 802]) i`, f.Event)
	f.Exec(`INSERT INTO restaurant_articles (id_restaurant_articles, name) VALUES (1, 'gratin'), (2, 'soupe')`)
	f.Exec(`INSERT INTO restaurant_articles_notes (email, id_restaurant_articles, note) VALUES ('a@example.org', 1, 5), ('a@example.org', 2, 2), ('b@example.org', 1, 3)`)

	// A shared trip, whose kilometres are not a round number.
	f.Exec(`WITH t AS (INSERT INTO carpool_trips (driver, departs_at, seats, distance) VALUES ('a@example.org', now() - interval '1 minute', 3, 113400) RETURNING id)
		INSERT INTO carpool_requests (id_trip, email, seats, status) SELECT id, 'b@example.org', 2, 'accepted' FROM t`)
	// An album of the event.
	f.Exec(`INSERT INTO photo_albums (id_photo_albums, root_folder_id, title, raw_folder_name, event_date, drive_url, visibility, confidence, rule, photo_count, cover_photo_id, last_seen_run)
		VALUES (1, 'r', 'Tonus', 'Tonus', now(), 'x', 'published', 1, 'x', 2, 'cover', 1)`)
	f.Exec(`INSERT INTO event_albums (id_events, album_id, source) VALUES ($1, 1, 'auto')`, f.Event)

	r := f.Map(200, "a", "GET", "/wrapped/"+year, nil)
	all, me := r["campus"].(m), r["me"].(m)
	if all["events"] != 1.0 || all["top_event"].(m)["count"] != 2.0 || all["reviews"] != 3.0 || all["best_dish"] != nil || all["new_members"] != 5.0 {
		t.Errorf("campus: %v", all)
	}
	if all["carpool_km"] != 227.0 || me["carpool_km"] != 113.0 || me["rides"] != 1.0 {
		t.Errorf("kilometres: %v, %v", all["carpool_km"], me["carpool_km"])
	}
	const cover = "https://lh3.googleusercontent.com/d/cover=w1080"
	if p := all["pictures"].([]any); len(p) != 1 || p[0] != cover || all["top_event"].(m)["image"] != cover || all["top_album"].(m)["image"] != cover {
		t.Errorf("pictures of the campus: %v", all)
	}
	if p := me["pictures"].([]any); len(p) != 1 || p[0] != cover || me["first_event"].(m)["image"] != cover {
		t.Errorf("my pictures: %v", me)
	}
	if me["events"] != 1.0 || me["first_event"].(m)["name"] != "Soirée Tonus" || me["top_club"].(m)["name"] != "BDE" || me["average_rating"] != 3.5 || me["best_dish"].(m)["name"] != "Gratin" || me["events_top"] != 0.0 {
		t.Errorf("me: %v", me)
	}
	if other := f.Map(200, "b", "GET", "/wrapped/"+year, nil)["me"].(m); other["reviews"] != 1.0 || other["best_dish"] != nil {
		t.Errorf("another person: %v", other)
	}
	f.Call(404, "a", "GET", "/wrapped/1999", nil)
	f.Call(404, "a", "GET", "/wrapped/olimtpe", nil)
}
