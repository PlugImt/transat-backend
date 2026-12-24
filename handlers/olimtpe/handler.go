// Package olimtpe serves OL'IMT'PE, the student team against sexual and gender-based violence (VSS): its referents
// and useful contacts, who is on duty at each event, and reports, anonymous or not.
//
// Nothing here is logged with the identity of the caller, see middlewares.IsPrivatePath.
package olimtpe

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"github.com/plugimt/transat-backend/utils"
)

// Announcer sends the alerts; *services.NotificationService in the app.
type Announcer interface {
	Announce(ctx context.Context, a services.Announcement) (push.EnqueueResult, error)
}

type Handler struct {
	db       *sql.DB
	announce Announcer
	now      func() time.Time
}

func NewHandler(db *sql.DB, announcer Announcer) *Handler {
	return &Handler{db: db, announce: announcer, now: time.Now}
}

// Person is a member of the team or somebody on duty. Phone is only what they agreed to show here.
type Person struct {
	PublicID       string `json:"public_id"`
	FirstName      string `json:"first_name"`
	LastName       string `json:"last_name"`
	ProfilePicture string `json:"profile_picture"`
	IsReferent     bool   `json:"is_referent"`
	Duty           string `json:"duty,omitempty"`
	Phone          string `json:"phone,omitempty"`
}

type Contact struct {
	ID       int    `json:"id"`
	Section  string `json:"section"`
	Name     string `json:"name"`
	Details  string `json:"details"`
	Phone    string `json:"phone"`
	Email    string `json:"email"`
	Address  string `json:"address"`
	Position int    `json:"position"`
}

type Shift struct {
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
	People   []Person  `json:"people"`
}

type EventDuty struct {
	ID        int        `json:"id"`
	Name      string     `json:"name"`
	Location  string     `json:"location"`
	StartDate time.Time  `json:"start_date"`
	EndDate   *time.Time `json:"end_date"`
	Shifts    []Shift    `json:"shifts"`
}

// Rights of the caller. CanManage: the team and the contacts, for the respos of the OL'IMT'PE club and the
// administrators only. CanPlan: who is on duty at any event; the organizers of an event also do it for their own.
type Rights struct {
	IsReferent bool `json:"is_referent"`
	CanManage  bool `json:"can_manage"`
	CanPlan    bool `json:"can_plan"`
	// student: a validated account, who may look for people.
	student bool
}

const (
	maxShifts         = 20
	maxPeoplePerShift = 30
	// People are reachable a little before and after their slot, so that a change of shift leaves no gap.
	dutyMargin = 15 * time.Minute
)

var phoneRe = regexp.MustCompile(`^\+?[0-9][0-9 .-]{1,18}$`)

func email(c *fiber.Ctx) string { e, _ := c.Locals("email").(string); return e }

func fail(c *fiber.Ctx, status int, code, message string) error {
	return c.Status(status).JSON(fiber.Map{"error": message, "code": code})
}

// serverError logs the failure without the caller nor the content of the request.
func serverError(c *fiber.Ctx, what string, err error) error {
	utils.LogMessage(utils.LevelError, "OL'IMT'PE: "+what)
	utils.LogLineKeyValue(utils.LevelError, "Error", err)
	return fail(c, fiber.StatusInternalServerError, "server_error", "Something went wrong")
}

func tooLong(s string, max int) bool { return utf8.RuneCountInString(s) > max }

func (h *Handler) rights(ctx context.Context, who string) (Rights, error) {
	var admin, respo, member, referent, student bool
	err := h.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles WHERE nr.email = $1 AND r.name = 'ADMIN'),
		       EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles JOIN clubs c ON r.name = `+campus.RespoRole+`
		               WHERE nr.email = $1 AND regexp_replace(lower(c.name), '[^a-z]', '', 'g') = 'olimtpe'),
		       EXISTS (SELECT 1 FROM olimtpe_team WHERE email = $1),
		       EXISTS (SELECT 1 FROM olimtpe_team WHERE email = $1 AND is_referent),
		       EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles WHERE nr.email = $1 AND r.name = 'NEWF')`, who).
		Scan(&admin, &respo, &member, &referent, &student)
	return Rights{IsReferent: referent, CanManage: admin || respo, CanPlan: admin || respo || member, student: admin || student}, err
}

// CanSearch: anybody may organize an event, hence look for the people on duty there.
func (r Rights) CanSearch() bool { return r.student }

// Require lets in the callers for whom allowed is true.
func (h *Handler) Require(allowed func(Rights) bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		r, err := h.rights(c.UserContext(), email(c))
		if err != nil {
			return serverError(c, "rights", err)
		}
		if !allowed(r) {
			return fail(c, fiber.StatusForbidden, "forbidden", "Only the OL'IMT'PE team can do this")
		}
		return c.Next()
	}
}

// Get returns everything the page shows: GET /olimtpe.
func (h *Handler) Get(c *fiber.Ctx) error {
	ctx := c.UserContext()
	rights, err := h.rights(ctx, email(c))
	if err != nil {
		return serverError(c, "rights", err)
	}
	team, err := h.team(ctx)
	if err != nil {
		return serverError(c, "team", err)
	}
	contacts, err := h.contacts(ctx)
	if err != nil {
		return serverError(c, "contacts", err)
	}
	now := h.now()
	events, err := h.duties(ctx, `
		e.id_events IN (SELECT id_events FROM olimtpe_shifts WHERE ends_at > $1 AND starts_at < $2)`,
		now.Add(-dutyMargin), now.Add(7*24*time.Hour))
	if err != nil {
		return serverError(c, "events", err)
	}
	unread, inbox, err := h.inboxCount(ctx, email(c))
	if err != nil {
		return serverError(c, "inbox", err)
	}
	return c.JSON(fiber.Map{
		"rights": rights, "team": team, "contacts": contacts, "events": events,
		"unread_reports": unread, "has_reports": inbox || rights.IsReferent,
	})
}

func (h *Handler) team(ctx context.Context) ([]Person, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT n.public_id::text, n.first_name, n.last_name, COALESCE(n.profile_picture, ''), t.is_referent, t.duty, t.phone
		FROM olimtpe_team t JOIN newf n ON n.email = t.email
		ORDER BY t.is_referent DESC, t.duty, n.first_name, n.last_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Person{}
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.PublicID, &p.FirstName, &p.LastName, &p.ProfilePicture, &p.IsReferent, &p.Duty, &p.Phone); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (h *Handler) contacts(ctx context.Context) ([]Contact, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT id, section, name, details, phone, email, address, position FROM olimtpe_contacts ORDER BY section, position, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Contact{}
	for rows.Next() {
		var k Contact
		if err := rows.Scan(&k.ID, &k.Section, &k.Name, &k.Details, &k.Phone, &k.Email, &k.Address, &k.Position); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// duties lists events with their slots; where filters the events and only holds constants of this file.
func (h *Handler) duties(ctx context.Context, where string, args ...any) ([]EventDuty, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT e.id_events, e.name, COALESCE(e.location, ''), e.start_date, e.end_date FROM events e
		WHERE `+where+` ORDER BY e.start_date, e.id_events`, args...)
	if err != nil {
		return nil, err
	}
	out := []EventDuty{}
	index := map[int]int{}
	ids := []int64{}
	for rows.Next() {
		var d EventDuty
		if err := rows.Scan(&d.ID, &d.Name, &d.Location, &d.StartDate, &d.EndDate); err != nil {
			rows.Close()
			return nil, err
		}
		d.Shifts = []Shift{}
		index[d.ID] = len(out)
		ids = append(ids, int64(d.ID))
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	rows, err = h.db.QueryContext(ctx, `
		SELECT s.id_events, s.id, s.starts_at, s.ends_at, n.public_id::text, n.first_name, n.last_name,
		       COALESCE(n.profile_picture, ''), COALESCE(t.is_referent, false), COALESCE(t.phone, '')
		FROM olimtpe_shifts s
		JOIN olimtpe_shift_people p ON p.id_shift = s.id
		JOIN newf n ON n.email = p.email
		LEFT JOIN olimtpe_team t ON t.email = p.email
		WHERE s.id_events = ANY($1)
		ORDER BY s.starts_at, s.ends_at, s.id, COALESCE(t.is_referent, false) DESC, n.first_name, n.last_name`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	last := 0
	for rows.Next() {
		var event, shift int
		var s Shift
		var p Person
		if err := rows.Scan(&event, &shift, &s.StartsAt, &s.EndsAt, &p.PublicID, &p.FirstName, &p.LastName, &p.ProfilePicture, &p.IsReferent, &p.Phone); err != nil {
			return nil, err
		}
		d := &out[index[event]]
		if shift != last {
			s.StartsAt, s.EndsAt, s.People = s.StartsAt.UTC(), s.EndsAt.UTC(), []Person{}
			d.Shifts = append(d.Shifts, s)
			last = shift
		}
		current := &d.Shifts[len(d.Shifts)-1]
		current.People = append(current.People, p)
	}
	return out, rows.Err()
}

// GetEvent returns who is on duty at an event: GET /olimtpe/events/:id.
func (h *Handler) GetEvent(c *fiber.Ctx) error {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid event")
	}
	return h.sendEvent(c, id)
}

func (h *Handler) sendEvent(c *fiber.Ctx, id int) error {
	found, err := h.duties(c.UserContext(), `e.id_events = $1`, id)
	if err != nil {
		return serverError(c, "event", err)
	}
	if len(found) == 0 {
		return fail(c, fiber.StatusNotFound, "not_found", "Event not found")
	}
	return c.JSON(found[0])
}

type shiftInput struct {
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
	// Who is a referent is a matter of the team, for the year: not of an evening.
	People []struct {
		PublicID string `json:"public_id"`
	} `json:"people"`
}

// SetEvent replaces the slots of an event: PUT /olimtpe/events/:id {"shifts": [...]}.
func (h *Handler) SetEvent(c *fiber.Ctx) error {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid event")
	}
	if rights, err := h.rights(c.UserContext(), email(c)); err != nil {
		return serverError(c, "rights", err)
	} else if !rights.CanPlan {
		organizer, err := campus.ManagesEvent(c.UserContext(), h.db, email(c), id)
		if errors.Is(err, sql.ErrNoRows) {
			return fail(c, fiber.StatusNotFound, "not_found", "Event not found")
		}
		if err != nil {
			return serverError(c, "rights", err)
		}
		if !organizer {
			return fail(c, fiber.StatusForbidden, "forbidden", "Only the organizers and the OL'IMT'PE team can do this")
		}
	}
	var req struct {
		Shifts []shiftInput `json:"shifts"`
	}
	if err := c.BodyParser(&req); err != nil || len(req.Shifts) > maxShifts {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid slots")
	}
	for _, s := range req.Shifts {
		if !s.EndsAt.After(s.StartsAt) || s.EndsAt.Sub(s.StartsAt) > 24*time.Hour || len(s.People) == 0 || len(s.People) > maxPeoplePerShift {
			return fail(c, fiber.StatusBadRequest, "invalid", "Every slot needs an end after its start and somebody on duty")
		}
		for _, p := range s.People {
			if !models.IsPublicID(p.PublicID) {
				return fail(c, fiber.StatusBadRequest, "invalid", "Unknown person")
			}
		}
	}
	ctx := c.UserContext()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return serverError(c, "slots", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Locks the event so that two people saving at once do not mix their slots.
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM events WHERE id_events = $1 FOR UPDATE`, id).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fail(c, fiber.StatusNotFound, "not_found", "Event not found")
		}
		return serverError(c, "slots", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM olimtpe_shifts WHERE id_events = $1`, id); err != nil {
		return serverError(c, "slots", err)
	}
	for _, s := range req.Shifts {
		var shift int
		if err := tx.QueryRowContext(ctx, `INSERT INTO olimtpe_shifts (id_events, starts_at, ends_at) VALUES ($1, $2, $3) RETURNING id`,
			id, s.StartsAt, s.EndsAt).Scan(&shift); err != nil {
			return serverError(c, "slots", err)
		}
		for _, p := range s.People {
			res, err := tx.ExecContext(ctx, `
				INSERT INTO olimtpe_shift_people (id_shift, email) SELECT $1, email FROM newf WHERE public_id = $2::uuid
				ON CONFLICT (id_shift, email) DO UPDATE SET email = EXCLUDED.email`, shift, p.PublicID)
			if err != nil {
				return serverError(c, "slots", err)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fail(c, fiber.StatusBadRequest, "unknown_person", "Unknown person")
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return serverError(c, "slots", err)
	}
	return h.sendEvent(c, id)
}

// SetMember adds somebody to the team or changes their place in it: PUT /olimtpe/team/:public_id.
func (h *Handler) SetMember(c *fiber.Ctx) error {
	id := c.Params("public_id")
	var req struct {
		IsReferent bool   `json:"is_referent"`
		Duty       string `json:"duty"`
		Phone      string `json:"phone"`
	}
	if err := c.BodyParser(&req); err != nil || !models.IsPublicID(id) {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid request")
	}
	req.Duty, req.Phone = strings.TrimSpace(req.Duty), strings.TrimSpace(req.Phone)
	if tooLong(req.Duty, 60) || (req.Phone != "" && !phoneRe.MatchString(req.Phone)) {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid duty or phone number")
	}
	if req.IsReferent && req.Phone == "" {
		return fail(c, fiber.StatusBadRequest, "phone_required", "A referent needs a phone number")
	}
	res, err := h.db.ExecContext(c.UserContext(), `
		INSERT INTO olimtpe_team (email, is_referent, duty, phone) SELECT email, $2, $3, $4 FROM newf WHERE public_id = $1::uuid
		ON CONFLICT (email) DO UPDATE SET is_referent = EXCLUDED.is_referent, duty = EXCLUDED.duty, phone = EXCLUDED.phone`,
		id, req.IsReferent, req.Duty, req.Phone)
	if err != nil {
		return serverError(c, "team", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fail(c, fiber.StatusNotFound, "not_found", "Person not found")
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// RemoveMember takes somebody out of the team: DELETE /olimtpe/team/:public_id. They lose access to every report.
func (h *Handler) RemoveMember(c *fiber.Ctx) error {
	id := c.Params("public_id")
	if !models.IsPublicID(id) {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid request")
	}
	if _, err := h.db.ExecContext(c.UserContext(), `
		WITH gone AS (DELETE FROM olimtpe_team t USING newf n WHERE n.email = t.email AND n.public_id = $1::uuid RETURNING t.email)
		DELETE FROM olimtpe_report_recipients a USING gone WHERE a.email = gone.email AND NOT a.excluded`, id); err != nil {
		return serverError(c, "team", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// SaveContact creates (POST /olimtpe/contacts) or replaces (PUT /olimtpe/contacts/:id) a useful contact.
func (h *Handler) SaveContact(c *fiber.Ctx) error {
	var k Contact
	if err := c.BodyParser(&k); err != nil {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid request")
	}
	for _, f := range []*string{&k.Name, &k.Details, &k.Phone, &k.Email, &k.Address} {
		*f = strings.TrimSpace(*f)
	}
	if k.Name == "" || (k.Section != "school" && k.Section != "external" && k.Section != "emergency") ||
		tooLong(k.Name, 120) || tooLong(k.Details, 200) || tooLong(k.Address, 200) || tooLong(k.Email, 100) ||
		(k.Phone != "" && !phoneRe.MatchString(k.Phone)) || (k.Phone == "" && k.Email == "" && k.Address == "") {
		return fail(c, fiber.StatusBadRequest, "invalid", "A contact needs a name and a phone number, an email or an address")
	}
	args := []any{k.Section, k.Name, k.Details, k.Phone, k.Email, k.Address, k.Position}
	query := `INSERT INTO olimtpe_contacts (section, name, details, phone, email, address, position) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`
	if raw := c.Params("id"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil {
			return fail(c, fiber.StatusBadRequest, "invalid", "Invalid contact")
		}
		args = append(args, id)
		query = `UPDATE olimtpe_contacts SET section = $1, name = $2, details = $3, phone = $4, email = $5, address = $6, position = $7 WHERE id = $8 RETURNING id`
	}
	err := h.db.QueryRowContext(c.UserContext(), query, args...).Scan(&k.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(c, fiber.StatusNotFound, "not_found", "Contact not found")
	}
	if err != nil {
		return serverError(c, "contact", err)
	}
	return c.JSON(k)
}

func (h *Handler) DeleteContact(c *fiber.Ctx) error {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return fail(c, fiber.StatusBadRequest, "invalid", "Invalid contact")
	}
	if _, err := h.db.ExecContext(c.UserContext(), `DELETE FROM olimtpe_contacts WHERE id = $1`, id); err != nil {
		return serverError(c, "contact", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// plain compares names without case nor accents.
func plain(column string) string {
	return fmt.Sprintf(`translate(lower(%s), 'àâäáãéèêëîïíôöóõùûüúçñ-', 'aaaaaeeeeiiioooouuuucn ')`, column)
}

// SearchPeople finds students to put in the team or on duty: GET /olimtpe/people?q=. Names only.
func (h *Handler) SearchPeople(c *fiber.Ctx) error {
	q := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(q) < 2 || tooLong(q, 60) {
		return c.JSON([]Person{})
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	rows, err := h.db.QueryContext(c.UserContext(), `
		SELECT n.public_id::text, n.first_name, n.last_name, COALESCE(n.profile_picture, ''), COALESCE(t.is_referent, false)
		FROM newf n LEFT JOIN olimtpe_team t ON t.email = n.email
		WHERE (`+plain(`n.first_name || ' ' || n.last_name`)+` LIKE `+plain(`$1`)+` OR `+plain(`n.last_name || ' ' || n.first_name`)+` LIKE `+plain(`$1`)+`)
		  AND EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles WHERE nr.email = n.email AND r.name IN ('NEWF', 'ADMIN'))
		ORDER BY n.first_name, n.last_name LIMIT 20`, pattern)
	if err != nil {
		return serverError(c, "people", err)
	}
	defer rows.Close()
	out := []Person{}
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.PublicID, &p.FirstName, &p.LastName, &p.ProfilePicture, &p.IsReferent); err != nil {
			return serverError(c, "people", err)
		}
		out = append(out, p)
	}
	return c.JSON(out)
}
