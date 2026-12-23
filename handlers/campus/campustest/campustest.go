// Package campustest runs campus handlers against a real database, with fictional people.
package campustest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/internal/database/dbtest"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
)

type Announcer struct{ Sent []services.Announcement }

func (a *Announcer) Announce(_ context.Context, n services.Announcement) (push.EnqueueResult, error) {
	a.Sent = append(a.Sent, n)
	return push.EnqueueResult{}, nil
}

type M = map[string]any

type Fixture struct {
	T     *testing.T
	DB    *sql.DB
	App   *fiber.App
	Push  *Announcer
	IDs   map[string]string // public id by name
	Event int
}

const Club = 901

// New makes the people, a club ("BDE") and an event of tonight created by "orga". Requests are signed with the X-As
// header instead of a token.
func New(t *testing.T, people ...string) *Fixture {
	db := dbtest.Open(t)
	f := &Fixture{T: t, DB: db, Push: &Announcer{}, IDs: map[string]string{}}
	for _, name := range append([]string{"orga", "admin", "respo"}, people...) {
		var id string
		if err := db.QueryRow(`INSERT INTO newf (email, password, first_name, last_name) VALUES ($1, 'x', $2, 'Test') RETURNING public_id::text`, name+"@example.org", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.IDs[name] = id
		f.Exec(`INSERT INTO newf_roles SELECT $1, id_roles FROM roles WHERE name = 'NEWF'`, name+"@example.org")
	}
	f.Exec(`INSERT INTO newf_roles SELECT 'admin@example.org', id_roles FROM roles WHERE name = 'ADMIN'`)
	f.Exec(`INSERT INTO roles (name, description) VALUES ('bde_respo', '') ON CONFLICT DO NOTHING`)
	f.Exec(`INSERT INTO newf_roles SELECT 'respo@example.org', id_roles FROM roles WHERE name = 'bde_respo'`)
	f.Exec(`INSERT INTO clubs (id_clubs, name, picture) VALUES ($1, 'BDE', '')`, Club)
	if err := db.QueryRow(`INSERT INTO events (name, location, picture, start_date, end_date, creator, id_club)
		VALUES ('Soirée Tonus', 'Foyer', '', now() at time zone 'utc', (now() at time zone 'utc') + interval '6 hours', 'orga@example.org', $1) RETURNING id_events`, Club).Scan(&f.Event); err != nil {
		t.Fatal(err)
	}
	f.App = fiber.New()
	f.App.Use(func(c *fiber.Ctx) error { c.Locals("email", c.Get("X-As")+"@example.org"); return c.Next() })
	return f
}

func (f *Fixture) Exec(q string, args ...any) {
	f.T.Helper()
	if _, err := f.DB.Exec(q, args...); err != nil {
		f.T.Fatal(err)
	}
}

func (f *Fixture) Count(q string, args ...any) (n int) {
	f.T.Helper()
	if err := f.DB.QueryRow(q, args...).Scan(&n); err != nil {
		f.T.Fatal(err)
	}
	return n
}

// Call checks the status and returns the JSON answer.
func (f *Fixture) Call(status int, as, method, path string, body any) any {
	f.T.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-As", as)
	res, err := f.App.Test(req, -1)
	if err != nil {
		f.T.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != status {
		f.T.Fatalf("%s %s as %q: got %d, want %d: %s", method, path, as, res.StatusCode, status, raw)
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (f *Fixture) Map(status int, as, method, path string, body any) M {
	f.T.Helper()
	m, _ := f.Call(status, as, method, path, body).(M)
	return m
}
