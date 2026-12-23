// Package geo finds addresses and routes in France with the free, keyless services of the Géoplateforme (IGN), and
// keeps their answers for a while so that they are asked as little as possible.
package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	keep       = 24 * time.Hour
	maxEntries = 4000
	// Answers near the campus come first.
	campusLat, campusLon = 47.2821, -1.5205
)

type Point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type Place struct {
	Label string `json:"label"`
	City  string `json:"city"`
	Point
}

type Route struct {
	Distance int    `json:"distance"` // metres
	Duration int    `json:"duration"` // seconds
	Line     string `json:"line"`     // encoded polyline, precision 5
}

type entry struct {
	value any
	at    time.Time
}

type Client struct {
	HTTP *http.Client
	Base string
	mu   sync.Mutex
	seen map[string]entry
}

func New() *Client {
	return &Client{HTTP: &http.Client{}, Base: "https://data.geopf.fr", seen: map[string]entry{}}
}

func (c *Client) cached(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.seen[key]
	return e.value, ok && time.Since(e.at) < keep
}

func (c *Client) store(key string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.seen) >= maxEntries {
		c.seen = map[string]entry{}
	}
	c.seen[key] = entry{v, time.Now()}
}

// The service sometimes hangs on one request and answers the next at once: a short wait, then two more tries.
var patience = []time.Duration{1500 * time.Millisecond, 2500 * time.Millisecond, 5 * time.Second}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) (err error) {
	for _, wait := range patience {
		if err = c.try(ctx, wait, path, q, out); err == nil || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func (c *Client) try(ctx context.Context, wait time.Duration, path string, q url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Transat")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("géoplateforme: HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}

// Search completes an address or the name of a place.
func (c *Client) Search(ctx context.Context, text string) ([]Place, error) {
	text = strings.Join(strings.Fields(text), " ")
	if len([]rune(text)) < 3 || len([]rune(text)) > 120 {
		return []Place{}, nil
	}
	key := "s:" + strings.ToLower(text)
	if v, ok := c.cached(key); ok {
		return v.([]Place), nil
	}
	var answer struct {
		Results []struct {
			X, Y     float64
			City     string
			Fulltext string
		}
	}
	if err := c.get(ctx, "/geocodage/completion/", url.Values{"text": {text}, "type": {"PositionOfInterest,StreetAddress"}, "maximumResponses": {"8"},
		"lonlat": {fmt.Sprintf("%g,%g", campusLon, campusLat)}}, &answer); err != nil {
		return nil, err
	}
	out := []Place{}
	seen := map[string]bool{}
	for _, r := range answer.Results {
		if r.Fulltext == "" || seen[r.Fulltext] {
			continue
		}
		seen[r.Fulltext] = true
		out = append(out, Place{Label: r.Fulltext, City: r.City, Point: Point{Lat: r.Y, Lon: r.X}})
	}
	c.store(key, out)
	return out, nil
}

// Drive returns the way by car through the points. When the service does not answer, a straight line and an
// estimate: a trip can still be offered.
func (c *Client) Drive(ctx context.Context, points []Point) Route {
	if len(points) < 2 {
		return Route{}
	}
	parts := make([]string, len(points))
	for i, p := range points {
		parts[i] = fmt.Sprintf("%.5f,%.5f", p.Lon, p.Lat)
	}
	key := "r:" + strings.Join(parts, "|")
	if v, ok := c.cached(key); ok {
		return v.(Route)
	}
	q := url.Values{"resource": {"bdtopo-osrm"}, "start": {parts[0]}, "end": {parts[len(parts)-1]}, "profile": {"car"}, "optimization": {"fastest"},
		"geometryFormat": {"polyline"}, "getSteps": {"false"}, "getBbox": {"false"}, "distanceUnit": {"meter"}, "timeUnit": {"second"}}
	if len(parts) > 2 {
		q.Set("intermediates", strings.Join(parts[1:len(parts)-1], "|"))
	}
	var answer struct {
		Geometry           string
		Distance, Duration float64
	}
	if err := c.get(ctx, "/navigation/itineraire", q, &answer); err != nil || answer.Distance <= 0 || len(Decode(answer.Geometry)) < 2 {
		total := 0.0
		for i := 1; i < len(points); i++ {
			total += Distance(points[i-1], points[i])
		}
		total *= 1.3
		return Route{Distance: int(total), Duration: int(total / 19), Line: Encode(points)}
	}
	r := Route{Distance: int(answer.Distance), Duration: int(answer.Duration), Line: Encode(Simplify(Decode(answer.Geometry), 60))}
	c.store(key, r)
	return r
}

// Distance in metres.
func Distance(a, b Point) float64 {
	const rad = math.Pi / 180
	dLat, dLon := (b.Lat-a.Lat)*rad, (b.Lon-a.Lon)*rad
	h := math.Pow(math.Sin(dLat/2), 2) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Pow(math.Sin(dLon/2), 2)
	return 2 * 6371000 * math.Asin(math.Min(1, math.Sqrt(h)))
}

// toSegment is the distance from p to the segment ab, and how far along it (0 to 1) the closest point is.
func toSegment(p, a, b Point) (float64, float64) {
	k := math.Cos(p.Lat * math.Pi / 180)
	ax, ay, bx, by := (a.Lon-p.Lon)*k, a.Lat-p.Lat, (b.Lon-p.Lon)*k, b.Lat-p.Lat
	dx, dy := bx-ax, by-ay
	t := 0.0
	if d := dx*dx + dy*dy; d > 0 {
		t = math.Max(0, math.Min(1, -(ax*dx+ay*dy)/d))
	}
	return math.Hypot(ax+t*dx, ay+t*dy) * 111195, t
}

// Along returns how far p is from the line, and its place on it (a growing number from the start).
func Along(line []Point, p Point) (distance, position float64) {
	distance = math.Inf(1)
	for i := 1; i < len(line); i++ {
		if d, t := toSegment(p, line[i-1], line[i]); d < distance {
			distance, position = d, float64(i-1)+t
		}
	}
	return distance, position
}

// Simplify drops the points that change the line by less than tolerance metres (Ramer-Douglas-Peucker).
func Simplify(line []Point, tolerance float64) []Point {
	if len(line) < 3 {
		return line
	}
	worst, at := 0.0, 0
	for i := 1; i < len(line)-1; i++ {
		if d, _ := toSegment(line[i], line[0], line[len(line)-1]); d > worst {
			worst, at = d, i
		}
	}
	if worst <= tolerance {
		return []Point{line[0], line[len(line)-1]}
	}
	left := Simplify(line[:at+1], tolerance)
	return append(left[:len(left)-1:len(left)-1], Simplify(line[at:], tolerance)...)
}

// Blur hides where a trip really starts and ends: the line without its first and last metres.
func Blur(line []Point, metres float64) []Point {
	if len(line) == 0 {
		return line
	}
	first, last := line[0], line[len(line)-1]
	out := []Point{}
	for _, p := range line {
		if Distance(p, first) > metres && Distance(p, last) > metres {
			out = append(out, p)
		}
	}
	return out
}

// Encode and Decode: Google's polyline format, precision 5.
func Encode(line []Point) string {
	var b strings.Builder
	write := func(v int) {
		u := v << 1
		if v < 0 {
			u = ^u
		}
		for u >= 0x20 {
			b.WriteByte(byte(0x20|u&0x1f) + 63)
			u >>= 5
		}
		b.WriteByte(byte(u) + 63)
	}
	lat, lon := 0, 0
	for _, p := range line {
		la, lo := int(math.Round(p.Lat*1e5)), int(math.Round(p.Lon*1e5))
		write(la - lat)
		write(lo - lon)
		lat, lon = la, lo
	}
	return b.String()
}

func Decode(s string) []Point {
	out := []Point{}
	i := 0
	read := func() (int, bool) {
		v, shift := 0, 0
		for i < len(s) && shift < 35 {
			c := int(s[i]) - 63
			i++
			v |= (c & 0x1f) << shift
			shift += 5
			if c < 0x20 {
				if v&1 != 0 {
					return ^(v >> 1), true
				}
				return v >> 1, true
			}
		}
		return 0, false
	}
	lat, lon := 0, 0
	for i < len(s) {
		a, ok := read()
		b, ok2 := read()
		if !ok || !ok2 {
			break
		}
		lat, lon = lat+a, lon+b
		out = append(out, Point{Lat: float64(lat) / 1e5, Lon: float64(lon) / 1e5})
	}
	return out
}
