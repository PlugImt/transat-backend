package olimtpe_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/olimtpe"
	"github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/internal/database/dbtest"
	"github.com/plugimt/transat-backend/middlewares"
	"github.com/plugimt/transat-backend/routes"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"github.com/plugimt/transat-backend/utils"
)

type recorder struct{ sent []services.Announcement }

func (r *recorder) Announce(_ context.Context, a services.Announcement) (push.EnqueueResult, error) {
	r.sent = append(r.sent, a)
	return push.EnqueueResult{}, nil
}

func (r *recorder) last(t *testing.T) []string {
	t.Helper()
	if len(r.sent) == 0 {
		t.Fatal("nobody was alerted")
	}
	return r.sent[len(r.sent)-1].Audience.Emails
}

type fixture struct {
	t     *testing.T
	db    *sql.DB
	app   *fiber.App
	h     *olimtpe.Handler
	push  *recorder
	ids   map[string]string // public id by name
	event int
}

const key = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUV"

func newFixture(t *testing.T) *fixture {
	db := dbtest.Open(t)
	t.Setenv("JWT_SECRET", "test-secret")
	middlewares.InitJWTMiddleware(db)
	f := &fixture{t: t, db: db, push: &recorder{}, ids: map[string]string{}}
	for _, name := range []string{"ref1", "ref2", "comm", "respo", "late", "student", "admin"} {
		var id string
		if err := db.QueryRow(`INSERT INTO newf (email, password, first_name, last_name, password_updated_date) VALUES ($1, 'x', $2, 'Élodie-Test', now() - interval '1 day') RETURNING public_id::text`,
			name+"@example.org", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.ids[name] = id
		role := "NEWF"
		if name == "admin" {
			role = "ADMIN"
		}
		f.exec(`INSERT INTO newf_roles (email, id_roles) SELECT $1, id_roles FROM roles WHERE name = $2`, name+"@example.org", role)
	}
	f.exec(`INSERT INTO clubs (id_clubs, name, picture) VALUES (901, 'BDE', 'p')`)
	if err := db.QueryRow(`INSERT INTO events (name, location, start_date, end_date, creator, id_club)
		VALUES ('Soirée', 'Foyer', now() at time zone 'utc', (now() at time zone 'utc') + interval '6 hours', 'student@example.org', 901) RETURNING id_events`).Scan(&f.event); err != nil {
		t.Fatal(err)
	}
	f.h = olimtpe.NewHandler(db, f.push)
	f.app = fiber.New(fiber.Config{StrictRouting: true})
	// The filters every other route goes through.
	f.app.Use(middlewares.SkipPrivate(middlewares.ValidationMiddleware()))
	f.app.Use(middlewares.SkipPrivate(middlewares.SQLInjectionProtectionMiddleware()))
	f.app.Use(middlewares.SkipPrivate(middlewares.StatisticsMiddleware(services.NewStatisticsService(db))))
	routes.SetupOlimtpeRoutes(f.app, db, f.h)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// call sends a request as somebody ("" for no session) and checks the status.
func (f *fixture) call(want int, who, method, path string, body any, headers ...string) map[string]any {
	f.t.Helper()
	raw := f.raw(want, who, method, path, body, headers...)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (f *fixture) raw(want int, who, method, path string, body any, headers ...string) []byte {
	f.t.Helper()
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if who != "" {
		token, err := utils.GenerateJWT(who+"@example.org", nil, "")
		if err != nil {
			f.t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := f.app.Test(req, 10000)
	if err != nil {
		f.t.Fatal(err)
	}
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		f.t.Fatalf("%s %s as %q: got %d, want %d: %s", method, path, who, res.StatusCode, want, out)
	}
	return out
}

type m = map[string]any

// staff sets two referents, one member, and "respo" on duty now while "late" comes later.
func (f *fixture) staff() {
	f.call(204, "admin", "PUT", "/olimtpe/team/"+f.ids["ref1"], m{"is_referent": true, "phone": "06 00 00 00 01"})
	f.call(204, "admin", "PUT", "/olimtpe/team/"+f.ids["ref2"], m{"is_referent": true, "phone": "06 00 00 00 02"})
	f.call(204, "admin", "PUT", "/olimtpe/team/"+f.ids["comm"], m{"duty": "Communication"})
	now := time.Now()
	f.call(200, "comm", "PUT", fmt.Sprintf("/olimtpe/events/%d", f.event), m{"shifts": []m{
		{"starts_at": now.Add(-time.Hour), "ends_at": now.Add(time.Hour), "people": []m{{"public_id": f.ids["respo"]}}},
		{"starts_at": now.Add(time.Hour), "ends_at": now.Add(3 * time.Hour), "people": []m{{"public_id": f.ids["late"]}, {"public_id": f.ids["ref2"]}, {"public_id": f.ids["comm"], "is_referent": true}}},
	}})
}

func (f *fixture) reports(who string) []olimtpe.Report {
	f.t.Helper()
	var out []olimtpe.Report
	if err := json.Unmarshal(f.raw(200, who, "GET", "/olimtpe/reports", nil), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func sorted(in []string) string { in = slices.Clone(in); slices.Sort(in); return strings.Join(in, ",") }

func TestTeamAndDuty(t *testing.T) {
	f := newFixture(t)
	// Only the respos of the club and admins change the team and the contacts; "student" organizes the event.
	f.exec(`INSERT INTO clubs (id_clubs, name, picture) VALUES (902, 'OL''IMT''PE', 'p')`)
	f.exec(`INSERT INTO roles (name, description) VALUES ('ol''imt''pe_respo', '')`)
	f.exec(`INSERT INTO newf_roles (email, id_roles) SELECT 'late@example.org', id_roles FROM roles WHERE name = 'ol''imt''pe_respo'`)
	f.call(403, "student", "PUT", "/olimtpe/team/"+f.ids["student"], m{"is_referent": true, "phone": "0600000000"})
	f.call(403, "respo", "PUT", fmt.Sprintf("/olimtpe/events/%d", f.event), m{"shifts": []m{}})
	f.call(200, "student", "PUT", fmt.Sprintf("/olimtpe/events/%d", f.event), m{"shifts": []m{}})
	f.call(404, "student", "PUT", "/olimtpe/events/999999", m{"shifts": []m{}})
	f.call(200, "student", "GET", "/olimtpe/people?q=ref", nil)
	f.call(401, "", "GET", "/olimtpe", nil)
	f.call(400, "admin", "PUT", "/olimtpe/team/"+f.ids["ref1"], m{"is_referent": true})
	f.staff()
	f.call(403, "comm", "PUT", "/olimtpe/team/"+f.ids["student"], m{"duty": "x"})
	f.call(403, "ref1", "PUT", "/olimtpe/team/"+f.ids["student"], m{"duty": "x"})
	f.call(403, "ref1", "POST", "/olimtpe/contacts", m{"section": "school", "name": "x", "phone": "17"})
	if r := f.call(200, "ref1", "GET", "/olimtpe", nil)["rights"].(m); r["can_manage"] != false || r["can_plan"] != true {
		t.Errorf("rights of a referent: %v", r)
	}
	f.call(403, "comm", "POST", "/olimtpe/contacts", m{"section": "school", "name": "x", "phone": "17"})

	page := f.call(200, "student", "GET", "/olimtpe", nil)
	team := page["team"].([]any)
	if len(team) != 3 || team[0].(m)["phone"] != "06 00 00 00 01" || team[2].(m)["duty"] != "Communication" {
		t.Errorf("team: %v", team)
	}
	if len(page["contacts"].([]any)) != 3 || page["has_reports"] != false {
		t.Errorf("page: %v", page)
	}
	shifts := page["events"].([]any)[0].(m)["shifts"].([]any)
	if len(shifts) != 2 || len(shifts[1].(m)["people"].([]any)) != 3 {
		t.Errorf("shifts: %v", shifts)
	}
	// Being a referent comes from the team, whatever an app says about an evening.
	for _, p := range shifts[1].(m)["people"].([]any) {
		if p.(m)["is_referent"] != (p.(m)["first_name"] == "ref2") {
			t.Errorf("referent for an evening: %v", p)
		}
	}
	if strings.Contains(string(f.raw(200, "student", "GET", "/olimtpe", nil)), "@example.org") {
		t.Error("the page shows accounts' emails")
	}
	// A bad slot changes nothing.
	now := time.Now()
	f.call(400, "comm", "PUT", fmt.Sprintf("/olimtpe/events/%d", f.event), m{"shifts": []m{{"starts_at": now, "ends_at": now.Add(-time.Hour), "people": []m{{"public_id": f.ids["respo"]}}}}})
	f.call(400, "comm", "PUT", fmt.Sprintf("/olimtpe/events/%d", f.event), m{"shifts": []m{{"starts_at": now, "ends_at": now.Add(time.Hour), "people": []m{{"public_id": "00000000-0000-4000-8000-000000000000"}}}}})
	if got := f.call(200, "student", "GET", fmt.Sprintf("/olimtpe/events/%d", f.event), nil)["shifts"].([]any); len(got) != 2 {
		t.Errorf("slots lost: %v", got)
	}
	// Names are found without accents or order.
	if got := f.raw(200, "comm", "GET", "/olimtpe/people?q=elodie%20test%20ref", nil); !strings.Contains(string(got), f.ids["ref1"]) {
		t.Errorf("search: %s", got)
	}
	contact := f.call(200, "late", "POST", "/olimtpe/contacts", m{"section": "school", "name": "Infirmerie", "phone": "02 00 00 00 00"})
	f.call(200, "late", "PUT", fmt.Sprintf("/olimtpe/contacts/%v", contact["id"]), m{"section": "school", "name": "Infirmerie", "address": "Bureau 1"})
	f.call(204, "late", "DELETE", fmt.Sprintf("/olimtpe/contacts/%v", contact["id"]), nil)
}

func TestAnonymousReportLeavesNoTrace(t *testing.T) {
	f := newFixture(t)
	f.staff()
	f.call(200, "student", "GET", "/olimtpe", nil)
	// Even with a session sent by mistake, and with punctuation the general filters refuse.
	got := f.call(201, "student", "POST", "/olimtpe/anonymous/reports", m{
		"key": key, "urgent": true, "kind": "victim", "place": "Foyer; près du bar -- côté droit", "message": strings.Repeat("é", 900), "event_id": f.event})
	if got["anonymous"] != true || got["seen"] != false {
		t.Errorf("answer: %v", got)
	}
	if to := sorted(f.push.last(t)); to != "ref1@example.org,ref2@example.org,respo@example.org" {
		t.Errorf("alerted: %s", to)
	}
	if err := i18n.Init(); err != nil {
		t.Fatal(err)
	}
	title, body := f.push.sent[0].Compose("fr", i18n.GetLocalizer("fr"))
	if title != "OL'IMT'PE : urgent" || strings.Contains(title+body, "Foyer") {
		t.Errorf("notification: %q %q", title, body)
	}
	reports := f.reports("ref1")
	if len(reports) != 1 || !reports[0].Anonymous || reports[0].Reporter != nil || !reports[0].NeedsAnswer || reports[0].EventName != "Soirée" {
		t.Fatalf("reports: %+v", reports)
	}

	// The author appears in no column of any table that this could have written, nor does the key.
	time.Sleep(300 * time.Millisecond) // statistics are written in the background
	rows, err := f.db.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'
		AND (table_name LIKE 'olimtpe%' OR table_name LIKE '%statistics%' OR table_name LIKE 'push%')`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		_ = rows.Scan(&name)
		tables = append(tables, name)
	}
	rows.Close()
	if len(tables) < 8 {
		t.Fatalf("tables: %v", tables)
	}
	for _, table := range tables {
		var n int
		if err := f.db.QueryRow(`SELECT count(*) FROM ` + table + ` x WHERE x::text LIKE '%student@%' OR x::text LIKE '%` + f.ids["student"] + `%' OR x::text LIKE '%` + key + `%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			t.Errorf("%s knows the author", table)
		}
	}
	var n int
	_ = f.db.QueryRow(`SELECT count(*) FROM request_statistics WHERE endpoint ILIKE '%olimtpe%'`).Scan(&n)
	if n != 0 {
		t.Errorf("%d requests in the statistics", n)
	}
	// The database itself refuses a name on an anonymous report.
	if _, err := f.db.Exec(`UPDATE olimtpe_reports SET email = 'student@example.org'`); err == nil {
		t.Error("an anonymous report accepted an email")
	}
}

func TestConversation(t *testing.T) {
	f := newFixture(t)
	f.staff()
	mine := []string{olimtpe.KeyHeader, key}
	f.call(201, "", "POST", "/olimtpe/anonymous/reports", m{"key": key, "message": "Bonjour"})
	if to := sorted(f.push.last(t)); to != "ref1@example.org,ref2@example.org" {
		t.Errorf("without an event only referents are alerted: %s", to)
	}
	// Sent again after a lost answer: same report, no second alert.
	alerts := len(f.push.sent)
	f.call(200, "", "POST", "/olimtpe/anonymous/reports", m{"key": key, "message": "Bonjour"})
	if len(f.push.sent) != alerts || len(f.reports("ref1")) != 1 {
		t.Error("sending again made a second report")
	}
	id := f.reports("ref1")[0].ID
	f.call(200, "ref1", "GET", "/olimtpe/reports/"+id, nil)
	if got := f.call(200, "", "GET", "/olimtpe/anonymous/report", nil, mine...); got["seen"] != true {
		t.Errorf("not seen: %v", got)
	}
	f.call(200, "ref1", "POST", "/olimtpe/reports/"+id+"/messages", m{"body": "On est là ; tu veux qu'on t'appelle ?"})
	if f.reports("ref2")[0].NeedsAnswer {
		t.Error("answered, yet waiting for an answer")
	}
	got := f.call(200, "", "POST", "/olimtpe/anonymous/report/messages", m{"body": "Oui"}, mine...)
	if messages := got["messages"].([]any); len(messages) != 2 || messages[0].(m)["author"] != "ref1" || messages[1].(m)["from_team"] != false {
		t.Errorf("messages: %v", messages)
	}
	if !f.reports("ref2")[0].NeedsAnswer || f.push.sent[len(f.push.sent)-1].Kind != "olimtpe_message" {
		t.Error("the team was not told about the message")
	}
	f.call(200, "ref2", "PATCH", "/olimtpe/reports/"+id, m{"status": "closed"})
	if got := f.call(200, "", "POST", "/olimtpe/anonymous/report/messages", m{"body": "Encore"}, mine...); got["status"] != "in_progress" {
		t.Errorf("not reopened: %v", got)
	}
	// Without the right key there is nothing.
	f.call(404, "", "GET", "/olimtpe/anonymous/report", nil)
	f.call(404, "ref1", "GET", "/olimtpe/anonymous/report", nil, olimtpe.KeyHeader, strings.Repeat("a", 43))
	f.call(204, "", "DELETE", "/olimtpe/anonymous/report", nil, mine...)
	if len(f.reports("ref1")) != 0 {
		t.Error("deleted by its author, still there")
	}
}

func TestWhoReads(t *testing.T) {
	f := newFixture(t)
	f.call(409, "", "POST", "/olimtpe/anonymous/reports", m{"key": key, "message": "Personne ?"})
	f.staff()
	f.call(201, "student", "POST", "/olimtpe/reports", m{"key": key, "kind": "witness", "message": "x", "event_id": f.event, "phone": "+33 6 00 00 00 00",
		"excluded": []string{strings.ToUpper(f.ids["ref2"])}})
	if to := sorted(f.push.last(t)); to != "ref1@example.org,respo@example.org" {
		t.Errorf("alerted: %s", to)
	}
	r := f.reports("ref1")[0]
	if r.Reporter == nil || r.Reporter.FirstName != "student" || r.Phone == "" || len(r.NotSharedWith) != 1 || !strings.HasPrefix(r.NotSharedWith[0], "ref2") {
		t.Errorf("signed report: %+v", r)
	}
	// Excluded, not on duty, member without the role, admin: nobody else, and never a hint that it exists.
	for _, who := range []string{"ref2", "late", "comm", "student", "admin"} {
		if len(f.reports(who)) != 0 {
			t.Errorf("%s reads the report", who)
		}
		f.call(404, who, "GET", "/olimtpe/reports/"+r.ID, nil)
		f.call(404, who, "POST", "/olimtpe/reports/"+r.ID+"/messages", m{"body": "x"})
		f.call(404, who, "PATCH", "/olimtpe/reports/"+r.ID, m{"status": "closed"})
	}
	f.call(409, "ref1", "POST", "/olimtpe/reports/"+r.ID+"/share", m{"public_id": f.ids["ref2"]})
	// People on duty lose access a day later, referents keep it and can hand over to a new referent.
	f.exec(`UPDATE olimtpe_reports SET created_at = now() - interval '25 hours'`)
	if len(f.reports("respo")) != 0 || len(f.reports("ref1")) != 1 {
		t.Error("access after a day")
	}
	f.call(204, "admin", "PUT", "/olimtpe/team/"+f.ids["late"], m{"is_referent": true, "phone": "0600000003"})
	if len(f.reports("late")) != 0 {
		t.Error("a new referent reads old reports")
	}
	f.call(200, "ref1", "POST", "/olimtpe/reports/"+r.ID+"/share", m{"public_id": f.ids["late"]})
	f.call(204, "admin", "DELETE", "/olimtpe/team/"+f.ids["ref1"], nil)
	f.call(204, "admin", "PUT", "/olimtpe/team/"+f.ids["ref1"], m{"is_referent": true, "phone": "0600000001"})
	if len(f.reports("late")) != 1 || len(f.reports("ref1")) != 0 {
		t.Error("handover")
	}
	// Everybody excluded: refused rather than lost.
	f.call(409, "", "POST", "/olimtpe/anonymous/reports", m{"key": strings.Repeat("b", 43), "message": "x", "excluded": []string{f.ids["ref1"], f.ids["ref2"], f.ids["late"]}})
	f.call(400, "", "POST", "/olimtpe/anonymous/reports", m{"key": strings.Repeat("c", 43)})
	f.call(400, "", "POST", "/olimtpe/anonymous/reports", m{"key": "short", "message": "x"})
}

func TestRemindersAndPurge(t *testing.T) {
	f := newFixture(t)
	f.staff()
	f.call(201, "", "POST", "/olimtpe/anonymous/reports", m{"key": key, "urgent": true, "place": "Foyer"})
	remind := func(age string, want int) {
		t.Helper()
		f.exec(`UPDATE olimtpe_reports SET created_at = now() - $1::interval`, age)
		if err := f.h.Remind(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(f.push.sent) != want {
			t.Errorf("after %s: %d alerts, want %d", age, len(f.push.sent), want)
		}
	}
	remind("1 minute", 1)
	remind("4 minutes", 2)
	remind("5 minutes", 2)
	remind("9 minutes", 3)
	if a, b := f.push.sent[1].DedupeKey, f.push.sent[2].DedupeKey; a == b {
		t.Error("reminders share a key and would be dropped")
	}
	f.call(200, "ref1", "GET", "/olimtpe/reports/"+f.reports("ref1")[0].ID, nil)
	remind("20 minutes", 3)

	purge := func(want int64) {
		t.Helper()
		if n, err := f.h.Purge(context.Background()); err != nil || n != want {
			t.Errorf("purged %d (%v), want %d", n, err, want)
		}
	}
	purge(0)
	f.exec(`UPDATE olimtpe_reports SET status = 'closed', closed_at = now() - interval '91 days'`)
	purge(1)
}
