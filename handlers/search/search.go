// Package search looks for something everywhere on the campus at once. People are never searched, on purpose.
package search

import (
	"context"
	"database/sql"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/handlers/restaurant"
)

type Result struct {
	Kind    string `json:"kind"`
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	Picture string `json:"picture"`
	// Date of an event or an album, as YYYY-MM-DD.
	Date *string `json:"date"`
}

type Handler struct{ db *sql.DB }

func NewHandler(db *sql.DB) *Handler { return &Handler{db: db} }

// source is one kind of result: its query takes the pattern as $1 and gives id, title, detail, picture, date.
type source struct{ kind, query string }

func sources() []source {
	like := func(columns ...string) string {
		parts := make([]string, len(columns))
		for i, c := range columns {
			parts[i] = campus.Plain("COALESCE("+c+", '')") + ` LIKE ` + campus.Plain(`$1`)
		}
		return "(" + strings.Join(parts, " OR ") + ")"
	}
	return []source{
		{"club", `SELECT id_clubs, name, COALESCE(description, ''), picture, NULL::text FROM clubs WHERE ` + like("name", "description") + `
			ORDER BY ` + like("name") + ` DESC, name LIMIT 8`},
		// Those to come first, then the latest.
		{"event", `SELECT id_events, name, location, COALESCE(picture, ''), to_char(start_date, 'YYYY-MM-DD') FROM events WHERE ` + like("name", "location") + `
			ORDER BY end_date >= now() DESC, abs(extract(epoch FROM start_date - now())) LIMIT 8`},
		{"dish", `SELECT a.id_restaurant_articles, a.name, '', '', to_char(a.last_time_served, 'YYYY-MM-DD') FROM restaurant_articles a WHERE ` + like("a.name") + `
			ORDER BY a.last_time_served DESC NULLS LAST LIMIT 8`},
		{"album", `SELECT id_photo_albums, title, photo_count::text, '', to_char(event_date, 'YYYY-MM-DD') FROM photo_albums
			WHERE visibility = 'published' AND deleted_at IS NULL AND NOT hidden AND photo_count > 0 AND ` + like("title") + ` ORDER BY event_date DESC NULLS LAST LIMIT 8`},
		{"item", `SELECT e.id_reservation_element, e.name, COALESCE(c.name, ''), '', NULL::text FROM reservation_element e LEFT JOIN clubs c ON c.id_clubs = e.id_clubs
			WHERE ` + like("e.name", "e.description") + ` ORDER BY e.name LIMIT 8`},
	}
}

func (h *Handler) find(ctx context.Context, s source, pattern string, out []Result) ([]Result, error) {
	rows, err := h.db.QueryContext(ctx, s.query, pattern)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		r := Result{Kind: s.kind}
		if err := rows.Scan(&r.ID, &r.Title, &r.Detail, &r.Picture, &r.Date); err != nil {
			return out, err
		}
		if s.kind == "dish" {
			r.Title = restaurant.DishName(r.Title)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Get searches: GET /search?q=.
func (h *Handler) Get(c *fiber.Ctx) error {
	q := strings.Join(strings.Fields(c.Query("q")), " ")
	out := []Result{}
	if len([]rune(q)) < 2 || campus.TooLong(q, 80) {
		return c.JSON(out)
	}
	for _, s := range sources() {
		var err error
		if out, err = h.find(c.UserContext(), s, campus.Pattern(q), out); err != nil {
			return campus.ServerError(c, "search "+s.kind, err)
		}
	}
	return c.JSON(out)
}
