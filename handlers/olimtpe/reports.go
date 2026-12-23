package olimtpe

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"github.com/plugimt/transat-backend/utils"
)

const (
	// KeyHeader carries the key of a report: the only thing that ties a phone to it. In a header, not in the
	// address, so that it never ends up in a log.
	KeyHeader = "X-Report-Key"

	maxPlace    = 200
	maxReport   = 4000
	maxMessage  = 2000
	maxMessages = 200
	maxExcluded = 50

	// People on duty read the reports of their event for this long; referents until the report is deleted.
	dutyAccess = 24 * time.Hour

	keepClosed = 90 * 24 * time.Hour
	keepAll    = 365 * 24 * time.Hour
)

// A report nobody has opened is announced again after these delays.
var urgentReminders = []time.Duration{3 * time.Minute, 8 * time.Minute, 15 * time.Minute}

// Random, made by the phone: at least 256 bits, base64url or hexadecimal.
var keyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43,64}$`)

type Message struct {
	ID        int64     `json:"id"`
	FromTeam  bool      `json:"from_team"`
	Author    string    `json:"author,omitempty"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// Conversation is a report as its author sees it.
type Conversation struct {
	Anonymous bool      `json:"anonymous"`
	Urgent    bool      `json:"urgent"`
	Kind      string    `json:"kind"`
	Place     string    `json:"place"`
	Message   string    `json:"message"`
	Status    string    `json:"status"`
	Seen      bool      `json:"seen"`
	CreatedAt time.Time `json:"created_at"`
	Messages  []Message `json:"messages"`
}

// Report is a report as the team sees it.
type Report struct {
	ID          string    `json:"id"`
	Anonymous   bool      `json:"anonymous"`
	Reporter    *Person   `json:"reporter"`
	Urgent      bool      `json:"urgent"`
	Kind        string    `json:"kind"`
	Place       string    `json:"place"`
	Message     string    `json:"message"`
	Phone       string    `json:"phone"`
	EventName   string    `json:"event_name"`
	Status      string    `json:"status"`
	NeedsAnswer bool      `json:"needs_answer"`
	CreatedAt   time.Time `json:"created_at"`
	// Who else can read it, and who must not hear about it.
	SharedWith    []string  `json:"shared_with"`
	NotSharedWith []string  `json:"not_shared_with"`
	Messages      []Message `json:"messages"`
}

type reportRequest struct {
	Key     string `json:"key"`
	Urgent  bool   `json:"urgent"`
	Kind    string `json:"kind"`
	Place   string `json:"place"`
	Message string `json:"message"`
	Phone   string `json:"phone"`
	EventID int    `json:"event_id"`
	// Public ids of the people the reporter does not want to read this.
	Excluded []string `json:"excluded"`
}

func hashKey(key string) []byte { h := sha256.Sum256([]byte(key)); return h[:] }

// window is an in-memory counter for the whole server: telling callers apart would mean keeping their address.
type window struct {
	mu    sync.Mutex
	times []time.Time
}

func (w *window) allow(now time.Time, max int, per time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	kept := w.times[:0]
	for _, t := range w.times {
		if now.Sub(t) < per {
			kept = append(kept, t)
		}
	}
	w.times = kept
	if len(w.times) >= max {
		return false
	}
	w.times = append(w.times, now)
	return true
}

var anonymousReports, anonymousMessages window

// CreateAnonymous files a report without knowing whose it is: POST /olimtpe/anonymous/reports. The route has no
// session check, and a token sent by mistake is not read.
func (h *Handler) CreateAnonymous(c *fiber.Ctx) error {
	if !anonymousReports.allow(h.now(), 40, 10*time.Minute) {
		return fail(c, fiber.StatusTooManyRequests, "rate_limited", "Too many reports right now, call a referent")
	}
	return h.create(c, "")
}

// Create files a report signed by the caller: POST /olimtpe/reports.
func (h *Handler) Create(c *fiber.Ctx) error { return h.create(c, email(c)) }

func (h *Handler) create(c *fiber.Ctx, author string) error {
	var req reportRequest
	if err := c.BodyParser(&req); err != nil {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid request")
	}
	req.Place, req.Message, req.Phone = strings.TrimSpace(req.Place), strings.TrimSpace(req.Message), strings.TrimSpace(req.Phone)
	if req.Kind == "" {
		req.Kind = "other"
	}
	switch {
	case !keyRe.MatchString(req.Key), req.Kind != "victim" && req.Kind != "witness" && req.Kind != "other", len(req.Excluded) > maxExcluded:
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid request")
	case req.Place == "" && req.Message == "":
		return fail(c, fiber.StatusBadRequest, "empty", "Say where you are or what happened")
	case tooLong(req.Place, maxPlace), tooLong(req.Message, maxReport):
		return fail(c, fiber.StatusBadRequest, "too_long", "This text is too long")
	case req.Phone != "" && !phoneRe.MatchString(req.Phone):
		return fail(c, fiber.StatusBadRequest, "phone", "Invalid phone number")
	}
	for _, id := range req.Excluded {
		if !models.IsPublicID(id) {
			return fail(c, fiber.StatusBadRequest, "invalid", "Invalid request")
		}
	}

	ctx := c.UserContext()
	now := h.now()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return serverError(c, "report", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The key makes sending again harmless: a phone that lost the answer gets the same report back.
	var id string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO olimtpe_reports (key_hash, anonymous, email, urgent, kind, place, message, phone, id_events, created_at)
		VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6, $7, $8, (SELECT id_events FROM events WHERE id_events = $9), $10)
		ON CONFLICT (key_hash) DO NOTHING RETURNING id::text`,
		hashKey(req.Key), author == "", author, req.Urgent, req.Kind, req.Place, req.Message, req.Phone, req.EventID, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return h.sendConversation(c, req.Key)
	}
	if err != nil {
		return serverError(c, "report", err)
	}
	// Every referent, and the people on duty at the event right now.
	_, err = tx.ExecContext(ctx, `
		INSERT INTO olimtpe_report_recipients (id_report, email, excluded)
		SELECT $1::uuid, n.email, n.public_id::text = ANY($2) FROM newf n
		WHERE n.email IN (SELECT email FROM olimtpe_team WHERE is_referent)
		   OR n.email IN (SELECT p.email FROM olimtpe_shift_people p JOIN olimtpe_shifts s ON s.id = p.id_shift
		                  WHERE s.id_events = $3 AND s.starts_at <= $4 AND s.ends_at >= $5)`,
		id, pq.Array(lower(req.Excluded)), req.EventID, now.Add(dutyMargin), now.Add(-dutyMargin))
	if err != nil {
		return serverError(c, "report", err)
	}
	var recipients int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM olimtpe_report_recipients WHERE id_report = $1::uuid AND NOT excluded`, id).Scan(&recipients); err != nil {
		return serverError(c, "report", err)
	}
	if recipients == 0 {
		// Never pretend that somebody will read it.
		return fail(c, fiber.StatusConflict, "no_recipient", "Nobody in the team can receive this report, use a phone number")
	}
	if err := tx.Commit(); err != nil {
		return serverError(c, "report", err)
	}
	h.alert(ctx, id, "report", "report:"+id, req.Urgent)
	c.Status(fiber.StatusCreated)
	return h.sendConversation(c, req.Key)
}

func lower(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}

// alert notifies the people who may read a report. The text says nothing about it: it shows on lock screens.
func (h *Handler) alert(ctx context.Context, id, what, dedupe string, urgent bool) {
	if h.announce == nil {
		return
	}
	emails, err := h.readers(ctx, id)
	if err != nil || len(emails) == 0 {
		if err != nil {
			utils.LogLineKeyValue(utils.LevelError, "OL'IMT'PE alert", err)
		}
		return
	}
	key := what
	if urgent && what == "report" {
		key = "urgent"
	}
	fallback := map[string][2]string{
		"urgent":  {"OL'IMT'PE: urgent", "Somebody needs help now. Open Transat."},
		"report":  {"OL'IMT'PE", "New report to read"},
		"message": {"OL'IMT'PE", "New message in a report"},
	}[key]
	navigation := models.ServiceNavigation("olimtpe")
	navigation.Params = map[string]string{"report": id}
	_, err = h.announce.Announce(ctx, services.Announcement{
		// No category: these alerts are a duty, they do not follow the event preferences.
		Kind:      "olimtpe_" + what,
		DedupeKey: "olimtpe:" + dedupe,
		Audience:  push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceUsers, Emails: emails}},
		Compose: func(_ string, l *i18n.Localizer) (string, string) {
			return appI18n.Localize(l, "olimtpe_notification."+key+"_title", fallback[0], nil),
				appI18n.Localize(l, "olimtpe_notification."+key+"_message", fallback[1], nil)
		},
		Navigation: navigation,
		ExpiresAt:  h.now().Add(12 * time.Hour),
	})
	if err != nil {
		utils.LogLineKeyValue(utils.LevelError, "OL'IMT'PE alert", err)
	}
}

// access is the rule for reading a report: chosen when it was sent, not excluded, and still a referent, or on
// duty less than a day ago. $1 is the reader's email and $2 the oldest report people on duty still see.
const access = `EXISTS (SELECT 1 FROM olimtpe_report_recipients a WHERE a.id_report = r.id AND a.email = $1 AND NOT a.excluded
	AND (r.created_at > $2 OR EXISTS (SELECT 1 FROM olimtpe_team t WHERE t.email = $1 AND t.is_referent)))`

const needsAnswer = `(r.status <> 'closed' AND (r.seen_at IS NULL OR COALESCE((
	SELECT NOT m.from_team FROM olimtpe_report_messages m WHERE m.id_report = r.id ORDER BY m.id DESC LIMIT 1), false)))`

func (h *Handler) readers(ctx context.Context, id string) ([]string, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT a.email FROM olimtpe_report_recipients a JOIN olimtpe_reports r ON r.id = a.id_report
		WHERE a.id_report = $1::uuid AND NOT a.excluded
		  AND (r.created_at > $2 OR EXISTS (SELECT 1 FROM olimtpe_team t WHERE t.email = a.email AND t.is_referent))`, id, h.now().Add(-dutyAccess))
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

func (h *Handler) inboxCount(ctx context.Context, who string) (unread int, any bool, err error) {
	err = h.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE `+needsAnswer+`), count(*) > 0 FROM olimtpe_reports r WHERE `+access,
		who, h.now().Add(-dutyAccess)).Scan(&unread, &any)
	return
}

func (h *Handler) messages(ctx context.Context, id string) ([]Message, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT m.id, m.from_team, COALESCE(n.first_name, ''), m.body, m.created_at
		FROM olimtpe_report_messages m LEFT JOIN newf n ON n.email = m.author WHERE m.id_report = $1::uuid ORDER BY m.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.FromTeam, &m.Author, &m.Body, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.CreatedAt = m.CreatedAt.UTC()
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- The reporter's side, with nothing but the key of the report ----

// GetMine returns the caller's report: GET /olimtpe/anonymous/report with the X-Report-Key header.
func (h *Handler) GetMine(c *fiber.Ctx) error { return h.sendConversation(c, c.Get(KeyHeader)) }

func (h *Handler) sendConversation(c *fiber.Ctx, key string) error {
	if !keyRe.MatchString(key) {
		return fail(c, fiber.StatusNotFound, "not_found", "Report not found")
	}
	ctx := c.UserContext()
	var id string
	var v Conversation
	err := h.db.QueryRowContext(ctx, `
		SELECT id::text, anonymous, urgent, kind, place, message, status, seen_at IS NOT NULL, created_at
		FROM olimtpe_reports WHERE key_hash = $1`, hashKey(key)).
		Scan(&id, &v.Anonymous, &v.Urgent, &v.Kind, &v.Place, &v.Message, &v.Status, &v.Seen, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(c, fiber.StatusNotFound, "not_found", "Report not found")
	}
	if err != nil {
		return serverError(c, "conversation", err)
	}
	v.CreatedAt = v.CreatedAt.UTC()
	if v.Messages, err = h.messages(ctx, id); err != nil {
		return serverError(c, "conversation", err)
	}
	return c.JSON(v)
}

func parseMessage(c *fiber.Ctx) (string, bool) {
	var req struct {
		Body string `json:"body"`
	}
	if err := c.BodyParser(&req); err != nil {
		return "", false
	}
	body := strings.TrimSpace(req.Body)
	return body, body != "" && !tooLong(body, maxMessage)
}

// WriteMine adds a message to the caller's report: POST /olimtpe/anonymous/report/messages.
func (h *Handler) WriteMine(c *fiber.Ctx) error {
	key := c.Get(KeyHeader)
	if !keyRe.MatchString(key) {
		return fail(c, fiber.StatusNotFound, "not_found", "Report not found")
	}
	body, ok := parseMessage(c)
	if !ok {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid message")
	}
	if !anonymousMessages.allow(h.now(), 300, 10*time.Minute) {
		return fail(c, fiber.StatusTooManyRequests, "rate_limited", "Too many messages right now")
	}
	ctx := c.UserContext()
	var id string
	var messageID int64
	// A message reopens a closed report.
	err := h.db.QueryRowContext(ctx, `
		WITH r AS (UPDATE olimtpe_reports SET status = CASE WHEN status = 'closed' THEN 'in_progress' ELSE status END, closed_at = NULL
		           WHERE key_hash = $1 AND (SELECT count(*) FROM olimtpe_report_messages m WHERE m.id_report = olimtpe_reports.id) < $3
		           RETURNING id)
		INSERT INTO olimtpe_report_messages (id_report, from_team, body, created_at) SELECT id, false, $2, $4 FROM r
		RETURNING id_report::text, id`, hashKey(key), body, maxMessages, h.now()).Scan(&id, &messageID)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(c, fiber.StatusNotFound, "not_found", "Report not found")
	}
	if err != nil {
		return serverError(c, "message", err)
	}
	h.alert(ctx, id, "message", fmt.Sprintf("message:%d", messageID), false)
	return h.sendConversation(c, key)
}

// DeleteMine erases the caller's report for everyone: DELETE /olimtpe/anonymous/report.
func (h *Handler) DeleteMine(c *fiber.Ctx) error {
	key := c.Get(KeyHeader)
	if !keyRe.MatchString(key) {
		return fail(c, fiber.StatusNotFound, "not_found", "Report not found")
	}
	if _, err := h.db.ExecContext(c.UserContext(), `DELETE FROM olimtpe_reports WHERE key_hash = $1`, hashKey(key)); err != nil {
		return serverError(c, "report", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// ---- The team's side ----

func (h *Handler) load(ctx context.Context, who, id string) ([]Report, error) {
	args := []any{who, h.now().Add(-dutyAccess)}
	one := ""
	if id != "" {
		args = append(args, id)
		one = ` AND r.id = $3::uuid`
	}
	rows, err := h.db.QueryContext(ctx, `
		SELECT r.id::text, r.anonymous, r.urgent, r.kind, r.place, r.message, r.phone, COALESCE(e.name, ''), r.status, `+needsAnswer+`, r.created_at,
		       COALESCE(n.public_id::text, ''), COALESCE(n.first_name, ''), COALESCE(n.last_name, ''), COALESCE(n.profile_picture, ''),
		       ARRAY(SELECT o.first_name || ' ' || o.last_name FROM olimtpe_report_recipients a JOIN newf o ON o.email = a.email WHERE a.id_report = r.id AND NOT a.excluded ORDER BY 1),
		       ARRAY(SELECT o.first_name || ' ' || o.last_name FROM olimtpe_report_recipients a JOIN newf o ON o.email = a.email WHERE a.id_report = r.id AND a.excluded ORDER BY 1)
		FROM olimtpe_reports r
		LEFT JOIN events e ON e.id_events = r.id_events
		LEFT JOIN newf n ON n.email = r.email
		WHERE `+access+one+`
		ORDER BY (r.status = 'closed'), r.created_at DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		r := Report{Messages: []Message{}}
		var p Person
		if err := rows.Scan(&r.ID, &r.Anonymous, &r.Urgent, &r.Kind, &r.Place, &r.Message, &r.Phone, &r.EventName, &r.Status, &r.NeedsAnswer, &r.CreatedAt,
			&p.PublicID, &p.FirstName, &p.LastName, &p.ProfilePicture, pq.Array(&r.SharedWith), pq.Array(&r.NotSharedWith)); err != nil {
			return nil, err
		}
		if p.PublicID != "" && !r.Anonymous {
			r.Reporter = &p
		}
		r.CreatedAt = r.CreatedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// List returns the reports the caller may read: GET /olimtpe/reports.
func (h *Handler) List(c *fiber.Ctx) error {
	out, err := h.load(c.UserContext(), email(c), "")
	if err != nil {
		return serverError(c, "reports", err)
	}
	return c.JSON(out)
}

// one loads a report the caller may read, or answers 404: whether it exists is not said.
func (h *Handler) one(c *fiber.Ctx) (*Report, error) {
	id := c.Params("id")
	if !models.IsPublicID(id) {
		return nil, fail(c, fiber.StatusNotFound, "not_found", "Report not found")
	}
	found, err := h.load(c.UserContext(), email(c), id)
	if err != nil {
		return nil, serverError(c, "report", err)
	}
	if len(found) == 0 {
		return nil, fail(c, fiber.StatusNotFound, "not_found", "Report not found")
	}
	return &found[0], nil
}

func (h *Handler) send(c *fiber.Ctx) error {
	r, err := h.one(c)
	if r == nil {
		return err
	}
	if r.Messages, err = h.messages(c.UserContext(), r.ID); err != nil {
		return serverError(c, "report", err)
	}
	return c.JSON(r)
}

// GetReport opens a report, which tells its author that it was seen: GET /olimtpe/reports/:id.
func (h *Handler) GetReport(c *fiber.Ctx) error {
	r, err := h.one(c)
	if r == nil {
		return err
	}
	if _, err := h.db.ExecContext(c.UserContext(), `UPDATE olimtpe_reports SET seen_at = $2 WHERE id = $1::uuid AND seen_at IS NULL`, r.ID, h.now()); err != nil {
		return serverError(c, "report", err)
	}
	return h.send(c)
}

// Reply answers the reporter, who reads it with their key: POST /olimtpe/reports/:id/messages.
func (h *Handler) Reply(c *fiber.Ctx) error {
	r, err := h.one(c)
	if r == nil {
		return err
	}
	body, ok := parseMessage(c)
	if !ok {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid message")
	}
	if _, err := h.db.ExecContext(c.UserContext(), `
		WITH s AS (UPDATE olimtpe_reports SET seen_at = COALESCE(seen_at, $4), status = CASE WHEN status = 'new' THEN 'in_progress' ELSE status END WHERE id = $1::uuid)
		INSERT INTO olimtpe_report_messages (id_report, from_team, author, body, created_at) VALUES ($1::uuid, true, $2, $3, $4)`,
		r.ID, email(c), body, h.now()); err != nil {
		return serverError(c, "message", err)
	}
	return h.send(c)
}

// SetStatus follows a report up: PATCH /olimtpe/reports/:id {"status": "in_progress" | "closed"}.
func (h *Handler) SetStatus(c *fiber.Ctx) error {
	var req struct {
		Status string `json:"status"`
	}
	if err := c.BodyParser(&req); err != nil || (req.Status != "in_progress" && req.Status != "closed") {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid status")
	}
	r, err := h.one(c)
	if r == nil {
		return err
	}
	if _, err := h.db.ExecContext(c.UserContext(), `
		UPDATE olimtpe_reports SET status = $2::text, seen_at = COALESCE(seen_at, $3), closed_at = CASE WHEN $2::text = 'closed' THEN $3::timestamptz END WHERE id = $1::uuid`,
		r.ID, req.Status, h.now()); err != nil {
		return serverError(c, "report", err)
	}
	return h.send(c)
}

// Share lets another current referent read a report, for a handover: POST /olimtpe/reports/:id/share {"public_id"}.
// Somebody the reporter excluded can never be added.
func (h *Handler) Share(c *fiber.Ctx) error {
	var req struct {
		PublicID string `json:"public_id"`
	}
	if err := c.BodyParser(&req); err != nil || !models.IsPublicID(req.PublicID) {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid request")
	}
	r, err := h.one(c)
	if r == nil {
		return err
	}
	ctx := c.UserContext()
	if _, err := h.db.ExecContext(ctx, `
		INSERT INTO olimtpe_report_recipients (id_report, email)
		SELECT $1::uuid, t.email FROM olimtpe_team t JOIN newf n ON n.email = t.email WHERE n.public_id = $2::uuid AND t.is_referent
		ON CONFLICT DO NOTHING`, r.ID, req.PublicID); err != nil {
		return serverError(c, "share", err)
	}
	var shared bool
	if err := h.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM olimtpe_report_recipients a JOIN newf n ON n.email = a.email
		               WHERE a.id_report = $1::uuid AND n.public_id = $2::uuid AND NOT a.excluded)`, r.ID, req.PublicID).Scan(&shared); err != nil {
		return serverError(c, "share", err)
	}
	if !shared {
		return fail(c, fiber.StatusConflict, "cannot_share", "This report cannot be shared with this person")
	}
	return h.send(c)
}

// ---- Background work ----

// Remind announces again the urgent reports nobody opened. Called every minute.
func (h *Handler) Remind(ctx context.Context) error {
	for n, delay := range urgentReminders {
		rows, err := h.db.QueryContext(ctx, `
			UPDATE olimtpe_reports SET reminders = $1 + 1
			WHERE urgent AND seen_at IS NULL AND status = 'new' AND reminders = $1 AND created_at <= $2 RETURNING id::text`, n, h.now().Add(-delay))
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			h.alert(ctx, id, "report", fmt.Sprintf("report:%s:%d", id, n+1), true)
		}
		if len(ids) > 0 {
			// One step at a time, even when the job was late.
			return nil
		}
	}
	return nil
}

// Purge deletes reports three months after they were closed, and a year after they were sent in any case.
func (h *Handler) Purge(ctx context.Context) (int64, error) {
	res, err := h.db.ExecContext(ctx, `DELETE FROM olimtpe_reports WHERE closed_at < $1 OR created_at < $2`, h.now().Add(-keepClosed), h.now().Add(-keepAll))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
