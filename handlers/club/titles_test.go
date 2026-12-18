package club

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/internal/database/dbtest"
)

func TestSetMemberTitle(t *testing.T) {
	db := dbtest.Open(t)
	seed := []string{
		`INSERT INTO newf (email, password, first_name, last_name) VALUES ('respo@imt-atlantique.net', 'x', 'Res', 'Po'), ('member@imt-atlantique.net', 'x', 'Mem', 'Ber'), ('other@imt-atlantique.net', 'x', 'Ot', 'Her')`,
		`INSERT INTO clubs (id_clubs, name, picture) VALUES (900, 'Club Test', 'p')`,
		`INSERT INTO roles (name) VALUES ('clubtest_respo') ON CONFLICT DO NOTHING`,
		`INSERT INTO newf_roles (email, id_roles) SELECT 'respo@imt-atlantique.net', id_roles FROM roles WHERE name = 'clubtest_respo'`,
		`INSERT INTO clubs_members (email, id_clubs) VALUES ('member@imt-atlantique.net', 900)`,
	}
	for _, q := range seed {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	publicID := func(email string) string {
		var id string
		if err := db.QueryRow(`SELECT public_id::text FROM newf WHERE email = $1`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	h := NewclubHandler(db)
	call := func(as, target, body string) (int, map[string]interface{}) {
		app := fiber.New()
		app.Use(func(c *fiber.Ctx) error { c.Locals("email", as); return c.Next() })
		app.Put("/club/:id/titles/:public_id", h.SetMemberTitle)
		app.Get("/club/:id/members", h.GetClubMembers)
		method, path := "PUT", "/club/900/titles/"+target
		if target == "" {
			method, path = "GET", "/club/900/members"
		}
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		out := map[string]interface{}{}
		_ = json.Unmarshal(raw, &out)
		return res.StatusCode, out
	}

	member, respo, other := publicID("member@imt-atlantique.net"), publicID("respo@imt-atlantique.net"), publicID("other@imt-atlantique.net")
	if code, _ := call("member@imt-atlantique.net", member, `{"title":"Président"}`); code != 403 {
		t.Errorf("a member set their own title: %d", code)
	}
	if code, out := call("respo@imt-atlantique.net", member, `{"title":"  Trésorière "}`); code != 200 || out["title"] != "Trésorière" {
		t.Errorf("respo sets title: %d %v", code, out)
	}
	if code, _ := call("respo@imt-atlantique.net", respo, `{"title":"Présidente"}`); code != 200 {
		t.Errorf("respo sets own title: %d", code)
	}
	if code, _ := call("respo@imt-atlantique.net", other, `{"title":"Président"}`); code != 404 {
		t.Errorf("title for someone outside the club: %d", code)
	}
	_, members := call("respo@imt-atlantique.net", "", "")
	list, _ := members["members"].([]interface{})
	if len(list) != 1 || list[0].(map[string]interface{})["title"] != "Trésorière" {
		t.Errorf("members: %v", members)
	}
	if code, out := call("respo@imt-atlantique.net", member, `{"title":null}`); code != 200 || out["title"] != nil {
		t.Errorf("remove title: %d %v", code, out)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM club_titles WHERE id_clubs = 900`).Scan(&n)
	if n != 1 {
		t.Errorf("titles left: %d", n)
	}
}
