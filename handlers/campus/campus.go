// Package campus holds what the handlers of the campus features (tickets, polls, predictions, carpooling...) share:
// error answers, rights over clubs and events, people search.
package campus

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"github.com/plugimt/transat-backend/utils"
)

// Announcer queues notifications; *services.NotificationService in the app.
type Announcer interface {
	Announce(ctx context.Context, a services.Announcement) (push.EnqueueResult, error)
}

// Person is what everybody may see of somebody.
type Person struct {
	PublicID       string `json:"public_id"`
	FirstName      string `json:"first_name"`
	LastName       string `json:"last_name"`
	ProfilePicture string `json:"profile_picture"`
}

// PersonColumns selects a Person from newf n.
const PersonColumns = `n.public_id::text, n.first_name, n.last_name, COALESCE(n.profile_picture, '')`

func (p *Person) Fields() []any {
	return []any{&p.PublicID, &p.FirstName, &p.LastName, &p.ProfilePicture}
}

func Email(c *fiber.Ctx) string { e, _ := c.Locals("email").(string); return e }

// Fail answers an error the app can recognize by its code.
func Fail(c *fiber.Ctx, status int, code, message string) error {
	return c.Status(status).JSON(fiber.Map{"error": message, "code": code})
}

func Invalid(c *fiber.Ctx, message string) error {
	return Fail(c, fiber.StatusBadRequest, "invalid", message)
}

func NotFound(c *fiber.Ctx) error {
	return Fail(c, fiber.StatusNotFound, "not_found", "Not found")
}

func Forbidden(c *fiber.Ctx) error {
	return Fail(c, fiber.StatusForbidden, "forbidden", "You are not allowed to do this")
}

func ServerError(c *fiber.Ctx, what string, err error) error {
	utils.LogMessage(utils.LevelError, what)
	utils.LogLineKeyValue(utils.LevelError, "Error", err)
	return Fail(c, fiber.StatusInternalServerError, "server_error", "Something went wrong")
}

func TooLong(s string, max int) bool { return utf8.RuneCountInString(s) > max }

type Queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// RespoRole is the SQL of the role held by the respos of club c, as the club handlers name it.
const RespoRole = `lower(replace(c.name, ' ', '')) || '_respo'`

func IsAdmin(ctx context.Context, db Queryer, email string) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles
		WHERE nr.email = $1 AND r.name = 'ADMIN')`, email).Scan(&ok)
	return ok, err
}

// ManagesClub: the club's respos and the administrators.
func ManagesClub(ctx context.Context, db Queryer, email string, club int) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles
		LEFT JOIN clubs c ON c.id_clubs = $2
		WHERE nr.email = $1 AND (r.name = 'ADMIN' OR r.name = `+RespoRole+`))`, email, club).Scan(&ok)
	return ok, err
}

// ManagesEvent: its creator, the respos of its club and the administrators. sql.ErrNoRows when it does not exist.
func ManagesEvent(ctx context.Context, db Queryer, email string, event int) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx, `
		SELECT e.creator = $1 OR EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles
			WHERE nr.email = $1 AND (r.name = 'ADMIN' OR r.name = `+RespoRole+`))
		FROM events e LEFT JOIN clubs c ON c.id_clubs = e.id_club WHERE e.id_events = $2`, email, event).Scan(&ok)
	return ok, err
}

// Plain compares names without case nor accents.
func Plain(column string) string {
	return fmt.Sprintf(`translate(lower(%s), 'àâäáãéèêëîïíôöóõùûüúçñ-', 'aaaaaeeeeiiioooouuuucn ')`, column)
}

// Pattern finds a text anywhere with LIKE.
func Pattern(search string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
}

// People finds students by name.
func People(ctx context.Context, db *sql.DB, search string) ([]Person, error) {
	out := []Person{}
	search = strings.TrimSpace(search)
	if utf8.RuneCountInString(search) < 2 || TooLong(search, 60) {
		return out, nil
	}
	pattern := Pattern(search)
	rows, err := db.QueryContext(ctx, `
		SELECT `+PersonColumns+` FROM newf n
		WHERE (`+Plain(`n.first_name || ' ' || n.last_name`)+` LIKE `+Plain(`$1`)+` OR `+Plain(`n.last_name || ' ' || n.first_name`)+` LIKE `+Plain(`$1`)+`)
		  AND EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles WHERE nr.email = n.email AND r.name IN ('NEWF', 'ADMIN'))
		ORDER BY n.first_name, n.last_name LIMIT 20`, pattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Person
		if err := rows.Scan(p.Fields()...); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Club is a club as a label.
type Club struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Picture string `json:"picture"`
}

// ManagedClubs are the clubs somebody is respo of; all of them for an administrator.
func ManagedClubs(ctx context.Context, db *sql.DB, email string) ([]Club, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT c.id_clubs, c.name, c.picture FROM clubs c
		WHERE EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles
			WHERE nr.email = $1 AND (r.name = 'ADMIN' OR r.name = `+RespoRole+`)) ORDER BY c.name`, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Club{}
	for rows.Next() {
		var c Club
		if err := rows.Scan(&c.ID, &c.Name, &c.Picture); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Tx runs work in a transaction.
func Tx(ctx context.Context, db *sql.DB, work func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Labels cleans the answers of a poll or a prediction: 2 to max of them, all different.
func Labels(in []string, max int) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	for _, l := range in {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if TooLong(l, 100) || seen[strings.ToLower(l)] {
			return nil, false
		}
		seen[strings.ToLower(l)] = true
		out = append(out, l)
	}
	return out, len(out) >= 2 && len(out) <= max
}
