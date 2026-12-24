// Package tickets serves the free tickets of events: taking one, the waiting list, and checking QR codes at the
// door, also from a phone that has no network at that moment.
package tickets

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/plugimt/transat-backend/handlers/campus"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"github.com/plugimt/transat-backend/utils"
)

const (
	maxCapacity = 5000
	maxScanners = 50
	maxBatch    = 500
	codePrefix  = "TRANSAT1"
)

type Handler struct {
	db       *sql.DB
	announce campus.Announcer
	now      func() time.Time
}

func NewHandler(db *sql.DB, announcer campus.Announcer) *Handler {
	return &Handler{db: db, announce: announcer, now: time.Now}
}

// Code is what the QR code holds: TRANSAT1:event:ticket:signature, in capitals and hexadecimal so that it fits in
// a small code read from far away.
func Code(key *ecdsa.PrivateKey, event int, ticket string) (string, error) {
	payload := fmt.Sprintf("%s:%d:%s", codePrefix, event, strings.ToUpper(ticket))
	digest := sha256.Sum256([]byte(payload))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	return payload + ":" + strings.ToUpper(hex.EncodeToString(sig)), nil
}

// Verify returns the event and the ticket of a code signed with the key.
func Verify(key *ecdsa.PublicKey, code string) (event int, ticket string, ok bool) {
	parts := strings.Split(code, ":")
	if len(parts) != 4 || parts[0] != codePrefix {
		return 0, "", false
	}
	event, err := strconv.Atoi(parts[1])
	sig, err2 := hex.DecodeString(parts[3])
	if err != nil || err2 != nil {
		return 0, "", false
	}
	digest := sha256.Sum256([]byte(strings.Join(parts[:3], ":")))
	return event, strings.ToLower(parts[2]), ecdsa.VerifyASN1(key, digest[:], sig)
}

type settings struct {
	Capacity *int
	OpensAt  *time.Time
	ClosesAt *time.Time
	Waitlist bool
	// url is the ticket office when tickets are sold elsewhere; empty when they are taken in the app.
	url     string
	enabled bool
	key     *ecdsa.PrivateKey
	name    string
	end     time.Time
}

// load reads the ticketing of an event; found is false when it has none. sql.ErrNoRows: no such event.
func (h *Handler) load(ctx context.Context, q campus.Queryer, event int, lock string) (s settings, found bool, err error) {
	if err = q.QueryRowContext(ctx, `SELECT name, COALESCE(end_date, start_date + interval '6 hours') FROM events WHERE id_events = $1`, event).Scan(&s.name, &s.end); err != nil {
		return s, false, err
	}
	var der []byte
	err = q.QueryRowContext(ctx, `SELECT capacity, opens_at, closes_at, waitlist, url, enabled, private_key FROM event_ticketing WHERE id_events = $1`+lock, event).
		Scan(&s.Capacity, &s.OpensAt, &s.ClosesAt, &s.Waitlist, &s.url, &s.enabled, &der)
	if errors.Is(err, sql.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return s, false, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return s, false, errors.New("unexpected ticket key")
	}
	s.key = key
	return s, true, nil
}

type ticket struct {
	ID        string     `json:"id"`
	Status    string     `json:"status"`
	Code      string     `json:"code,omitempty"`
	Position  int        `json:"position,omitempty"`
	ScannedAt *time.Time `json:"scanned_at"`
}

func eventID(c *fiber.Ctx) (int, bool) {
	id, err := strconv.Atoi(c.Params("id"))
	return id, err == nil && id > 0
}

// problem turns "no such event" into a 404.
func problem(c *fiber.Ctx, what string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return campus.NotFound(c)
	}
	return campus.ServerError(c, what, err)
}

func (h *Handler) canScan(ctx context.Context, who string, event int) (manage, scan bool, err error) {
	manage, err = campus.ManagesEvent(ctx, h.db, who, event)
	if err != nil || manage {
		return manage, manage, err
	}
	err = h.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM event_scanners WHERE id_events = $1 AND email = $2)`, event, who).Scan(&scan)
	return false, scan, err
}

// Get returns the ticketing of an event as the caller sees it: GET /event/:id/tickets.
func (h *Handler) Get(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return campus.Invalid(c, "Invalid event")
	}
	return h.send(c, id)
}

func (h *Handler) send(c *fiber.Ctx, id int) error {
	ctx, who := c.UserContext(), campus.Email(c)
	manage, scan, err := h.canScan(ctx, who, id)
	if err != nil {
		return problem(c, "tickets", err)
	}
	s, found, err := h.load(ctx, h.db, id, "")
	if err != nil {
		return problem(c, "tickets", err)
	}
	out := fiber.Map{"enabled": found && s.enabled, "can_manage": manage, "can_scan": scan && found, "mine": nil}
	if !found {
		return c.JSON(out)
	}
	var valid, waiting, scanned int
	if err := h.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE status = 'valid'), count(*) FILTER (WHERE status = 'waiting'),
		count(scanned_at) FROM event_tickets WHERE id_events = $1`, id).Scan(&valid, &waiting, &scanned); err != nil {
		return campus.ServerError(c, "ticket counts", err)
	}
	out["capacity"], out["closes_at"], out["waitlist"] = s.Capacity, s.ClosesAt, s.Waitlist
	out["valid"], out["waiting"] = valid, waiting
	out["opens_at"], out["external"] = s.OpensAt, s.url != ""
	open := s.enabled && h.open(s)
	out["open"] = open
	// The link is a secret until the opening: the app cannot show what it does not get.
	if s.url != "" && (open || manage) {
		out["url"] = s.url
	}
	mine, err := h.mine(ctx, s, id, who)
	if err != nil {
		return campus.ServerError(c, "ticket", err)
	}
	if mine != nil {
		out["mine"] = mine
	}
	if manage || scan {
		out["scanned"] = scanned
	}
	if manage {
		people, err := h.scanners(ctx, id)
		if err != nil {
			return campus.ServerError(c, "scanners", err)
		}
		out["scanners"] = people
	}
	return c.JSON(out)
}

func (h *Handler) open(s settings) bool {
	now := h.now()
	return now.Before(s.end) && (s.OpensAt == nil || !now.Before(*s.OpensAt)) && (s.ClosesAt == nil || now.Before(*s.ClosesAt))
}

func (h *Handler) mine(ctx context.Context, s settings, event int, who string) (*ticket, error) {
	var t ticket
	err := h.db.QueryRowContext(ctx, `
		SELECT t.id::text, t.status, t.scanned_at, CASE WHEN t.status = 'waiting' THEN
			(SELECT count(*) FROM event_tickets o WHERE o.id_events = t.id_events AND o.status = 'waiting' AND (o.created_at, o.id) <= (t.created_at, t.id)) ELSE 0 END
		FROM event_tickets t WHERE t.id_events = $1 AND t.email = $2`, event, who).Scan(&t.ID, &t.Status, &t.ScannedAt, &t.Position)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.Status == "valid" {
		t.Code, err = Code(s.key, event, t.ID)
	}
	return &t, err
}

func (h *Handler) scanners(ctx context.Context, event int) ([]campus.Person, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT `+campus.PersonColumns+` FROM event_scanners s JOIN newf n ON n.email = s.email
		WHERE s.id_events = $1 ORDER BY n.first_name, n.last_name`, event)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []campus.Person{}
	for rows.Next() {
		var p campus.Person
		if err := rows.Scan(p.Fields()...); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// manager answers the refusal itself and returns 0 when the caller may not organize the event.
func (h *Handler) manager(c *fiber.Ctx) (int, error) {
	id, ok := eventID(c)
	if !ok {
		return 0, campus.Invalid(c, "Invalid event")
	}
	manage, err := campus.ManagesEvent(c.UserContext(), h.db, campus.Email(c), id)
	if err != nil {
		return 0, problem(c, "rights", err)
	}
	if !manage {
		return 0, campus.Forbidden(c)
	}
	return id, nil
}

// Set switches tickets on, off, or changes their rules: PUT /event/:id/tickets.
// Switching them off keeps those already taken: they come back when it is switched on again.
func (h *Handler) Set(c *fiber.Ctx) error {
	id, err := h.manager(c)
	if id == 0 {
		return err
	}
	var req struct {
		Enabled  bool       `json:"enabled"`
		Capacity *int       `json:"capacity"`
		OpensAt  *time.Time `json:"opens_at"`
		ClosesAt *time.Time `json:"closes_at"`
		Waitlist bool       `json:"waitlist"`
		URL      string     `json:"url"`
	}
	if err := c.BodyParser(&req); err != nil || (req.Capacity != nil && (*req.Capacity < 1 || *req.Capacity > maxCapacity)) ||
		(req.OpensAt != nil && req.ClosesAt != nil && !req.OpensAt.Before(*req.ClosesAt)) {
		return campus.Invalid(c, "Invalid tickets")
	}
	if req.URL = strings.TrimSpace(req.URL); req.URL != "" {
		if u, err := url.Parse(req.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || campus.TooLong(req.URL, 500) {
			return campus.Fail(c, fiber.StatusBadRequest, "url", "Invalid link")
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return campus.ServerError(c, "ticket key", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return campus.ServerError(c, "ticket key", err)
	}
	ctx := c.UserContext()
	var promoted []string
	err = h.locked(ctx, func(tx *sql.Tx) error {
		// The key never changes once made: tickets already taken must stay valid.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO event_ticketing (id_events, enabled, capacity, closes_at, waitlist, private_key, opens_at, url) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (id_events) DO UPDATE SET enabled = EXCLUDED.enabled, capacity = EXCLUDED.capacity, closes_at = EXCLUDED.closes_at, waitlist = EXCLUDED.waitlist,
				opens_at = EXCLUDED.opens_at, url = EXCLUDED.url,
				-- Put off: people are told again when it opens.
				opening_notified_at = CASE WHEN EXCLUDED.opens_at > $9 THEN NULL ELSE event_ticketing.opening_notified_at END`,
			id, req.Enabled, req.Capacity, req.ClosesAt, req.Waitlist, der, req.OpensAt, req.URL, h.now()); err != nil {
			return err
		}
		promoted, err = h.promote(ctx, tx, id, req.Capacity)
		return err
	})
	if err != nil {
		return campus.ServerError(c, "ticket settings", err)
	}
	h.tellPromoted(ctx, id, promoted)
	return h.send(c, id)
}

func (h *Handler) locked(ctx context.Context, work func(*sql.Tx) error) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// promote gives the free places to the first people of the waiting list. The row of event_ticketing must be locked.
func (h *Handler) promote(ctx context.Context, tx *sql.Tx, event int, capacity *int) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		UPDATE event_tickets SET status = 'valid' WHERE id IN (
			SELECT id FROM event_tickets WHERE id_events = $1 AND status = 'waiting' ORDER BY created_at, id
			LIMIT CASE WHEN $2::int IS NULL THEN NULL
			      ELSE GREATEST(0, $2::int - (SELECT count(*) FROM event_tickets WHERE id_events = $1 AND status = 'valid')) END)
		RETURNING email`, event, capacity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (h *Handler) tellPromoted(ctx context.Context, event int, emails []string) {
	if h.announce == nil || len(emails) == 0 {
		return
	}
	var name string
	if err := h.db.QueryRowContext(ctx, `SELECT name FROM events WHERE id_events = $1`, event).Scan(&name); err != nil {
		return
	}
	// No category: they asked for this place.
	if _, err := h.announce.Announce(ctx, services.Announcement{
		Kind:      "event_ticket",
		DedupeKey: fmt.Sprintf("event_ticket:%d:%d", event, h.now().UnixNano()),
		Audience:  push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceUsers, Emails: emails}},
		Compose: func(_ string, l *i18n.Localizer) (string, string) {
			return name, appI18n.Localize(l, "ticket_notification.promoted", "A place is free: you have a ticket!", nil)
		},
		Navigation: models.EventNavigation(event),
	}); err != nil {
		utils.LogLineKeyValue(utils.LevelError, "Ticket notification", err)
	}
}

// Take gives a ticket, or a place on the waiting list: POST /event/:id/tickets/mine. Asking twice changes nothing.
func (h *Handler) Take(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return campus.Invalid(c, "Invalid event")
	}
	ctx, who := c.UserContext(), campus.Email(c)
	var refusal string
	err := h.locked(ctx, func(tx *sql.Tx) error {
		s, found, err := h.load(ctx, tx, id, " FOR UPDATE")
		if err != nil {
			return err
		}
		if !found || !s.enabled || s.url != "" || !h.open(s) {
			refusal = "closed"
			return nil
		}
		var has bool
		var valid int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM event_tickets WHERE id_events = $1 AND email = $2),
			(SELECT count(*) FROM event_tickets WHERE id_events = $1 AND status = 'valid')`, id, who).Scan(&has, &valid); err != nil || has {
			return err
		}
		status := "valid"
		if s.Capacity != nil && valid >= *s.Capacity {
			if !s.Waitlist {
				refusal = "full"
				return nil
			}
			status = "waiting"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_tickets (id_events, email, status) VALUES ($1, $2, $3)`, id, who, status); err != nil {
			return err
		}
		// Coming with a ticket is being interested: they get the reminder and the photos too.
		_, err = tx.ExecContext(ctx, `INSERT INTO events_attendents (email, id_events) SELECT $1::varchar, $2::int
			WHERE NOT EXISTS (SELECT 1 FROM events_attendents WHERE email = $1 AND id_events = $2)`, who, id)
		return err
	})
	if err != nil {
		return problem(c, "take ticket", err)
	}
	if refusal != "" {
		return campus.Fail(c, fiber.StatusConflict, refusal, "No ticket can be taken for this event")
	}
	return h.send(c, id)
}

// Drop gives the caller's ticket back, unless it was already scanned: DELETE /event/:id/tickets/mine.
func (h *Handler) Drop(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return campus.Invalid(c, "Invalid event")
	}
	ctx := c.UserContext()
	var promoted []string
	err := h.locked(ctx, func(tx *sql.Tx) error {
		s, found, err := h.load(ctx, tx, id, " FOR UPDATE")
		if err != nil || !found {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM event_tickets WHERE id_events = $1 AND email = $2 AND scanned_at IS NULL`, id, campus.Email(c)); err != nil {
			return err
		}
		if s.enabled && h.now().Before(s.end) {
			promoted, err = h.promote(ctx, tx, id, s.Capacity)
		}
		return err
	})
	if err != nil {
		return problem(c, "drop ticket", err)
	}
	h.tellPromoted(ctx, id, promoted)
	return h.send(c, id)
}

// SetScanners chooses who checks tickets at the door besides the organizers: PUT /event/:id/tickets/scanners.
func (h *Handler) SetScanners(c *fiber.Ctx) error {
	id, err := h.manager(c)
	if id == 0 {
		return err
	}
	var req struct {
		People []string `json:"people"`
	}
	if err := c.BodyParser(&req); err != nil || len(req.People) > maxScanners {
		return campus.Invalid(c, "Invalid people")
	}
	for _, p := range req.People {
		if !models.IsPublicID(p) {
			return campus.Invalid(c, "Invalid people")
		}
	}
	ctx := c.UserContext()
	if err := h.locked(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM event_scanners WHERE id_events = $1`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO event_scanners (id_events, email) SELECT $1, email FROM newf WHERE public_id = ANY($2::uuid[])`, id, pq.Array(req.People))
		return err
	}); err != nil {
		return campus.ServerError(c, "scanners", err)
	}
	return h.send(c, id)
}

// People finds somebody to add as a scanner: GET /event/:id/tickets/people?q=.
func (h *Handler) People(c *fiber.Ctx) error {
	if id, err := h.manager(c); id == 0 {
		return err
	}
	people, err := campus.People(c.UserContext(), h.db, c.Query("q"))
	if err != nil {
		return campus.ServerError(c, "people", err)
	}
	return c.JSON(people)
}

type entry struct {
	ID string `json:"id"`
	campus.Person
	Status    string     `json:"status"`
	ScannedAt *time.Time `json:"scanned_at"`
}

// Door returns what a phone needs to check tickets without network: GET /event/:id/tickets/door.
func (h *Handler) Door(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return campus.Invalid(c, "Invalid event")
	}
	ctx := c.UserContext()
	_, scan, err := h.canScan(ctx, campus.Email(c), id)
	if err != nil {
		return problem(c, "rights", err)
	}
	if !scan {
		return campus.Forbidden(c)
	}
	s, found, err := h.load(ctx, h.db, id, "")
	if err != nil {
		return problem(c, "tickets", err)
	}
	if !found {
		return campus.NotFound(c)
	}
	public, err := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
	if err != nil {
		return campus.ServerError(c, "ticket key", err)
	}
	rows, err := h.db.QueryContext(ctx, `SELECT t.id::text, `+campus.PersonColumns+`, t.status, t.scanned_at FROM event_tickets t JOIN newf n ON n.email = t.email
		WHERE t.id_events = $1 ORDER BY n.first_name, n.last_name`, id)
	if err != nil {
		return campus.ServerError(c, "tickets", err)
	}
	defer rows.Close()
	list := []entry{}
	for rows.Next() {
		var e entry
		if err := rows.Scan(append(append([]any{&e.ID}, e.Fields()...), &e.Status, &e.ScannedAt)...); err != nil {
			return campus.ServerError(c, "tickets", err)
		}
		list = append(list, e)
	}
	return c.JSON(fiber.Map{"id": id, "name": s.name, "public_key": base64.StdEncoding.EncodeToString(public), "tickets": list})
}

// Scan lets people in: POST /event/:id/tickets/scan {scans: [{code or ticket, at}]}. Several at once when a phone
// that had no network catches up; `at` is then when the person really came in. The first entry wins.
func (h *Handler) Scan(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return campus.Invalid(c, "Invalid event")
	}
	ctx, who := c.UserContext(), campus.Email(c)
	_, scan, err := h.canScan(ctx, who, id)
	if err != nil {
		return problem(c, "rights", err)
	}
	if !scan {
		return campus.Forbidden(c)
	}
	var req struct {
		Scans []struct {
			Code   string     `json:"code"`
			Ticket string     `json:"ticket"`
			At     *time.Time `json:"at"`
		} `json:"scans"`
	}
	if err := c.BodyParser(&req); err != nil || len(req.Scans) == 0 || len(req.Scans) > maxBatch {
		return campus.Invalid(c, "Invalid scans")
	}
	s, found, err := h.load(ctx, h.db, id, "")
	if err != nil || !found {
		if err == nil {
			err = sql.ErrNoRows
		}
		return problem(c, "tickets", err)
	}
	type result struct {
		Ticket string `json:"ticket"`
		Result string `json:"result"`
		Person *entry `json:"person"`
	}
	results := make([]result, 0, len(req.Scans))
	for _, sc := range req.Scans {
		ticketID := strings.ToLower(sc.Ticket)
		if sc.Code != "" {
			event, signed, ok := Verify(&s.key.PublicKey, sc.Code)
			if !ok || event != id {
				results = append(results, result{Result: "invalid"})
				continue
			}
			ticketID = signed
		}
		if !models.IsPublicID(ticketID) {
			results = append(results, result{Result: "invalid"})
			continue
		}
		at := h.now()
		if sc.At != nil && sc.At.Before(at) && at.Sub(*sc.At) < 48*time.Hour {
			at = *sc.At
		}
		e := entry{ID: ticketID}
		var first bool
		err := h.db.QueryRowContext(ctx, `
			WITH entered AS (
				UPDATE event_tickets SET scanned_at = $3, scanned_by = $4
				WHERE id = $1::uuid AND id_events = $2 AND status = 'valid' AND scanned_at IS NULL RETURNING id, scanned_at)
			SELECT `+campus.PersonColumns+`, t.status, COALESCE((SELECT scanned_at FROM entered), t.scanned_at), EXISTS (SELECT 1 FROM entered)
			FROM event_tickets t JOIN newf n ON n.email = t.email WHERE t.id = $1::uuid AND t.id_events = $2`, ticketID, id, at, who).
			Scan(append(e.Fields(), &e.Status, &e.ScannedAt, &first)...)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// Signed by us, but given back since.
			results = append(results, result{Ticket: ticketID, Result: "cancelled"})
		case err != nil:
			return campus.ServerError(c, "scan", err)
		case first:
			results = append(results, result{Ticket: ticketID, Result: "ok", Person: &e})
		case e.Status == "waiting":
			results = append(results, result{Ticket: ticketID, Result: "waiting", Person: &e})
		default:
			results = append(results, result{Ticket: ticketID, Result: "already", Person: &e})
		}
	}
	return c.JSON(fiber.Map{"results": results})
}

// Undo takes back an entry scanned by mistake: DELETE /event/:id/tickets/scan/:ticket.
func (h *Handler) Undo(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok || !models.IsPublicID(c.Params("ticket")) {
		return campus.Invalid(c, "Invalid ticket")
	}
	_, scan, err := h.canScan(c.UserContext(), campus.Email(c), id)
	if err != nil {
		return problem(c, "rights", err)
	}
	if !scan {
		return campus.Forbidden(c)
	}
	if _, err := h.db.ExecContext(c.UserContext(), `UPDATE event_tickets SET scanned_at = NULL, scanned_by = NULL WHERE id = $1::uuid AND id_events = $2`, c.Params("ticket"), id); err != nil {
		return campus.ServerError(c, "undo", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}
