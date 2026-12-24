package carpool_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/handlers/carpool"
	"github.com/plugimt/transat-backend/services/geo"
	"github.com/plugimt/transat-backend/utils"
)

type m = campustest.M

type fake struct{}

func (fake) Search(context.Context, string) ([]geo.Place, error) { return []geo.Place{}, nil }

// Drive goes straight, with a point every tenth of the way.
func (fake) Drive(_ context.Context, p []geo.Point) geo.Route {
	line := []geo.Point{}
	for i := 1; i < len(p); i++ {
		for s := range 10 {
			f := float64(s) / 10
			line = append(line, geo.Point{Lat: p[i-1].Lat + (p[i].Lat-p[i-1].Lat)*f, Lon: p[i-1].Lon + (p[i].Lon-p[i-1].Lon)*f})
		}
	}
	return geo.Route{Distance: 110000, Duration: 4500, Line: geo.Encode(append(line, p[len(p)-1]))}
}

func setup(t *testing.T) *campustest.Fixture {
	f := campustest.New(t, "driver", "a", "b", "c")
	h := carpool.NewHandler(f.DB, f.Push, fake{})
	f.App.Post("/carpool/route", h.Preview)
	f.App.Get("/carpool/trips", h.Search)
	f.App.Post("/carpool/trips", h.Create)
	f.App.Get("/carpool/mine", h.Mine)
	f.App.Get("/carpool/reports", h.Reports)
	f.App.Get("/carpool/trips/:id", h.Get)
	f.App.Delete("/carpool/trips/:id", h.Cancel)
	f.App.Post("/carpool/trips/:id/request", h.Ask)
	f.App.Delete("/carpool/trips/:id/request", h.Withdraw)
	f.App.Put("/carpool/trips/:id/requests/:request", h.Answer)
	f.App.Post("/carpool/trips/:id/report", h.Report)
	f.Exec(`UPDATE newf SET phone_number = '0600000000'`)
	return f
}

func trip(change m) m {
	body := m{"places": []m{{"label": "4 rue Fictive, 44300 Nantes", "city": "Nantes", "lat": 47.2821, "lon": -1.5205}, {"label": "Gare de Rennes", "city": "Rennes", "lat": 48.1035, "lon": -1.6727}},
		"departs_at": time.Now().Add(26 * time.Hour), "seats": 2, "price": 500, "luggage": "small", "note": "Départ à l'heure ; merci"}
	for k, v := range change {
		body[k] = v
	}
	return body
}

func TestTripFromOfferToDoor(t *testing.T) {
	f := setup(t)
	f.Call(400, "driver", "POST", "/carpool/trips", trip(m{"price": 9000}))
	f.Call(400, "driver", "POST", "/carpool/trips", trip(m{"seats": 0}))
	path := "/carpool/trips/" + f.Map(201, "driver", "POST", "/carpool/trips", trip(nil))["id"].(string)

	// A stranger sees towns, no phone, and a way that does not say where it starts.
	seen := f.Map(200, "a", "GET", path, nil)
	place := seen["places"].([]any)[0].(m)
	if seen["exact"] != false || place["label"] != "Nantes" || place["lat"] != 47.28 || seen["phone"] != nil {
		t.Errorf("a stranger sees: %v", seen)
	}
	if line := geo.Decode(seen["route"].(string)); geo.Distance(line[0], geo.Point{Lat: 47.2821, Lon: -1.5205}) < 1200 {
		t.Error("the way tells the address")
	}
	f.Call(403, "driver", "POST", path+"/request", m{"seats": 1})
	f.Call(409, "a", "POST", path+"/request", m{"seats": 3})
	for _, who := range []string{"a", "b", "c"} {
		f.Call(200, who, "POST", path+"/request", m{"seats": 1, "message": "Bonjour"})
	}
	asked := f.Map(200, "driver", "GET", path, nil)["passengers"].([]any)
	if len(asked) != 3 || asked[0].(m)["phone"] != nil {
		t.Fatalf("requests: %v", asked)
	}
	request := func(i int) string { return path + "/requests/" + asked[i].(m)["id"].(string) }
	f.Call(403, "a", "PUT", request(0), m{"accept": true})
	f.Call(200, "driver", "PUT", request(0), m{"accept": true})
	f.Call(200, "driver", "PUT", request(1), m{"accept": true})
	f.Call(409, "driver", "PUT", request(2), m{"accept": true})
	f.Call(200, "driver", "PUT", request(2), m{"accept": false})
	f.Call(409, "c", "POST", path+"/request", m{"seats": 1})

	mine := f.Map(200, "a", "GET", path, nil)
	if mine["exact"] != true || mine["phone"] != "0600000000" || !strings.HasPrefix(mine["places"].([]any)[0].(m)["label"].(string), "4 rue") || mine["free"] != 0.0 {
		t.Errorf("an accepted passenger sees: %v", mine)
	}
	for _, p := range mine["passengers"].([]any) {
		if p.(m)["phone"] != nil || p.(m)["message"] != "" {
			t.Error("passengers see each other's phone or message")
		}
	}
	f.Call(200, "a", "DELETE", path+"/request", nil)
	if s := f.Map(200, "a", "GET", path, nil); s["exact"] != false || s["free"] != 1.0 {
		t.Errorf("after leaving: %v", s)
	}
	f.Call(403, "b", "DELETE", path, nil)
	f.Call(204, "driver", "DELETE", path, nil)
	last := f.Push.Sent[len(f.Push.Sent)-1]
	if strings.Join(last.Audience.Emails, " ") != "b@example.org" {
		t.Errorf("told of the cancellation: %v", last.Audience.Emails)
	}
	f.Call(409, "a", "POST", path+"/request", m{"seats": 1})
}

func TestSearchFollowsTheWay(t *testing.T) {
	f := setup(t)
	f.Call(201, "driver", "POST", "/carpool/trips", trip(nil))
	find := func(q string) int { return len(f.Call(200, "a", "GET", "/carpool/trips?"+q, nil).([]any)) }
	nantes, rennes, half := "%s_lat=47.28&%s_lon=-1.52", "%s_lat=48.10&%s_lon=-1.67", "%s_lat=47.69&%s_lon=-1.60"
	at := func(format, side string) string { return fmt.Sprintf(format, side, side) }
	for _, c := range []struct {
		q    string
		want int
	}{
		{"", 1}, {at(nantes, "from") + "&" + at(rennes, "to"), 1}, {at(rennes, "from") + "&" + at(nantes, "to"), 0}, {at(half, "from") + "&" + at(rennes, "to"), 1},
		{at(rennes, "to"), 1}, {at(nantes, "to"), 0}, {at(nantes, "from"), 1}, {at(rennes, "from"), 0},
		{"to_lat=43.6&to_lon=1.44", 0}, {"day=2020-01-01", 0}, {"day=" + time.Now().Add(26*time.Hour).In(utils.ParisLocation).Format("2006-01-02"), 1},
	} {
		if got := find(c.q); got != c.want {
			t.Errorf("%q: %d trips, want %d", c.q, got, c.want)
		}
	}
}

func TestReportHidesThePerson(t *testing.T) {
	f := setup(t)
	path := "/carpool/trips/" + f.Map(201, "driver", "POST", "/carpool/trips", trip(nil))["id"].(string)
	f.Call(404, "a", "POST", path+"/report", m{"person": f.IDs["c"], "reason": "x"})
	f.Call(204, "a", "POST", path+"/report", m{"person": f.IDs["driver"], "reason": "Conduite dangereuse"})
	if n := len(f.Call(200, "a", "GET", "/carpool/trips", nil).([]any)); n != 0 {
		t.Error("the reported driver still shows")
	}
	if n := len(f.Call(200, "b", "GET", "/carpool/trips", nil).([]any)); n != 1 {
		t.Error("others must still see the trip")
	}
	f.Call(403, "a", "GET", "/carpool/reports", nil)
	if n := len(f.Call(200, "admin", "GET", "/carpool/reports", nil).([]any)); n != 1 {
		t.Error("administrators do not see the report")
	}
}

func TestWeeklyPlan(t *testing.T) {
	// Mondays and Fridays at 18:00 in Paris, across the change to summer time.
	first := time.Date(2027, 3, 22, 17, 0, 0, 0, time.UTC)
	got := carpool.Dates(first, []int{1, 5}, time.Date(2027, 4, 2, 22, 0, 0, 0, time.UTC))
	var hours []string
	for _, d := range got {
		hours = append(hours, d.UTC().Format("02/01 15h"))
	}
	if s := strings.Join(hours, ", "); s != "22/03 17h, 26/03 17h, 29/03 16h, 02/04 16h" {
		t.Errorf("dates: %s", s)
	}
	f := setup(t)
	start := time.Now().Add(24 * time.Hour)
	p := f.Map(201, "driver", "POST", "/carpool/trips", trip(m{"departs_at": start, "repeat": m{"days": []int{1, 2, 3, 4, 5, 6, 7}, "until": start.Add(6*24*time.Hour + time.Hour)}}))
	if n := f.Count(`SELECT count(*) FROM carpool_trips`); n != 7 {
		t.Fatalf("trips: %d", n)
	}
	f.Call(400, "driver", "POST", "/carpool/trips", trip(m{"repeat": m{"days": []int{1, 2, 3, 4, 5, 6, 7}, "until": start.Add(100 * 24 * time.Hour)}}))
	f.Call(204, "driver", "DELETE", fmt.Sprintf("/carpool/trips/%v?series=1", p["id"]), nil)
	if n := f.Count(`SELECT count(*) FROM carpool_trips WHERE cancelled_at IS NULL`); n != 0 {
		t.Errorf("still offered: %d", n)
	}
}

func TestPurgeForgetsAddresses(t *testing.T) {
	f := setup(t)
	f.Call(201, "driver", "POST", "/carpool/trips", trip(nil))
	h := carpool.NewHandler(f.DB, f.Push, fake{})
	if err := h.Purge(context.Background()); err != nil || f.Count(`SELECT count(*) FROM carpool_places`) != 2 {
		t.Errorf("a trip to come lost its addresses: %v", err)
	}
	f.Exec(`UPDATE carpool_trips SET departs_at = now() - interval '40 days'`)
	if err := h.Purge(context.Background()); err != nil || f.Count(`SELECT count(*) FROM carpool_places`) != 0 || f.Count(`SELECT count(*) FROM carpool_trips WHERE route = '' AND note = ''`) != 1 {
		t.Errorf("old addresses are kept: %v", err)
	}
}
