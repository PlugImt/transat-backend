package geo

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPolyline(t *testing.T) {
	line := []Point{{38.5, -120.2}, {40.7, -120.95}, {43.252, -126.453}}
	if got := Encode(line); got != "_p~iF~ps|U_ulLnnqC_mqNvxq`@" {
		t.Errorf("Encode = %q", got)
	}
	back := Decode(Encode(line))
	for i := range line {
		if math.Abs(back[i].Lat-line[i].Lat) > 1e-5 || math.Abs(back[i].Lon-line[i].Lon) > 1e-5 {
			t.Errorf("point %d: %v", i, back[i])
		}
	}
	Decode("~~~~~") // Never panics on rubbish.
}

func TestAlongAndBlur(t *testing.T) {
	line := []Point{{47, -2}, {47, -1}, {47, 0}}
	if d, p := Along(line, Point{47.01, -0.5}); d < 1000 || d > 1200 || math.Abs(p-1.5) > 0.01 {
		t.Errorf("Along: %v %v", d, p)
	}
	fine := []Point{{47, -2}, {47, -1.999}, {47, -1.5}, {47, -1}}
	if b := Blur(fine, 1000); len(b) != 1 || b[0].Lon != -1.5 {
		t.Errorf("Blur: %v", b)
	}
	if s := Simplify([]Point{{47, -2}, {47.00001, -1.5}, {47, -1}}, 60); len(s) != 2 {
		t.Errorf("Simplify: %v", s)
	}
}

func TestServiceDown(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path == "/geocodage/completion/" {
			_, _ = w.Write([]byte(`{"results":[{"x":-1.54,"y":47.21,"city":"Nantes","fulltext":"Gare, 44000 Nantes"},{"x":0,"y":0,"city":"","fulltext":""}]}`))
			return
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	c := New()
	c.Base = srv.URL
	r := c.Drive(context.Background(), []Point{{47.28, -1.52}, {47.21, -1.54}})
	if r.Distance < 8000 || r.Distance > 13000 || len(Decode(r.Line)) != 2 {
		t.Errorf("estimate: %+v", r)
	}
	for range 3 {
		if p, err := c.Search(context.Background(), " Gare  nantes"); err != nil || len(p) != 1 || p[0].City != "Nantes" {
			t.Errorf("search: %v %v", p, err)
		}
	}
	// Three tries for the route, which stays down, and one search, then kept.
	if asked != 4 {
		t.Errorf("asked %d times: the answers are not kept", asked)
	}
}

func TestStuckRequestIsTriedAgain(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked++; asked == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"x":-1.54,"y":47.21,"city":"Nantes","fulltext":"Gare, 44000 Nantes"}]}`))
	}))
	defer srv.Close()
	c := New()
	c.Base = srv.URL
	if p, err := c.Search(context.Background(), "gare nantes"); err != nil || len(p) != 1 {
		t.Errorf("search: %v %v", p, err)
	}
}
