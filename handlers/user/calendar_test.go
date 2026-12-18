package user

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/internal/database/dbtest"
)

func TestNormalizeCalendarURL(t *testing.T) {
	cases := map[string]string{
		"https://calendar.example.org/USR00000.ics": "https://calendar.example.org/USR00000.ics",
		"  webcal://example.org/cal.ics ":           "https://example.org/cal.ics",
		"WEBCALS://example.org/a.ics?token=x":       "https://example.org/a.ics?token=x",
		"http://example.org/plain.ics":              "http://example.org/plain.ics",
	}
	for in, want := range cases {
		got, err := NormalizeCalendarURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeCalendarURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", "ftp://example.org/a.ics", "not a url", "https://", "javascript:alert(1)"} {
		if _, err := NormalizeCalendarURL(bad); err == nil {
			t.Errorf("NormalizeCalendarURL(%q) should fail", bad)
		}
	}
}

func TestCalendarRoutes(t *testing.T) {
	db := dbtest.Open(t)
	email := "calendar@imt-atlantique.net"
	if _, err := db.Exec(`INSERT INTO newf (email, password, first_name, last_name) VALUES ($1, 'x', 'Cal', 'Endar')`, email); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	h := NewUserHandler(db, nil)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error { c.Locals("email", email); return c.Next() })
	app.Get("/me/calendar", h.GetCalendar)
	app.Put("/me/calendar", h.SetCalendar)

	call := func(method, body string) (int, CalendarResponse) {
		req := httptest.NewRequest(method, "/me/calendar", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		var out CalendarResponse
		_ = json.Unmarshal(raw, &out)
		return res.StatusCode, out
	}

	if code, out := call("GET", ""); code != 200 || out.URL != nil {
		t.Fatalf("empty get: %d %+v", code, out)
	}
	if code, out := call("PUT", `{"url":"webcal://calendar.example.org/USR00000.ics"}`); code != 200 || out.URL == nil || *out.URL != "https://calendar.example.org/USR00000.ics" {
		t.Fatalf("put: %d %+v", code, out)
	}
	if code, out := call("PUT", `{"url":"https://example.org/other.ics"}`); code != 200 || *out.URL != "https://example.org/other.ics" {
		t.Fatalf("replace: %d %+v", code, out)
	}
	if code, out := call("GET", ""); code != 200 || out.URL == nil || *out.URL != "https://example.org/other.ics" {
		t.Fatalf("get after put: %d %+v", code, out)
	}
	if code, _ := call("PUT", `{"url":"ftp://nope"}`); code != 400 {
		t.Fatalf("invalid url accepted: %d", code)
	}
	if code, out := call("PUT", `{"url":null}`); code != 200 || out.URL != nil {
		t.Fatalf("clear: %d %+v", code, out)
	}
	if code, out := call("GET", ""); code != 200 || out.URL != nil {
		t.Fatalf("get after clear: %d %+v", code, out)
	}
}
