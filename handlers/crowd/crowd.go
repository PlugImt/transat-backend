// Package crowd tells how busy the university restaurant is, from phones whose owner agreed to take part. The phone
// itself notices that it arrived or left; the server only learns that somebody did.
package crowd

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/utils"
)

const (
	// Below this many people nothing live is said: with two or three, a level would say who is there.
	minPeople = 5
	// A phone that never said it left (battery, network) stops counting after a long meal.
	maxStay = 75 * time.Minute
	// The usual rhythm needs this many days.
	minDays = 3
	history = 56
)

type Handler struct {
	db  *sql.DB
	now func() time.Time
	// Where the restaurant is: the phones watch this circle by themselves.
	lat, lon float64
	radius   int
}

func number(name string, fallback float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(name), 64); err == nil {
		return v
	}
	return fallback
}

func NewHandler(db *sql.DB) *Handler {
	return &Handler{db: db, now: time.Now, lat: number("RU_LATITUDE", 47.2807391), lon: number("RU_LONGITUDE", -1.5196846), radius: int(number("RU_RADIUS", 60))}
}

// Open reports whether meals are served, with a margin for the queue.
func Open(now time.Time) bool {
	t := now.In(utils.ParisLocation)
	if d := t.Weekday(); d == time.Saturday || d == time.Sunday {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	return (m >= 11*60+15 && m < 14*60+15) || (m >= 18*60+15 && m < 20*60+15)
}

func quarter(t time.Time) int { t = t.In(utils.ParisLocation); return t.Hour()*4 + t.Minute()/15 }

// Level of a number of people compared with a busy day.
func Level(people, busy float64) string {
	switch r := people / math.Max(busy, 1); {
	case r < 0.35:
		return "calm"
	case r < 0.7:
		return "normal"
	default:
		return "busy"
	}
}

// Enter counts somebody in: POST /ru/visits {visit}. Without a session, on purpose. The visit is a random number
// the phone makes for this meal only.
func (h *Handler) Enter(c *fiber.Ctx) error {
	var req struct {
		Visit string `json:"visit"`
	}
	if err := c.BodyParser(&req); err != nil || !models.IsPublicID(req.Visit) {
		return campus.Invalid(c, "Invalid visit")
	}
	now := h.now()
	if !Open(now) {
		return c.SendStatus(fiber.StatusNoContent)
	}
	if _, err := h.db.ExecContext(c.UserContext(), `INSERT INTO ru_visits (id, entered_at) VALUES ($1::uuid, $2) ON CONFLICT (id) DO NOTHING`, req.Visit, now); err != nil {
		return campus.ServerError(c, "restaurant visit", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// Leave counts them out: DELETE /ru/visits/:visit.
func (h *Handler) Leave(c *fiber.Ctx) error {
	if !models.IsPublicID(c.Params("visit")) {
		return campus.Invalid(c, "Invalid visit")
	}
	if _, err := h.db.ExecContext(c.UserContext(), `UPDATE ru_visits SET left_at = $2 WHERE id = $1::uuid AND left_at IS NULL`, c.Params("visit"), h.now()); err != nil {
		return campus.ServerError(c, "restaurant visit", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) inside(ctx context.Context) (n int, err error) {
	now := h.now()
	err = h.db.QueryRowContext(ctx, `SELECT count(*) FROM ru_visits WHERE left_at IS NULL AND entered_at > $1 AND entered_at <= $2`, now.Add(-maxStay), now).Scan(&n)
	return n, err
}

// Sample records how many people are there, every minute; Purge forgets the visits themselves.
func (h *Handler) Sample(ctx context.Context) error {
	now := h.now()
	if !Open(now) {
		return nil
	}
	n, err := h.inside(ctx)
	if err != nil || n == 0 {
		return err
	}
	_, err = h.db.ExecContext(ctx, `INSERT INTO ru_crowd (day, quarter, people) VALUES ($1, $2, $3)
		ON CONFLICT (day, quarter) DO UPDATE SET people = GREATEST(ru_crowd.people, EXCLUDED.people)`, now.In(utils.ParisLocation).Format("2006-01-02"), quarter(now), n)
	return err
}

func (h *Handler) Purge(ctx context.Context) error {
	_, err := h.db.ExecContext(ctx, `DELETE FROM ru_visits WHERE entered_at < $1`, h.now().Add(-24*time.Hour))
	return err
}

type usual struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	// Share of a busy day, in percent: the height of its bar.
	Share int `json:"share"`
}

// Get returns the level now and the usual rhythm: GET /restaurant/crowd.
func (h *Handler) Get(c *fiber.Ctx) error {
	ctx, now := c.UserContext(), h.now()
	rows, err := h.db.QueryContext(ctx, `SELECT quarter, people, day FROM ru_crowd WHERE day >= $1 AND day < $2`,
		now.AddDate(0, 0, -history).Format("2006-01-02"), now.In(utils.ParisLocation).Format("2006-01-02"))
	if err != nil {
		return campus.ServerError(c, "restaurant crowd", err)
	}
	defer rows.Close()
	sums, days, all := map[int]int{}, map[time.Time]bool{}, []int{}
	for rows.Next() {
		var q, n int
		var day time.Time
		if err := rows.Scan(&q, &n, &day); err != nil {
			return campus.ServerError(c, "restaurant crowd", err)
		}
		sums[q] += n
		days[day] = true
		all = append(all, n)
	}
	// "Busy" is what the busiest tenth of the quarters look like, never less than twice the minimum.
	busy := float64(2 * minPeople)
	if len(all) > 0 {
		sort.Ints(all)
		busy = math.Max(busy, float64(all[len(all)*9/10]))
	}
	rhythm := []usual{}
	if len(days) >= minDays {
		quarters := make([]int, 0, len(sums))
		for q := range sums {
			quarters = append(quarters, q)
		}
		sort.Ints(quarters)
		for _, q := range quarters {
			mean := float64(sums[q]) / float64(len(days))
			rhythm = append(rhythm, usual{Time: fmt.Sprintf("%02d:%02d", q/4, q%4*15), Level: Level(mean, busy), Share: int(math.Min(100, math.Round(100*mean/busy)))})
		}
	}
	out := fiber.Map{"open": Open(now), "level": nil, "source": "none", "usual": rhythm, "place": fiber.Map{"latitude": h.lat, "longitude": h.lon, "radius": h.radius}}
	if Open(now) {
		n, err := h.inside(ctx)
		if err != nil {
			return campus.ServerError(c, "restaurant crowd", err)
		}
		if n >= minPeople {
			out["level"], out["source"] = Level(float64(n), busy), "live"
		} else {
			key := fmt.Sprintf("%02d:%02d", quarter(now)/4, quarter(now)%4*15)
			for _, u := range rhythm {
				if u.Time == key {
					out["level"], out["source"] = u.Level, "usual"
				}
			}
		}
	}
	return c.JSON(out)
}
