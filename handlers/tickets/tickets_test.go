package tickets_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/handlers/tickets"
	"github.com/plugimt/transat-backend/services/eventalbums"
)

type m = campustest.M

func setup(t *testing.T, people ...string) (*campustest.Fixture, string) {
	f := campustest.New(t, people...)
	h := tickets.NewHandler(f.DB, f.Push)
	f.App.Get("/event/albums", h.Albums)
	g := f.App.Group("/event/:id")
	g.Get("/tickets", h.Get)
	g.Put("/tickets", h.Set)
	g.Post("/tickets/mine", h.Take)
	g.Delete("/tickets/mine", h.Drop)
	g.Put("/tickets/scanners", h.SetScanners)
	g.Get("/tickets/door", h.Door)
	g.Post("/tickets/scan", h.Scan)
	g.Delete("/tickets/scan/:ticket", h.Undo)
	g.Get("/album", h.GetAlbum)
	g.Put("/album", h.SetAlbum)
	return f, fmt.Sprintf("/event/%d", f.Event)
}

func TestWaitingList(t *testing.T) {
	f, p := setup(t, "a", "b", "c")
	f.Call(409, "a", "POST", p+"/tickets/mine", nil)
	f.Call(403, "a", "PUT", p+"/tickets", m{"enabled": true})
	f.Call(200, "respo", "PUT", p+"/tickets", m{"enabled": true, "capacity": 1, "waitlist": true})
	a := f.Map(200, "a", "POST", p+"/tickets/mine", nil)["mine"].(m)
	f.Call(200, "a", "POST", p+"/tickets/mine", nil)
	f.Call(200, "b", "POST", p+"/tickets/mine", nil)
	c := f.Map(200, "c", "POST", p+"/tickets/mine", nil)["mine"].(m)
	if a["status"] != "valid" || a["code"] == nil || c["status"] != "waiting" || c["position"] != 2.0 || c["code"] != nil {
		t.Fatalf("a=%v c=%v", a, c)
	}
	if n := f.Count(`SELECT count(*) FROM events_attendents`); n != 3 {
		t.Errorf("interested: %d", n)
	}
	f.Call(200, "a", "DELETE", p+"/tickets/mine", nil)
	if s := f.Map(200, "b", "GET", p+"/tickets", nil)["mine"].(m); s["status"] != "valid" {
		t.Errorf("b did not get the free place: %v", s)
	}
	if len(f.Push.Sent) != 1 || f.Push.Sent[0].Audience.Emails[0] != "b@example.org" {
		t.Errorf("announcements: %+v", f.Push.Sent)
	}
	// More places: the queue moves on by itself.
	f.Call(200, "orga", "PUT", p+"/tickets", m{"enabled": true, "capacity": nil, "waitlist": true})
	if s := f.Map(200, "c", "GET", p+"/tickets", nil); s["mine"].(m)["status"] != "valid" || s["waiting"] != 0.0 {
		t.Errorf("c: %v", s)
	}
	f.Call(200, "orga", "PUT", p+"/tickets", m{"enabled": true, "capacity": 2, "waitlist": false})
	f.Call(409, "a", "POST", p+"/tickets/mine", nil)
	f.Call(404, "a", "GET", "/event/99999/tickets", nil)
}

func TestNeverMoreTicketsThanPlaces(t *testing.T) {
	var people []string
	for i := range 20 {
		people = append(people, fmt.Sprintf("p%d", i))
	}
	f, p := setup(t, people...)
	f.Call(200, "orga", "PUT", p+"/tickets", m{"enabled": true, "capacity": 7, "waitlist": true})
	var wg sync.WaitGroup
	for _, who := range people {
		wg.Go(func() { f.Call(200, who, "POST", p+"/tickets/mine", nil) })
	}
	wg.Wait()
	if v, w := f.Count(`SELECT count(*) FROM event_tickets WHERE status = 'valid'`), f.Count(`SELECT count(*) FROM event_tickets WHERE status = 'waiting'`); v != 7 || w != 13 {
		t.Fatalf("valid %d waiting %d", v, w)
	}
}

func TestDoor(t *testing.T) {
	f, p := setup(t, "a", "b", "door")
	f.Call(200, "orga", "PUT", p+"/tickets", m{"enabled": true})
	code := f.Map(200, "a", "POST", p+"/tickets/mine", nil)["mine"].(m)["code"].(string)
	gone := f.Map(200, "b", "POST", p+"/tickets/mine", nil)["mine"].(m)["code"].(string)
	f.Call(200, "b", "DELETE", p+"/tickets/mine", nil)
	f.Call(403, "door", "GET", p+"/tickets/door", nil)
	f.Call(200, "orga", "PUT", p+"/tickets/scanners", m{"people": []string{f.IDs["door"]}})
	door := f.Map(200, "door", "GET", p+"/tickets/door", nil)

	// What the phone does without network: the public key alone tells a real ticket from a fake.
	der, _ := base64.StdEncoding.DecodeString(door["public_key"].(string))
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	if e, _, ok := tickets.Verify(pub.(*ecdsa.PublicKey), code); !ok || e != f.Event {
		t.Error("a real ticket is refused")
	}
	if strings.Trim(code, "0123456789ABCDEFTRNS:-") != "" {
		t.Errorf("the code does not fit the compact QR alphabet: %s", code)
	}
	fake := code[:len(code)-1] + map[bool]string{true: "1", false: "0"}[code[len(code)-1] == '0']
	scan := func(codes ...string) []any {
		var scans []m
		for _, c := range codes {
			scans = append(scans, m{"code": c})
		}
		return f.Map(200, "door", "POST", p+"/tickets/scan", m{"scans": scans})["results"].([]any)
	}
	got := scan(code, code, gone, fake, "hello")
	var results []string
	for _, r := range got {
		results = append(results, r.(m)["result"].(string))
	}
	if strings.Join(results, " ") != "ok already cancelled invalid invalid" {
		t.Fatalf("results: %v", results)
	}
	ticket := got[0].(m)["ticket"].(string)
	f.Call(403, "a", "DELETE", p+"/tickets/scan/"+ticket, nil)
	f.Call(204, "door", "DELETE", p+"/tickets/scan/"+ticket, nil)
	if r := scan(code)[0].(m); r["result"] != "ok" || r["person"].(m)["first_name"] != "a" {
		t.Errorf("after undo: %v", r)
	}
	// Once in, the ticket cannot be given back.
	f.Call(200, "a", "DELETE", p+"/tickets/mine", nil)
	if f.Count(`SELECT count(*) FROM event_tickets`) != 1 {
		t.Error("a used ticket was deleted")
	}
}

func TestOpening(t *testing.T) {
	f, p := setup(t, "fan", "late")
	h := tickets.NewHandler(f.DB, f.Push)
	open := func(want int) {
		t.Helper()
		if err := h.AnnounceOpenings(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(f.Push.Sent) != want {
			t.Fatalf("%d announcements, want %d", len(f.Push.Sent), want)
		}
	}
	for _, who := range []string{"fan", "orga"} {
		f.Exec(`INSERT INTO events_attendents (email, id_events) VALUES ($1, $2)`, who+"@example.org", f.Event)
	}
	later := time.Now().Add(time.Hour)
	f.Call(400, "orga", "PUT", p+"/tickets", m{"enabled": true, "url": "javascript:alert(1)"})
	f.Call(400, "orga", "PUT", p+"/tickets", m{"enabled": true, "opens_at": later, "closes_at": later})
	f.Call(200, "orga", "PUT", p+"/tickets", m{"enabled": true, "opens_at": later, "url": "https://tickets.example.org/gala"})
	open(0)
	if st := f.Map(200, "fan", "GET", p+"/tickets", nil); st["url"] != nil || st["external"] != true || st["open"] != false || st["opens_at"] == nil {
		t.Errorf("before the opening: %v", st)
	}
	if st := f.Map(200, "orga", "GET", p+"/tickets", nil); st["url"] == nil {
		t.Errorf("the organizer lost the link: %v", st)
	}
	f.Exec(`UPDATE event_ticketing SET opens_at = now() - interval '1 second'`)
	open(1)
	if to := f.Push.Sent[0].Audience.Emails; len(to) != 1 || to[0] != "fan@example.org" {
		t.Errorf("told: %v", to)
	}
	open(1)
	if st := f.Map(200, "late", "GET", p+"/tickets", nil); st["url"] != "https://tickets.example.org/gala" {
		t.Errorf("open: %v", st)
	}
	f.Call(409, "late", "POST", p+"/tickets/mine", nil) // Sold elsewhere.
	// In the app, later again: nothing can be taken before, and people are told once more.
	f.Call(200, "orga", "PUT", p+"/tickets", m{"enabled": true, "opens_at": later})
	f.Call(409, "late", "POST", p+"/tickets/mine", nil)
	f.Exec(`UPDATE event_ticketing SET opens_at = now() - interval '1 second'`)
	open(2)
	f.Call(200, "late", "POST", p+"/tickets/mine", nil)
	// Correcting the rules afterwards is no news.
	f.Call(200, "orga", "PUT", p+"/tickets", m{"enabled": true, "opens_at": time.Now().Add(-time.Minute), "capacity": 5})
	open(2)
}

func TestAlbumOfTheEvent(t *testing.T) {
	f, p := setup(t, "fan", "follower", "off", "other")
	album := func(id int, title string) {
		f.Exec(`INSERT INTO photo_albums (id_photo_albums, root_folder_id, title, raw_folder_name, event_date, drive_url, visibility, confidence, rule, photo_count, last_seen_run)
			VALUES ($1::int, ($1::int)::text, $2::text, $2::text, (now() at time zone 'Europe/Paris')::date, 'x', 'published', 1, 'x', 12, 1)`, id, title)
	}
	for _, who := range []string{"fan", "follower", "off"} {
		f.Exec(`INSERT INTO events_attendents (email, id_events) VALUES ($1, $2)`, who+"@example.org", f.Event)
	}
	f.Exec(`INSERT INTO notifications (email, id_services) SELECT 'follower@example.org', id_services FROM services WHERE name = 'PHOTOS'`)
	album(1, "Tournoi de foot")
	st := f.Map(200, "orga", "GET", p+"/album", nil)
	if st["album"] != nil || len(st["suggestions"].([]any)) != 1 {
		t.Fatalf("nothing sure yet: %v", st)
	}
	album(2, "Tonus de Noël")
	if err := eventalbums.LinkAll(context.Background(), f.DB); err != nil {
		t.Fatal(err)
	}
	if st = f.Map(200, "fan", "GET", p+"/album", nil); st["album"].(m)["id"] != 2.0 || st["album"].(m)["match"] == nil || len(st["suggestions"].([]any)) != 0 {
		t.Fatalf("guess: %v", st)
	}
	if len(f.Push.Sent) != 0 {
		t.Fatal("linking old albums tells nobody")
	}
	for range 2 {
		for _, id := range []int{1, 2} {
			if err := eventalbums.Published(context.Background(), f.DB, f.Push, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(f.Push.Sent) != 1 || strings.Join(f.Push.Sent[0].Audience.Emails, " ") != "fan@example.org off@example.org" || f.Push.Sent[0].Category != "EVENT_PHOTOS" {
		t.Fatalf("announcements: %+v", f.Push.Sent)
	}
	f.Call(403, "fan", "PUT", p+"/album", m{"album_id": 1})
	if st = f.Map(200, "orga", "PUT", p+"/album", m{"album_id": 0}); st["album"] != nil {
		t.Errorf("the organizers said none: %v", st)
	}
	if st = f.Map(200, "orga", "PUT", p+"/album", m{"album_id": 1}); st["album"].(m)["id"] != 1.0 || st["source"] != "manual" {
		t.Errorf("chosen: %v", st)
	}
	if len(f.Push.Sent) != 1 {
		t.Error("told twice")
	}
	// What the organizers chose stays, even when another name fits better.
	if err := eventalbums.LinkAll(context.Background(), f.DB); err != nil {
		t.Fatal(err)
	}
	if all := f.Call(200, "fan", "GET", "/event/albums", nil).([]any); len(all) != 1 || all[0].(m)["album_id"] != 1.0 || all[0].(m)["event_name"] != "Soirée Tonus" {
		t.Errorf("links: %v", all)
	}
}
