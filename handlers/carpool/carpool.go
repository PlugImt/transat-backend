// Package carpool serves shared car trips between students. No money goes through Transat: the price is a share of the
// costs, agreed between people.
//
// Exact addresses are only shown to the driver and to the passengers they accepted. Everybody else sees the towns and
// the middle of the way. The driver's phone number, which a trip requires, shows from the moment one asks for a seat:
// a meeting point is agreed by talking.
package carpool

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/plugimt/transat-backend/handlers/campus"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/geo"
	"github.com/plugimt/transat-backend/services/push"
	"github.com/plugimt/transat-backend/utils"
)

const (
	maxPlaces   = 6
	maxAhead    = 180 * 24 * time.Hour
	maxSeries   = 60
	defaultNear = 5000.0
	maxNear     = 30000.0
	// A share of the costs, not a fare: at most this many cents per kilometre and passenger.
	maxCentsPerKm = 15
	// Around a hidden address, in metres.
	hidden = 1200.0
	// Addresses are forgotten this long after the trip.
	forget = 30 * 24 * time.Hour
)

// Finder is *geo.Client in the app.
type Finder interface {
	Search(ctx context.Context, text string) ([]geo.Place, error)
	Drive(ctx context.Context, points []geo.Point) geo.Route
}

type Handler struct {
	db       *sql.DB
	announce campus.Announcer
	geo      Finder
	now      func() time.Time
}

func NewHandler(db *sql.DB, announcer campus.Announcer, finder Finder) *Handler {
	return &Handler{db: db, announce: announcer, geo: finder, now: time.Now}
}

type Passenger struct {
	ID string `json:"id"`
	campus.Person
	Seats   int    `json:"seats"`
	Message string `json:"message"`
	Status  string `json:"status"`
	Phone   string `json:"phone,omitempty"`
}

type Trip struct {
	ID        string        `json:"id"`
	Driver    campus.Person `json:"driver"`
	Phone     string        `json:"phone,omitempty"`
	DepartsAt time.Time     `json:"departs_at"`
	Seats     int           `json:"seats"`
	Free      int           `json:"free"`
	Price     int           `json:"price"`
	Luggage   string        `json:"luggage"`
	Note      string        `json:"note"`
	Series    *string       `json:"series"`
	Distance  int           `json:"distance"`
	Duration  int           `json:"duration"`
	Route     string        `json:"route"`
	Places    []geo.Place   `json:"places"`
	Cancelled bool          `json:"cancelled"`
	IsDriver  bool          `json:"is_driver"`
	// Exact is false when the addresses shown are only towns.
	Exact bool `json:"exact"`
	// Mine is the caller's request: pending, accepted or refused.
	Mine       *string     `json:"mine"`
	MySeats    int         `json:"my_seats"`
	Passengers []Passenger `json:"passengers"`
	Waiting    int         `json:"waiting"`
	line       []geo.Point
	driver     string
}

// load reads trips with their places and passengers, as the caller may see them.
func (h *Handler) load(ctx context.Context, who, where string, args ...any) ([]Trip, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT t.id::text, t.driver, `+campus.PersonColumns+`, COALESCE(n.phone_number, ''), t.departs_at, t.seats, t.price, t.luggage, t.note, t.series::text,
		       t.distance, t.duration, t.route, t.cancelled_at IS NOT NULL
		FROM carpool_trips t JOIN newf n ON n.email = t.driver
		WHERE (t.driver = $1 OR NOT EXISTS (SELECT 1 FROM carpool_reports r WHERE r.reporter = $1 AND r.reported = t.driver)) AND `+where, append([]any{who}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Trip{}
	at := map[string]int{}
	var ids []string
	for rows.Next() {
		t := Trip{Places: []geo.Place{}, Passengers: []Passenger{}}
		if err := rows.Scan(append(append([]any{&t.ID, &t.driver}, t.Driver.Fields()...), &t.Phone, &t.DepartsAt, &t.Seats, &t.Price, &t.Luggage, &t.Note, &t.Series,
			&t.Distance, &t.Duration, &t.Route, &t.Cancelled)...); err != nil {
			return nil, err
		}
		t.IsDriver, t.Exact, t.Free = t.driver == who, t.driver == who, t.Seats
		t.line = geo.Decode(t.Route)
		at[t.ID] = len(out)
		ids = append(ids, t.ID)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	places, err := h.db.QueryContext(ctx, `SELECT id_trip::text, label, city, lat, lon FROM carpool_places WHERE id_trip = ANY($1::uuid[]) ORDER BY id_trip, position`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer places.Close()
	for places.Next() {
		var id string
		var p geo.Place
		if err := places.Scan(&id, &p.Label, &p.City, &p.Lat, &p.Lon); err != nil {
			return nil, err
		}
		out[at[id]].Places = append(out[at[id]].Places, p)
	}
	if err := places.Err(); err != nil {
		return nil, err
	}
	requests, err := h.db.QueryContext(ctx, `SELECT r.id_trip::text, r.id::text, r.email, `+campus.PersonColumns+`, r.seats, r.message, r.status, COALESCE(n.phone_number, '')
		FROM carpool_requests r JOIN newf n ON n.email = r.email WHERE r.id_trip = ANY($1::uuid[]) ORDER BY r.created_at`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer requests.Close()
	for requests.Next() {
		var id, email string
		var p Passenger
		if err := requests.Scan(append(append([]any{&id, &p.ID, &email}, p.Fields()...), &p.Seats, &p.Message, &p.Status, &p.Phone)...); err != nil {
			return nil, err
		}
		t := &out[at[id]]
		if p.Status == "accepted" {
			t.Free -= p.Seats
		}
		if p.Status == "pending" {
			t.Waiting++
		}
		if email == who {
			status := p.Status
			t.Mine, t.MySeats = &status, p.Seats
			t.Exact = t.Exact || status == "accepted"
		}
		if t.IsDriver {
			if p.Status != "accepted" {
				p.Phone = ""
			}
			t.Passengers = append(t.Passengers, p)
		} else if p.Status == "accepted" {
			// Fellow passengers know each other's names, nothing more.
			p.Phone, p.Message, p.ID = "", "", ""
			t.Passengers = append(t.Passengers, p)
		}
	}
	return out, requests.Err()
}

// show hides what the caller may not see. Called once the exact places are no longer needed.
func show(trips []Trip) []Trip {
	for i := range trips {
		t := &trips[i]
		if !t.IsDriver {
			t.Waiting = 0
		}
		if t.Exact {
			continue
		}
		if t.Mine == nil || *t.Mine != "pending" {
			t.Phone = ""
		}
		for j, p := range t.Places {
			// The town, and a point rounded to about a kilometre.
			t.Places[j] = geo.Place{Label: p.City, City: p.City, Point: geo.Point{Lat: math.Round(p.Lat*100) / 100, Lon: math.Round(p.Lon*100) / 100}}
		}
		t.Route = geo.Encode(geo.Blur(t.line, hidden))
	}
	return trips
}

// SearchPlaces completes an address: GET /carpool/places?q=.
func (h *Handler) SearchPlaces(c *fiber.Ctx) error {
	list, err := h.geo.Search(c.UserContext(), c.Query("q"))
	if err != nil {
		utils.LogLineKeyValue(utils.LevelWarn, "Address search", err)
		return campus.Fail(c, fiber.StatusServiceUnavailable, "unavailable", "Addresses cannot be searched at the moment")
	}
	return c.JSON(list)
}

func validPoint(p geo.Point) bool {
	// Metropolitan France and a little around it: beyond, the route service knows nothing.
	return p.Lat > 41 && p.Lat < 52 && p.Lon > -6 && p.Lon < 10
}

// SuggestedPrice in cents: about 6 cents per kilometre and passenger, rounded to 50 cents.
func SuggestedPrice(distance int) int {
	return int(math.Round(float64(distance)/1000*6/50)) * 50
}

func maxPrice(distance int) int { return max(200, distance/1000*maxCentsPerKm) }

// Preview draws the way before publishing: POST /carpool/route {places}.
func (h *Handler) Preview(c *fiber.Ctx) error {
	var req struct {
		Places []geo.Point `json:"places"`
	}
	if err := c.BodyParser(&req); err != nil || len(req.Places) < 2 || len(req.Places) > maxPlaces {
		return campus.Invalid(c, "Invalid places")
	}
	for _, p := range req.Places {
		if !validPoint(p) {
			return campus.Invalid(c, "Invalid places")
		}
	}
	r := h.geo.Drive(c.UserContext(), req.Places)
	return c.JSON(fiber.Map{"distance": r.Distance, "duration": r.Duration, "route": r.Line, "suggested_price": SuggestedPrice(r.Distance), "max_price": maxPrice(r.Distance)})
}

func point(c *fiber.Ctx, prefix string) (geo.Point, bool) {
	lat, err := strconv.ParseFloat(c.Query(prefix+"_lat"), 64)
	lon, err2 := strconv.ParseFloat(c.Query(prefix+"_lon"), 64)
	p := geo.Point{Lat: lat, Lon: lon}
	return p, err == nil && err2 == nil && validPoint(p)
}

// Search finds trips: GET /carpool/trips?from_lat&from_lon&to_lat&to_lon&day&near. A trip fits when it goes near
// the start, then near the arrival, in that order, also when both are only on its way.
func (h *Handler) Search(c *fiber.Ctx) error {
	ctx, who, now := c.UserContext(), campus.Email(c), h.now()
	where, args := `t.cancelled_at IS NULL AND t.departs_at > $2`, []any{now.Add(-15 * time.Minute)}
	if day := c.Query("day"); day != "" {
		d, err := time.ParseInLocation("2006-01-02", day, utils.ParisLocation)
		if err != nil {
			return campus.Invalid(c, "Invalid day")
		}
		where += ` AND t.departs_at >= $3 AND t.departs_at < $4`
		args = append(args, d, d.AddDate(0, 0, 1))
	}
	trips, err := h.load(ctx, who, where+` ORDER BY t.departs_at LIMIT 500`, args...)
	if err != nil {
		return campus.ServerError(c, "trips", err)
	}
	near := math.Min(maxNear, math.Max(500, c.QueryFloat("near", defaultNear)))
	from, hasFrom := point(c, "from")
	to, hasTo := point(c, "to")
	out := []Trip{}
	for _, t := range trips {
		if !fits(t.line, from, hasFrom, to, hasTo, near) {
			continue
		}
		out = append(out, t)
		if len(out) == 100 {
			break
		}
	}
	return c.JSON(show(out))
}

func fits(line []geo.Point, from geo.Point, hasFrom bool, to geo.Point, hasTo bool, near float64) bool {
	// A trip that leaves from there does not go there, nor the other way round.
	if len(line) > 0 && (hasTo && !hasFrom && geo.Distance(line[0], to) <= near || hasFrom && !hasTo && geo.Distance(line[len(line)-1], from) <= near) {
		return false
	}
	start, end := -1.0, math.Inf(1)
	if hasFrom {
		d, at := geo.Along(line, from)
		if d > near {
			return false
		}
		start = at
	}
	if hasTo {
		d, at := geo.Along(line, to)
		if d > near {
			return false
		}
		end = at
	}
	return start < end
}

// Mine returns the caller's trips to come, driving or riding, then those of the last month: GET /carpool/mine.
func (h *Handler) Mine(c *fiber.Ctx) error {
	list, err := h.load(c.UserContext(), campus.Email(c), `(t.driver = $1 OR EXISTS (SELECT 1 FROM carpool_requests q WHERE q.id_trip = t.id AND q.email = $1))
		AND t.departs_at > $2 ORDER BY t.departs_at LIMIT 200`, h.now().Add(-forget))
	if err != nil {
		return campus.ServerError(c, "trips", err)
	}
	return c.JSON(show(list))
}

func (h *Handler) one(c *fiber.Ctx) (*Trip, error) {
	if !models.IsPublicID(c.Params("id")) {
		return nil, campus.Invalid(c, "Invalid trip")
	}
	list, err := h.load(c.UserContext(), campus.Email(c), `t.id = $2::uuid`, c.Params("id"))
	if err != nil {
		return nil, campus.ServerError(c, "trip", err)
	}
	if len(list) == 0 {
		return nil, campus.NotFound(c)
	}
	return &list[0], nil
}

func (h *Handler) Get(c *fiber.Ctx) error {
	t, err := h.one(c)
	if t == nil {
		return err
	}
	return c.JSON(show([]Trip{*t})[0])
}

func newUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	s := hex.EncodeToString(b)
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
}

// Dates of a weekly plan: the days (1 Monday to 7 Sunday) until the last one, at the same hour in Paris, whatever the
// daylight saving time.
func Dates(first time.Time, days []int, until time.Time) []time.Time {
	want := map[int]bool{}
	for _, d := range days {
		want[d%7] = true
	}
	t := first.In(utils.ParisLocation)
	out := []time.Time{}
	for i := 0; len(out) < maxSeries+1; i++ {
		d := time.Date(t.Year(), t.Month(), t.Day()+i, t.Hour(), t.Minute(), 0, 0, utils.ParisLocation)
		if d.After(until) {
			break
		}
		if want[int(d.Weekday())] {
			out = append(out, d)
		}
	}
	return out
}

// Create offers a trip, or one a week and more: POST /carpool/trips.
func (h *Handler) Create(c *fiber.Ctx) error {
	var req struct {
		Places    []geo.Place `json:"places"`
		DepartsAt time.Time   `json:"departs_at"`
		Seats     int         `json:"seats"`
		Price     int         `json:"price"`
		Luggage   string      `json:"luggage"`
		Note      string      `json:"note"`
		Repeat    *struct {
			Days  []int     `json:"days"`
			Until time.Time `json:"until"`
		} `json:"repeat"`
	}
	if err := c.BodyParser(&req); err != nil {
		return campus.Invalid(c, "Invalid trip")
	}
	now := h.now()
	req.Note = strings.TrimSpace(req.Note)
	if len(req.Places) < 2 || len(req.Places) > maxPlaces || req.Seats < 1 || req.Seats > 8 || campus.TooLong(req.Note, 300) ||
		(req.Luggage != "none" && req.Luggage != "small" && req.Luggage != "large") || !req.DepartsAt.After(now) || req.DepartsAt.Sub(now) > maxAhead {
		return campus.Invalid(c, "Invalid trip")
	}
	points := make([]geo.Point, len(req.Places))
	for i := range req.Places {
		p := &req.Places[i]
		p.Label, p.City = strings.TrimSpace(p.Label), strings.TrimSpace(p.City)
		if p.City == "" {
			p.City = p.Label
		}
		if p.Label == "" || campus.TooLong(p.Label, 200) || campus.TooLong(p.City, 100) || !validPoint(p.Point) {
			return campus.Invalid(c, "Invalid places")
		}
		points[i] = p.Point
	}
	dates := []time.Time{req.DepartsAt}
	var series any
	if req.Repeat != nil {
		if req.Repeat.Until.Sub(now) > maxAhead {
			return campus.Invalid(c, "This plan is too long")
		}
		if dates = Dates(req.DepartsAt, req.Repeat.Days, req.Repeat.Until); len(dates) == 0 || len(dates) > maxSeries {
			return campus.Fail(c, fiber.StatusBadRequest, "series", "This plan has no trip, or too many")
		}
		id, err := newUUID()
		if err != nil {
			return campus.ServerError(c, "trip series", err)
		}
		series = id
	}
	ctx, who := c.UserContext(), campus.Email(c)
	var reachable bool
	if err := h.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM newf WHERE email = $1 AND trim(COALESCE(phone_number, '')) <> '')`, who).Scan(&reachable); err != nil {
		return campus.ServerError(c, "phone", err)
	}
	if !reachable {
		return campus.Fail(c, fiber.StatusBadRequest, "phone_required", "A driver needs a phone number")
	}
	route := h.geo.Drive(ctx, points)
	if req.Price < 0 || req.Price > maxPrice(route.Distance) {
		return campus.Fail(c, fiber.StatusBadRequest, "price", "The share of the costs is too high")
	}
	var made []string
	err := campus.Tx(ctx, h.db, func(tx *sql.Tx) error {
		for _, d := range dates {
			var id string
			if err := tx.QueryRowContext(ctx, `
				INSERT INTO carpool_trips (driver, departs_at, seats, price, luggage, note, series, distance, duration, route)
				VALUES ($1, $2, $3, $4, $5, $6, $7::uuid, $8, $9, $10) RETURNING id::text`,
				who, d, req.Seats, req.Price, req.Luggage, req.Note, series, route.Distance, route.Duration, route.Line).Scan(&id); err != nil {
				return err
			}
			for j, p := range req.Places {
				if _, err := tx.ExecContext(ctx, `INSERT INTO carpool_places (id_trip, position, label, city, lat, lon) VALUES ($1::uuid, $2, $3, $4, $5, $6)`, id, j, p.Label, p.City, p.Lat, p.Lon); err != nil {
					return err
				}
			}
			made = append(made, id)
		}
		return nil
	})
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23503" {
			return campus.NotFound(c)
		}
		return campus.ServerError(c, "create trip", err)
	}
	list, err := h.load(ctx, who, `t.id = ANY($2::uuid[]) ORDER BY t.departs_at`, pq.Array(made))
	if err != nil || len(list) == 0 {
		return campus.ServerError(c, "trip", err)
	}
	if err := h.answerWishes(ctx, list); err != nil {
		utils.LogLineKeyValue(utils.LevelError, "Carpool wishes", err)
	}
	return c.Status(fiber.StatusCreated).JSON(list[0])
}

// tell sends a notification about a trip. No category: it only concerns people who asked for or offered a seat.
func (h *Handler) tell(ctx context.Context, t Trip, key string, emails []string, data map[string]any) {
	if len(emails) == 0 {
		return
	}
	cities := ""
	if len(t.Places) > 1 {
		cities = t.Places[0].City + " → " + t.Places[len(t.Places)-1].City
	}
	navigation := models.ServiceNavigation("carpool")
	navigation.Params = map[string]string{"trip": t.ID}
	if _, err := h.announce.Announce(ctx, services.Announcement{
		Kind: "carpool", DedupeKey: fmt.Sprintf("carpool:%s:%s:%d", t.ID, key, h.now().UnixNano()),
		Audience: push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceUsers, Emails: emails}},
		Compose: func(_ string, l *i18n.Localizer) (string, string) {
			return cities, appI18n.Localize(l, "carpool_notification."+key, "Carpooling", data)
		},
		Navigation: navigation,
	}); err != nil {
		utils.LogLineKeyValue(utils.LevelError, "Carpool notification", err)
	}
}

func (h *Handler) emails(ctx context.Context, trip, statuses string) (out []string) {
	_ = h.db.QueryRowContext(ctx, `SELECT COALESCE(array_agg(email), '{}') FROM carpool_requests WHERE id_trip = $1::uuid AND status = ANY(string_to_array($2, ','))`, trip, statuses).Scan(pq.Array(&out))
	return out
}

// Cancel gives a trip up, or with ?series=1 all those to come of its plan: DELETE /carpool/trips/:id.
func (h *Handler) Cancel(c *fiber.Ctx) error {
	t, err := h.one(c)
	if t == nil {
		return err
	}
	if !t.IsDriver {
		return campus.Forbidden(c)
	}
	ctx, now := c.UserContext(), h.now()
	where, arg := `t.id = $2::uuid AND t.driver = $1 AND t.cancelled_at IS NULL`, t.ID
	if c.QueryBool("series") && t.Series != nil {
		where, arg = `t.series = $2::uuid AND t.driver = $1 AND t.cancelled_at IS NULL AND t.departs_at > now()`, *t.Series
	}
	trips, err := h.load(ctx, campus.Email(c), where, arg)
	if err != nil {
		return campus.ServerError(c, "trips", err)
	}
	for _, x := range trips {
		if _, err := h.db.ExecContext(ctx, `UPDATE carpool_trips SET cancelled_at = $2 WHERE id = $1::uuid`, x.ID, now); err != nil {
			return campus.ServerError(c, "cancel trip", err)
		}
		if x.DepartsAt.After(now) {
			h.tell(ctx, x, "cancelled", h.emails(ctx, x.ID, "accepted,pending"), map[string]any{"Name": x.Driver.FirstName})
		}
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// Ask asks for seats, or changes the request: POST /carpool/trips/:id/request {seats, message}.
func (h *Handler) Ask(c *fiber.Ctx) error {
	t, err := h.one(c)
	if t == nil {
		return err
	}
	var req struct {
		Seats   int    `json:"seats"`
		Message string `json:"message"`
	}
	if err := c.BodyParser(&req); err != nil || req.Seats < 1 || req.Seats > 8 || campus.TooLong(req.Message, 300) {
		return campus.Invalid(c, "Invalid request")
	}
	switch {
	case t.IsDriver:
		return campus.Forbidden(c)
	case t.Cancelled || !t.DepartsAt.After(h.now()):
		return campus.Fail(c, fiber.StatusConflict, "over", "This trip is over")
	case t.Mine != nil && *t.Mine == "refused":
		return campus.Fail(c, fiber.StatusConflict, "refused", "The driver already answered")
	case t.Free+map[bool]int{true: t.MySeats}[t.Mine != nil && *t.Mine == "accepted"] < req.Seats:
		return campus.Fail(c, fiber.StatusConflict, "full", "Not enough free seats")
	}
	ctx, who := c.UserContext(), campus.Email(c)
	if _, err := h.db.ExecContext(ctx, `INSERT INTO carpool_requests (id_trip, email, seats, message) VALUES ($1::uuid, $2, $3, $4)
		ON CONFLICT (id_trip, email) DO UPDATE SET seats = EXCLUDED.seats, message = EXCLUDED.message, status = 'pending'`, t.ID, who, req.Seats, strings.TrimSpace(req.Message)); err != nil {
		return campus.ServerError(c, "ask for a seat", err)
	}
	h.tell(ctx, *t, "asked", []string{t.driver}, map[string]any{"Name": h.firstName(ctx, who), "Seats": req.Seats})
	return h.Get(c)
}

func (h *Handler) firstName(ctx context.Context, email string) (name string) {
	_ = h.db.QueryRowContext(ctx, `SELECT first_name FROM newf WHERE email = $1`, email).Scan(&name)
	return name
}

// Withdraw takes the caller's request back: DELETE /carpool/trips/:id/request.
func (h *Handler) Withdraw(c *fiber.Ctx) error {
	t, err := h.one(c)
	if t == nil {
		return err
	}
	ctx, who := c.UserContext(), campus.Email(c)
	if _, err := h.db.ExecContext(ctx, `DELETE FROM carpool_requests WHERE id_trip = $1::uuid AND email = $2 AND status <> 'refused'`, t.ID, who); err != nil {
		return campus.ServerError(c, "withdraw", err)
	}
	if t.Mine != nil && *t.Mine == "accepted" && t.DepartsAt.After(h.now()) {
		h.tell(ctx, *t, "left", []string{t.driver}, map[string]any{"Name": h.firstName(ctx, who)})
	}
	return h.Get(c)
}

// Answer accepts or refuses a passenger: PUT /carpool/trips/:id/requests/:request {accept}.
func (h *Handler) Answer(c *fiber.Ctx) error {
	t, err := h.one(c)
	if t == nil {
		return err
	}
	var req struct {
		Accept bool `json:"accept"`
	}
	if err := c.BodyParser(&req); err != nil || !models.IsPublicID(c.Params("request")) {
		return campus.Invalid(c, "Invalid answer")
	}
	if !t.IsDriver {
		return campus.Forbidden(c)
	}
	ctx := c.UserContext()
	status := map[bool]string{true: "accepted", false: "refused"}[req.Accept]
	var email, before string
	full := false
	err = campus.Tx(ctx, h.db, func(tx *sql.Tx) error {
		// The trip is locked: two answers at once must not give the same seat twice.
		var seats, taken, asked int
		if err := tx.QueryRowContext(ctx, `SELECT seats FROM carpool_trips WHERE id = $1::uuid FOR UPDATE`, t.ID).Scan(&seats); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT email, status, seats FROM carpool_requests WHERE id = $1::uuid AND id_trip = $2::uuid`, c.Params("request"), t.ID).Scan(&email, &before, &asked); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(sum(seats), 0) FROM carpool_requests WHERE id_trip = $1::uuid AND status = 'accepted' AND id <> $2::uuid`, t.ID, c.Params("request")).Scan(&taken); err != nil {
			return err
		}
		if req.Accept && taken+asked > seats {
			full = true
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE carpool_requests SET status = $2 WHERE id = $1::uuid`, c.Params("request"), status)
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return campus.NotFound(c)
	case err != nil:
		return campus.ServerError(c, "answer", err)
	case full:
		return campus.Fail(c, fiber.StatusConflict, "full", "Not enough free seats")
	}
	if before != status {
		h.tell(ctx, *t, status, []string{email}, map[string]any{"Name": t.Driver.FirstName})
	}
	return h.Get(c)
}

// Report tells the administrators about somebody met through a trip: POST /carpool/trips/:id/report {person, reason}. The
// caller does not see their trips any more.
func (h *Handler) Report(c *fiber.Ctx) error {
	t, err := h.one(c)
	if t == nil {
		return err
	}
	var req struct {
		Person string `json:"person"`
		Reason string `json:"reason"`
	}
	if err := c.BodyParser(&req); err != nil || !models.IsPublicID(req.Person) || strings.TrimSpace(req.Reason) == "" || campus.TooLong(req.Reason, 1000) {
		return campus.Invalid(c, "Say what happened")
	}
	ctx, who := c.UserContext(), campus.Email(c)
	// Only people of this trip can be reported from it.
	res, err := h.db.ExecContext(ctx, `
		INSERT INTO carpool_reports (reporter, reported, id_trip, reason)
		SELECT $1::varchar, n.email, $2::uuid, $4 FROM newf n WHERE n.public_id = $3::uuid AND n.email <> $1
		  AND (n.email = $5 OR EXISTS (SELECT 1 FROM carpool_requests r WHERE r.id_trip = $2::uuid AND r.email = n.email))`, who, t.ID, req.Person, strings.TrimSpace(req.Reason), t.driver)
	if err != nil {
		return campus.ServerError(c, "report", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return campus.NotFound(c)
	}
	var admins []string
	if err := h.db.QueryRowContext(ctx, `SELECT COALESCE(array_agg(nr.email), '{}') FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles WHERE r.name = 'ADMIN'`).Scan(pq.Array(&admins)); err == nil {
		h.tell(ctx, *t, "reported", admins, nil)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// Reports lists what was reported, for administrators: GET /carpool/reports.
func (h *Handler) Reports(c *fiber.Ctx) error {
	ctx := c.UserContext()
	if admin, err := campus.IsAdmin(ctx, h.db, campus.Email(c)); err != nil {
		return campus.ServerError(c, "rights", err)
	} else if !admin {
		return campus.Forbidden(c)
	}
	rows, err := h.db.QueryContext(ctx, `SELECT r.id, r.reason, r.created_at, r.handled_at IS NOT NULL, n.public_id::text, n.first_name, n.last_name, COALESCE(n.profile_picture, ''),
		m.public_id::text, m.first_name, m.last_name, COALESCE(m.profile_picture, '')
		FROM carpool_reports r JOIN newf n ON n.email = r.reported JOIN newf m ON m.email = r.reporter ORDER BY r.handled_at IS NOT NULL, r.created_at DESC LIMIT 200`)
	if err != nil {
		return campus.ServerError(c, "reports", err)
	}
	defer rows.Close()
	out := []fiber.Map{}
	for rows.Next() {
		var id int
		var reason string
		var at time.Time
		var handled bool
		var who, by campus.Person
		if err := rows.Scan(append(append([]any{&id, &reason, &at, &handled}, who.Fields()...), by.Fields()...)...); err != nil {
			return campus.ServerError(c, "reports", err)
		}
		out = append(out, fiber.Map{"id": id, "reason": reason, "created_at": at, "handled": handled, "reported": who, "reporter": by})
	}
	return c.JSON(out)
}

// Handle marks a report as dealt with: POST /carpool/reports/:id/handled.
func (h *Handler) Handle(c *fiber.Ctx) error {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return campus.Invalid(c, "Invalid report")
	}
	if admin, err := campus.IsAdmin(c.UserContext(), h.db, campus.Email(c)); err != nil {
		return campus.ServerError(c, "rights", err)
	} else if !admin {
		return campus.Forbidden(c)
	}
	if _, err := h.db.ExecContext(c.UserContext(), `UPDATE carpool_reports SET handled_at = now() WHERE id = $1`, id); err != nil {
		return campus.ServerError(c, "report", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// Purge forgets where past trips went, addresses, way and messages; their number stays.
func (h *Handler) Purge(ctx context.Context) error {
	return campus.Tx(ctx, h.db, func(tx *sql.Tx) error {
		old := h.now().Add(-forget)
		for _, q := range []string{
			`DELETE FROM carpool_places p USING carpool_trips t WHERE t.id = p.id_trip AND t.departs_at < $1`,
			`DELETE FROM carpool_wishes WHERE last_day < $1`,
			`UPDATE carpool_requests r SET message = '' FROM carpool_trips t WHERE t.id = r.id_trip AND t.departs_at < $1 AND r.message <> ''`,
			`UPDATE carpool_trips SET route = '', note = '' WHERE departs_at < $1 AND (route <> '' OR note <> '')`,
		} {
			if _, err := tx.ExecContext(ctx, q, old); err != nil {
				return err
			}
		}
		return nil
	})
}
