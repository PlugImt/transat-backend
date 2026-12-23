package predictions_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/handlers/predictions"
)

type m = campustest.M

func TestPoints(t *testing.T) {
	for _, c := range [][3]int{{0, 0, 0}, {0, 5, 0}, {5, 5, 1}, {1, 100, 10}, {1, 2, 6}} {
		if got := predictions.Points(c[0], c[1]); got != c[2] {
			t.Errorf("Points(%d, %d) = %d, want %d", c[0], c[1], got, c[2])
		}
	}
	if s := predictions.SeasonStart(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)); s.Year() != 2026 || s.Month() != time.September {
		t.Errorf("season: %v", s)
	}
}

func TestGame(t *testing.T) {
	f := campustest.New(t, "a", "b", "c", "d")
	h := predictions.NewHandler(f.DB, f.Push)
	f.App.Get("/predictions", h.List)
	f.App.Post("/predictions", h.Create)
	f.App.Get("/predictions/ranking", h.Ranking)
	f.App.Put("/predictions/:id/bet", h.Bet)
	f.App.Post("/predictions/:id/result", h.Resolve)
	f.App.Delete("/predictions/:id", h.Delete)
	f.Exec(`UPDATE newf SET graduation_year = 2028 WHERE first_name IN ('a', 'b')`)
	body := m{"club_id": campustest.Club, "question": "Qui gagne ?", "options": []string{"Nantes", "Brest"}, "closes_at": time.Now().Add(time.Hour)}
	f.Call(403, "a", "POST", "/predictions", body)
	f.Call(403, "respo", "POST", "/predictions", m{"question": "x", "options": []string{"1", "2"}, "closes_at": time.Now().Add(time.Hour)})
	p := f.Map(201, "respo", "POST", "/predictions", body)
	path := fmt.Sprintf("/predictions/%v", p["id"])
	option := func(i int) m { return m{"option": p["options"].([]any)[i].(m)["id"]} }
	f.Call(409, "respo", "PUT", path+"/bet", option(0)) // Whoever gives the answer does not play.
	f.Call(400, "a", "PUT", path+"/bet", m{"option": 9999})
	f.Call(200, "a", "PUT", path+"/bet", option(1))
	f.Call(200, "a", "PUT", path+"/bet", option(0))
	for _, who := range []string{"b", "c", "d"} {
		f.Call(200, who, "PUT", path+"/bet", option(1))
	}
	f.Call(403, "a", "POST", path+"/result", option(0))
	r := f.Map(200, "respo", "POST", path+"/result", option(0))
	if r["points"] != 8.0 || r["closed"] != true {
		t.Errorf("result: %v", r)
	}
	f.Call(409, "a", "PUT", path+"/bet", option(1))
	if len(f.Push.Sent) != 3 || f.Push.Sent[1].Audience.Emails[0] != "a@example.org" || len(f.Push.Sent[2].Audience.Emails) != 3 {
		t.Errorf("announcements: %d", len(f.Push.Sent))
	}
	rank := f.Call(200, "b", "GET", "/predictions/ranking", nil).([]any)
	if len(rank) != 4 || rank[0].(m)["first_name"] != "a" || rank[0].(m)["points"] != 8.0 || rank[1].(m)["rank"] != 2.0 {
		t.Errorf("ranking: %v", rank)
	}
	if n := len(f.Call(200, "b", "GET", "/predictions/ranking?year=2028", nil).([]any)); n != 2 {
		t.Errorf("class ranking: %d", n)
	}
	// A wrong result can be corrected; nobody is told again.
	if r = f.Map(200, "respo", "POST", path+"/result", option(1)); r["points"] != 3.0 || len(f.Push.Sent) != 3 {
		t.Errorf("corrected: %v", r)
	}
	f.Call(204, "respo", "DELETE", path, nil)
	if len(f.Call(200, "a", "GET", "/predictions/ranking", nil).([]any)) != 0 {
		t.Error("points of a deleted prediction remain")
	}
}
