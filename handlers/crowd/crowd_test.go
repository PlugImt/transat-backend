package crowd

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
)

func TestCrowd(t *testing.T) {
	f := campustest.New(t)
	now := time.Date(2027, 1, 14, 11, 20, 0, 0, time.UTC) // Thursday, 12:20 in Paris.
	h := NewHandler(f.DB)
	h.now = func() time.Time { return now }
	f.App.Post("/ru/visits", h.Enter)
	f.App.Delete("/ru/visits/:visit", h.Leave)
	f.App.Get("/restaurant/crowd", h.Get)
	visit := func(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", i) }
	enter := func(n int) {
		for i := range n {
			f.Call(204, "", "POST", "/ru/visits", campustest.M{"visit": visit(i)})
		}
	}
	get := func() campustest.M { return f.Map(200, "orga", "GET", "/restaurant/crowd", nil) }

	f.Call(400, "", "POST", "/ru/visits", campustest.M{"visit": "me@example.org"})
	enter(4)
	enter(4) // Sent twice after a lost answer: still four people.
	if g := get(); g["level"] != nil || g["source"] != "none" {
		t.Errorf("four people are too few to say anything: %v", g)
	}
	enter(8)
	if g := get(); g["level"] != "busy" || g["source"] != "live" {
		t.Errorf("live: %v", g)
	}
	if err := h.Sample(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		f.Call(204, "", "DELETE", "/ru/visits/"+visit(i), nil)
	}
	if g := get(); g["source"] != "none" {
		t.Errorf("after they left: %v", g)
	}
	// Three days of history make a rhythm, used when too few phones take part.
	f.Exec(`INSERT INTO ru_crowd (day, quarter, people) VALUES ('2027-01-11', 49, 20), ('2027-01-12', 49, 20), ('2027-01-13', 49, 20), ('2027-01-13', 46, 6)`)
	if g := get(); g["level"] != "busy" || g["source"] != "usual" || len(g["usual"].([]any)) != 2 {
		t.Errorf("usual: %v", g)
	}
	now = now.Add(2 * time.Hour) // Phones that never said they left stop counting; the kitchen closes.
	if n, _ := h.inside(context.Background()); n != 0 {
		t.Errorf("still inside: %d", n)
	}
	now = now.Add(4 * time.Hour)
	if g := get(); g["open"] != true {
		t.Errorf("dinner: %v", g)
	}
	now = now.Add(24 * time.Hour)
	if err := h.Purge(context.Background()); err != nil || f.Count(`SELECT count(*) FROM ru_visits`) != 0 {
		t.Error("visits are kept")
	}
	if Open(time.Date(2027, 1, 16, 11, 30, 0, 0, time.UTC)) {
		t.Error("open on a Saturday")
	}
}
