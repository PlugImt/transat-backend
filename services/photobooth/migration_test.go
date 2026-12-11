package photobooth

import (
	"context"
	"fmt"
	"testing"

	"github.com/plugimt/transat-backend/internal/database/dbtest"
	"github.com/pressly/goose/v3"
)

// Migration 59 files every collage made without an event into new studio events, then requires an event.
func TestMigrationFilesLooseCollagesIntoEvents(t *testing.T) {
	db, dir := dbtest.OpenEmpty(t)
	if err := goose.UpTo(db, dir, 58); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	design := func(code, owner string, event any, age int, expired bool) {
		t.Helper()
		expires := "now() + interval '300 days'"
		if expired {
			expires = "now() - interval '1 day'"
		}
		exec(fmt.Sprintf(`INSERT INTO photobooth_designs (code, owner_email, name, document, event_id, created_at,
			updated_at, expires_at) VALUES ($1, $2, $1, '{}', $3, now() - make_interval(days => $4),
			now() - make_interval(days => $4), %s)`, expires), code, owner, event, age)
	}
	var kept int64
	if err := db.QueryRow(`INSERT INTO photobooth_events (name, event_date, created_by, source, code)
		VALUES ('Gala', '2026-11-20', 'alice@x.test', 'studio', 'BBBBBB') RETURNING id`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	design("KEPT22", "alice@x.test", kept, 1, false)
	// Alice has 8 loose collages: two events, the oldest six in the first.
	for i := range 8 {
		design(fmt.Sprintf("AAAAA%d", i+2), "alice@x.test", nil, 20-i, false)
	}
	// Bob's oldest collage has the code of an existing event: his event gets another one.
	design("BBBBBB", "bob@x.test", nil, 3, false)
	design("CCCCCC", "bob@x.test", nil, 1, true) // expired: deleted

	if err := goose.UpTo(db, dir, 59); err != nil {
		t.Fatalf("upgrade: %v", err)
	}

	type ev struct {
		name, code string
		designs    int
	}
	events := map[string][]ev{}
	rows, err := db.Query(`SELECT e.created_by, e.name, e.code, count(d.id) FROM photobooth_events e
		LEFT JOIN photobooth_designs d ON d.event_id = e.id GROUP BY e.id ORDER BY e.created_by, e.id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var owner string
		var e ev
		if err := rows.Scan(&owner, &e.name, &e.code, &e.designs); err != nil {
			t.Fatal(err)
		}
		events[owner] = append(events[owner], e)
	}
	rows.Close()
	if got := fmt.Sprint(events["alice@x.test"]); got != "[{Gala BBBBBB 1} {Mes collages AAAAA2 6} {Mes collages (2) AAAAA8 2}]" {
		t.Fatalf("alice's events %s", got)
	}
	bob := events["bob@x.test"]
	if len(bob) != 1 || bob[0].name != "Mes collages" || bob[0].designs != 1 || bob[0].code == "BBBBBB" {
		t.Fatalf("bob's events %+v", bob)
	}
	if _, ok := NormalizeDesignCode(bob[0].code); !ok {
		t.Fatalf("bob's event code %q", bob[0].code)
	}

	// The new events work like any other, and a collage needs an event from now on.
	svc := NewService(db, newFakeDrive("root"), "root", "https://transat.dev/photobooth/")
	got, err := svc.BoothEventByCode(context.Background(), "AAAAA2")
	if err != nil || len(got.Designs) != 6 || got.Designs[0].Code != "AAAAA2" {
		t.Fatalf("migrated event by code %+v %v", got, err)
	}
	if _, err := db.Exec(`INSERT INTO photobooth_designs (code, owner_email, name, document, expires_at)
		VALUES ('DDDDDD', 'bob@x.test', 'x', '{}', now() + interval '1 day')`); err == nil {
		t.Fatal("a collage without an event was stored")
	}
	exec(`DELETE FROM photobooth_events WHERE id = $1`, kept)
	var left int
	_ = db.QueryRow(`SELECT count(*) FROM photobooth_designs WHERE code = 'KEPT22'`).Scan(&left)
	if left != 0 {
		t.Fatal("a deleted event left its collage")
	}

	if err := goose.DownTo(db, dir, 58); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	exec(`INSERT INTO photobooth_designs (code, owner_email, name, document, expires_at)
		VALUES ('DDDDDD', 'bob@x.test', 'x', '{}', now() + interval '1 day')`)
}
