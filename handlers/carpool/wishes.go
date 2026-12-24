package carpool

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services/geo"
	"github.com/plugimt/transat-backend/utils"
)

const (
	maxWishes = 10
	dayFormat = "2006-01-02"
	// A stop this close to a wished place serves it, in metres.
	served = 8000.0
	// The driver may be asked for a detour up to this, or 15% of the trip wished.
	maxDetour = 40000.0
)

// Wish is a trip somebody is looking for, seen by nobody else.
type Wish struct {
	ID       string    `json:"id"`
	From     geo.Place `json:"from"`
	To       geo.Place `json:"to"`
	FirstDay string    `json:"first_day"`
	LastDay  string    `json:"last_day"`
	Seats    int       `json:"seats"`
	Trips    []Match   `json:"trips"`
	email    string
}

// Match is a trip that may answer a wish. Direct: it stops at both ends; otherwise it only passes close, and the
// driver has to be asked.
type Match struct {
	Trip
	Direct bool `json:"direct"`
}

// Answers tells whether a trip can serve a wish. The trip must still have its exact way.
func Answers(w Wish, t Trip) (fits, direct bool) {
	day := t.DepartsAt.In(utils.ParisLocation).Format(dayFormat)
	if t.Cancelled || t.Free < w.Seats || day < w.FirstDay || day > w.LastDay {
		return false, false
	}
	around := math.Min(maxDetour, math.Max(served, 0.15*geo.Distance(w.From.Point, w.To.Point)))
	if !fitsWay(t.line, w.From.Point, w.To.Point, around) {
		return false, false
	}
	from, to := -1, -1
	for i, p := range t.Places {
		if from < 0 && geo.Distance(p.Point, w.From.Point) <= served {
			from = i
		}
		if geo.Distance(p.Point, w.To.Point) <= served {
			to = i
		}
	}
	return true, from >= 0 && to > from
}

func fitsWay(line []geo.Point, from, to geo.Point, near float64) bool {
	return fits(line, from, true, to, true, near)
}

func (h *Handler) wishes(ctx context.Context, where string, args ...any) ([]Wish, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT w.id::text, w.email, w.from_label, w.from_city, w.from_lat, w.from_lon, w.to_label, w.to_city, w.to_lat, w.to_lon,
		to_char(w.first_day, 'YYYY-MM-DD'), to_char(w.last_day, 'YYYY-MM-DD'), w.seats FROM carpool_wishes w WHERE `+where+` ORDER BY w.first_day, w.created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Wish{}
	for rows.Next() {
		w := Wish{Trips: []Match{}}
		if err := rows.Scan(&w.ID, &w.email, &w.From.Label, &w.From.City, &w.From.Lat, &w.From.Lon, &w.To.Label, &w.To.City, &w.To.Lat, &w.To.Lon, &w.FirstDay, &w.LastDay, &w.Seats); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Wishes returns the caller's wishes still to come, each with the trips that answer it: GET /carpool/wishes.
func (h *Handler) Wishes(c *fiber.Ctx) error {
	ctx, who, now := c.UserContext(), campus.Email(c), h.now()
	list, err := h.wishes(ctx, `w.email = $1 AND w.last_day >= $2::date`, who, now.In(utils.ParisLocation).Format(dayFormat))
	if err != nil {
		return campus.ServerError(c, "wishes", err)
	}
	if len(list) == 0 {
		return c.JSON(list)
	}
	trips, err := h.load(ctx, who, `t.cancelled_at IS NULL AND t.departs_at > $2 ORDER BY t.departs_at LIMIT 500`, now)
	if err != nil {
		return campus.ServerError(c, "trips", err)
	}
	for i := range list {
		for _, t := range trips {
			if fits, direct := Answers(list[i], t); fits && !t.IsDriver {
				// Places are rewritten when hidden: another wish may need them as they are.
				t.Places = append([]geo.Place(nil), t.Places...)
				list[i].Trips = append(list[i].Trips, Match{show([]Trip{t})[0], direct})
			}
		}
	}
	return c.JSON(list)
}

// Wish looks for a trip: POST /carpool/wishes {from, to, first_day, last_day, seats}.
func (h *Handler) Wish(c *fiber.Ctx) error {
	var w Wish
	if err := c.BodyParser(&w); err != nil {
		return campus.Invalid(c, "Invalid wish")
	}
	for _, p := range []*geo.Place{&w.From, &w.To} {
		p.Label, p.City = strings.TrimSpace(p.Label), strings.TrimSpace(p.City)
		if p.City == "" {
			p.City = p.Label
		}
		if p.Label == "" || campus.TooLong(p.Label, 200) || campus.TooLong(p.City, 100) || !validPoint(p.Point) {
			return campus.Invalid(c, "Invalid places")
		}
	}
	now := h.now().In(utils.ParisLocation)
	first, err := time.ParseInLocation(dayFormat, w.FirstDay, utils.ParisLocation)
	last, err2 := time.ParseInLocation(dayFormat, w.LastDay, utils.ParisLocation)
	if err != nil || err2 != nil || last.Before(first) || w.LastDay < now.Format(dayFormat) || last.Sub(now) > maxAhead || w.Seats < 1 || w.Seats > 8 ||
		geo.Distance(w.From.Point, w.To.Point) < 1000 {
		return campus.Invalid(c, "Invalid wish")
	}
	ctx, who := c.UserContext(), campus.Email(c)
	res, err := h.db.ExecContext(ctx, `
		INSERT INTO carpool_wishes (email, from_label, from_city, from_lat, from_lon, to_label, to_city, to_lat, to_lon, first_day, last_day, seats)
		SELECT $1::varchar, $2, $3, $4, $5, $6, $7, $8, $9, $10::date, $11::date, $12
		WHERE (SELECT count(*) FROM carpool_wishes WHERE email = $1 AND last_day >= $13::date) < $14`,
		who, w.From.Label, w.From.City, w.From.Lat, w.From.Lon, w.To.Label, w.To.City, w.To.Lat, w.To.Lon, w.FirstDay, w.LastDay, w.Seats, now.Format(dayFormat), maxWishes)
	if err != nil {
		return campus.ServerError(c, "wish", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return campus.Fail(c, fiber.StatusConflict, "wishes", "Too many wishes")
	}
	return h.Wishes(c)
}

// Unwish gives a wish up: DELETE /carpool/wishes/:id.
func (h *Handler) Unwish(c *fiber.Ctx) error {
	if !models.IsPublicID(c.Params("id")) {
		return campus.Invalid(c, "Invalid wish")
	}
	if _, err := h.db.ExecContext(c.UserContext(), `DELETE FROM carpool_wishes WHERE id = $1::uuid AND email = $2`, c.Params("id"), campus.Email(c)); err != nil {
		return campus.ServerError(c, "wish", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// answerWishes tells the people whose wish the new trips answer, once each, about the first that does.
func (h *Handler) answerWishes(ctx context.Context, trips []Trip) error {
	if len(trips) == 0 {
		return nil
	}
	// Neither the driver, nor those who reported them.
	list, err := h.wishes(ctx, `w.email <> $1 AND w.last_day >= $2::date
		AND NOT EXISTS (SELECT 1 FROM carpool_reports r WHERE r.reporter = w.email AND r.reported = $1)`, trips[0].driver, h.now().In(utils.ParisLocation).Format(dayFormat))
	if err != nil {
		return err
	}
	told := map[string]bool{}
	for _, w := range list {
		for _, t := range trips {
			fits, direct := Answers(w, t)
			if !fits || told[w.email] {
				continue
			}
			told[w.email] = true
			h.tell(ctx, t, map[bool]string{true: "match", false: "close"}[direct], []string{w.email}, map[string]any{"Name": t.Driver.FirstName})
		}
	}
	return nil
}
