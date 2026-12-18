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
	if code, _ := call("PATCH", "/users/me/profile", `{"accent_color":"blue"}`); code != 400 {
		t.Errorf("bad color accepted: %d", code)
	}
}
