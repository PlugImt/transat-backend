package search_test

import (
	"net/url"
	"testing"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/handlers/search"
)

func TestSearch(t *testing.T) {
	f := campustest.New(t, "tonus")
	f.App.Get("/search", search.NewHandler(f.DB).Get)
	f.Exec(`INSERT INTO events (name, location, picture, start_date, end_date, creator, id_club) VALUES ('Ancienne soirée', 'MDE', NULL, now() - interval '9 days', now() - interval '8 days', 'orga@example.org', $1)`, campustest.Club)
	f.Exec(`INSERT INTO restaurant_articles (name) VALUES ('pâté 100% végétal')`)
	f.Exec(`INSERT INTO photo_albums (root_folder_id, title, raw_folder_name, drive_url, visibility, confidence, rule, photo_count, last_seen_run) VALUES
		('a', 'Soirée cachée', '', 'x', 'hidden', 1, 'x', 5, 1), ('b', 'Soirée de Noël', '', 'x', 'published', 1, 'x', 5, 1)`)
	find := func(q string) (out []string) {
		for _, r := range f.Call(200, "orga", "GET", "/search?q="+url.QueryEscape(q), nil).([]any) {
			out = append(out, r.(campustest.M)["kind"].(string)+":"+r.(campustest.M)["title"].(string))
		}
		return out
	}
	// Without accents, those to come first, hidden albums left out.
	if got := find("SOIREE"); len(got) != 3 || got[0] != "event:Soirée Tonus" || got[1] != "event:Ancienne soirée" || got[2] != "album:Soirée de Noël" {
		t.Errorf("soiree: %v", got)
	}
	// Nobody is found by name, only the event is.
	if got := find("tonus"); len(got) != 1 {
		t.Errorf("tonus: %v", got)
	}
	// Signs of LIKE are ordinary characters.
	if got := find("0%"); len(got) != 1 || got[0] != "dish:Pâté 100% végétal" {
		t.Errorf("0%%: %v", got)
	}
	if got := find("%%"); len(got) != 0 {
		t.Errorf("%%%%: %v", got)
	}
	if got := find("x"); len(got) != 0 {
		t.Errorf("one letter: %v", got)
	}
}
