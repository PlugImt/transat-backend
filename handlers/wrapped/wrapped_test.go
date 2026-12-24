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
	if p := Portrait(Personal{Events: 2, Usage: &Usage{Days: 120}}); p != "regular" {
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
	const cover = "https://lh3.googleusercontent.com/d/cover=w720"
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
	if before := r["previous"].(m); before["edition"].(m)["id"] != calendar(now.Year()-1).ID || before["me"].(m)["events"] != 0.0 && before["me"].(m)["events"] != 1.0 || len(before["campus"].(m)["pictures"].([]any)) != 0 || me["usage"] != nil {
		t.Errorf("the year before: %v", before)
	}
	f.Call(404, "a", "GET", "/wrapped/1999", nil)
	f.Call(404, "a", "GET", "/wrapped/olimtpe", nil)
}

func TestLastYear(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, utils.ParisLocation)
	if b := lastYear(calendar(2026), now); b == nil || b.ID != "2025" || !b.End.Equal(time.Date(2025, 12, 20, 12, 0, 0, 0, utils.ParisLocation)) {
		t.Errorf("going on: %v", b)
	}
	if b := lastYear(calendar(2026), now.AddDate(1, 0, 0)); !b.End.Equal(calendar(2025).End) {
		t.Errorf("over: %v", b)
	}
	if lastYear(calendar(2025), now) != nil || lastYear(school(2025), now) != nil {
		t.Error("nothing was kept that early")
	}
}

func TestUsage(t *testing.T) {
	f := campustest.New(t, "a", "b")
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, utils.ParisLocation)
	hit := func(who, at, endpoint string) {
		f.Exec(`INSERT INTO request_statistics (user_email, endpoint, method, request_received, response_sent, status_code, duration_ms) VALUES ($1, $2, 'GET', $3, $3, 200, 1)`, who+"@example.org", endpoint, at)
	}
	// A quarter of an hour across midnight, then a short look in the evening.
	hit("a", "2026-12-10 23:50:00", "/newf/me")
	hit("a", "2026-12-10 23:55:00", "/devices/x")
	hit("a", "2026-12-11 00:00:00", "/devices/x")
	hit("a", "2026-12-11 00:05:00", "/event")
	hit("a", "2026-12-11 20:00:00", "/newf/me")
	hit("a", "2026-12-12 21:00:00", "/newf/me")
	// From the background: nobody opened anything.
	hit("a", "2026-12-14 08:00:00", "/weather")
	hit("a", "2026-12-15 08:00:00", "/washingmachines")
	// The year before, three days of the same months, and one after the date it is now.
	for _, d := range []string{"2025-05-01", "2025-06-01", "2025-12-01", "2025-12-28"} {
		hit("a", d+" 12:00:00", "/newf/me")
	}
	hit("b", "2026-11-01 09:00:00", "/newf/me")
	for range 2 { // Counting again changes nothing.
		if err := CountUsage(t.Context(), f.DB, now); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(f.DB)
	h.now = func() time.Time { return now }
	f.App.Get("/wrapped/:edition", h.Get)
	r := f.Map(200, "a", "GET", "/wrapped/2026", nil)
	u := r["me"].(m)["usage"].(m)
	if u["seconds"] != 940.0 || u["opens"] != 3.0 || u["days"] != 3.0 || u["streak"] != 3.0 || u["moment"] != "evening" || u["top_day"] != "2026-12-10" || u["top_day_seconds"] != 900.0 {
		t.Errorf("mine: %v", u)
	}
	if v := u["versus"].(m); v["now"] != 3.0 || v["before"] != 3.0 {
		t.Errorf("mine, against the year before: %v", v)
	}
	if all := r["campus"].(m)["usage"].(m); all["people"] != 2.0 || all["opens"] != 4.0 || all["versus"].(m)["before"] != 1.0 {
		t.Errorf("campus: %v", all)
	}
	other := f.Map(200, "b", "GET", "/wrapped/2026", nil)["me"].(m)["usage"].(m)
	if other["days"] != 1.0 || other["versus"] != nil {
		t.Errorf("somebody new: %v", other)
	}
}
