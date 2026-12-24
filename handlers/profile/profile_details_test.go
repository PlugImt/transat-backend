package profile

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/internal/database/dbtest"
	"github.com/plugimt/transat-backend/models"
)

func TestProfileDetailsAndClubs(t *testing.T) {
	db := dbtest.Open(t)
	email := "social@imt-atlantique.net"
	seed := []string{
		`INSERT INTO newf (email, password, first_name, last_name) VALUES ('social@imt-atlantique.net', 'x', 'So', 'Cial')`,
		`INSERT INTO newf_roles (email, id_roles) SELECT 'social@imt-atlantique.net', id_roles FROM roles WHERE name = 'NEWF'`,
		`INSERT INTO clubs (id_clubs, name, picture) VALUES (901, 'BDE', 'p'), (902, 'Echecs', 'p'), (903, 'Voile', 'p')`,
		`INSERT INTO roles (name) VALUES ('bde_respo') ON CONFLICT DO NOTHING`,
		`INSERT INTO newf_roles (email, id_roles) SELECT 'social@imt-atlantique.net', id_roles FROM roles WHERE name = 'bde_respo'`,
		`INSERT INTO clubs_members (email, id_clubs) VALUES ('social@imt-atlantique.net', 902)`,
		`INSERT INTO club_titles (email, id_clubs, title) VALUES ('social@imt-atlantique.net', 901, 'Président')`,
	}
	for _, q := range seed {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	h := NewProfileHandler(db, nil)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error { c.Locals("email", email); return c.Next() })
	app.Get("/users/me", h.GetMyProfile)
	app.Patch("/users/me/profile", h.UpdateMyProfile)
	call := func(method, path, body string) (int, models.PublicProfile) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		var out models.PublicProfile
		_ = json.Unmarshal(raw, &out)
		return res.StatusCode, out
	}

	code, p := call("GET", "/users/me", "")
	if code != 200 || p.Socials == nil || p.Prompts == nil || p.Pronouns != "" {
		t.Fatalf("empty profile: %d %+v", code, p)
	}
	if p.Olimtpe != nil {
		t.Error("not in the team")
	}
	if len(p.Clubs) != 2 || p.Clubs[0].Name != "BDE" || !p.Clubs[0].IsRespo || p.Clubs[0].Title == nil || *p.Clubs[0].Title != "Président" || p.Clubs[1].Name != "Echecs" {
		t.Errorf("clubs: %+v", p.Clubs)
	}

	code, p = call("PATCH", "/users/me/profile", `{"pronouns":"il","hometown":"Nantes","accent_color":"#3366ff","socials":{"instagram":"@so.cial"},"prompts":[{"id":"ru_dish","answer":"Le couscous"}]}`)
	if code != 200 || p.Pronouns != "il" || p.Hometown != "Nantes" || p.AccentColor != "#3366FF" || p.Socials["instagram"] != "so.cial" || len(p.Prompts) != 1 {
		t.Fatalf("update: %d %+v", code, p)
	}
	// Fields left out keep their value.
	code, p = call("PATCH", "/users/me/profile", `{"bio":"Salut"}`)
	if code != 200 || p.Bio != "Salut" || p.Hometown != "Nantes" || len(p.Prompts) != 1 {
		t.Errorf("partial update: %d %+v", code, p)
	}
	// Two slots of the same past event count once, those to come do not.
	for _, q := range []string{
		`INSERT INTO olimtpe_team (email, duty) VALUES ('social@imt-atlantique.net', 'Communication')`,
		`INSERT INTO events (id_events, name, location, start_date, end_date, creator, id_club) SELECT i, 'x', 'x', now(), now(), 'social@imt-atlantique.net', 901 FROM generate_series(801, 802) i`,
		`INSERT INTO olimtpe_shifts (id, id_events, starts_at, ends_at) VALUES (1, 801, now() - interval '5 hours', now() - interval '3 hours'), (2, 801, now() - interval '3 hours', now() - interval '1 hour'), (3, 802, now(), now() + interval '1 hour')`,
		`INSERT INTO olimtpe_shift_people (id_shift, email) SELECT i, 'social@imt-atlantique.net' FROM generate_series(1, 3) i`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	if _, p = call("GET", "/users/me", ""); p.Olimtpe == nil || p.Olimtpe.Events != 1 || p.Olimtpe.Duty != "Communication" || p.Stats.RespoVSS != 1 {
		t.Errorf("team: %+v", p.Olimtpe)
	}
	// The evenings stay with whoever is not in the team.
	if _, err := db.Exec(`DELETE FROM olimtpe_team`); err != nil {
		t.Fatal(err)
	}
	if _, p = call("GET", "/users/me", ""); p.Olimtpe != nil || p.Stats.RespoVSS != 1 {
		t.Errorf("not in the team: %+v %+v", p.Olimtpe, p.Stats)
	}
	if code, _ := call("PATCH", "/users/me/profile", `{"accent_color":"blue"}`); code != 400 {
		t.Errorf("bad color accepted: %d", code)
	}
}
