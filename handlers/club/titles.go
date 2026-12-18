package club

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/utils"
)

func nullableString(s sql.NullString) interface{} {
	if !s.Valid {
		return nil
	}
	return s.String
}

type titleRequest struct {
	Title *string `json:"title"`
}

// SetMemberTitle gives a member or respo of a club their title in it ("Président", "Trésorière"...).
// Only the club's respos and admins may set titles, so nobody can make one up for themselves.
// PUT /club/:id/titles/:public_id {"title": "..."}; null or empty removes the title.
func (h *ClubHandler) SetMemberTitle(c *fiber.Ctx) error {
	clubID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid club ID"})
	}
	publicID := c.Params("public_id")
	if !models.IsPublicID(publicID) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "User not found"})
	}
	var req titleRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request format"})
	}
	title := ""
	if req.Title != nil {
		if title, err = models.NormalizeClubTitle(*req.Title); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
	}

	var clubName string
	if err := h.db.QueryRow(`SELECT name FROM clubs WHERE id_clubs = $1`, clubID).Scan(&clubName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Club not found"})
		}
		return h.titleError(c, "Failed to get club", err)
	}
	roleName := fmt.Sprintf("%s_respo", strings.ToLower(strings.ReplaceAll(clubName, " ", "")))

	var allowed bool
	if err := h.db.QueryRow(`
		SELECT EXISTS (
			SELECT 1 FROM newf_roles nr JOIN roles r ON nr.id_roles = r.id_roles
			WHERE nr.email = $1 AND (r.name = 'ADMIN' OR r.name = $2)
		)`, c.Locals("email").(string), roleName).Scan(&allowed); err != nil {
		return h.titleError(c, "Failed to check permissions", err)
	}
	if !allowed {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Only the club's respos can set titles"})
	}

	// The person must belong to the club, as a member or as a respo.
	var email string
	err = h.db.QueryRow(`
		SELECT n.email FROM newf n
		WHERE n.public_id = $1::uuid AND (
			EXISTS (SELECT 1 FROM clubs_members cm WHERE cm.email = n.email AND cm.id_clubs = $2)
			OR EXISTS (
				SELECT 1 FROM newf_roles nr JOIN roles r ON nr.id_roles = r.id_roles
				WHERE nr.email = n.email AND r.name = $3
			)
		)`, publicID, clubID, roleName).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "This person is not in the club"})
	}
	if err != nil {
		return h.titleError(c, "Failed to find member", err)
	}

	if title == "" {
		_, err = h.db.Exec(`DELETE FROM club_titles WHERE email = $1 AND id_clubs = $2`, email, clubID)
	} else {
		_, err = h.db.Exec(`
			INSERT INTO club_titles (email, id_clubs, title) VALUES ($1, $2, $3)
			ON CONFLICT (email, id_clubs) DO UPDATE SET title = EXCLUDED.title, updated_at = now()
		`, email, clubID, title)
	}
	if err != nil {
		return h.titleError(c, "Failed to save title", err)
	}

	var out interface{}
	if title != "" {
		out = title
	}
	return c.JSON(fiber.Map{"public_id": publicID, "title": out})
}

func (h *ClubHandler) titleError(c *fiber.Ctx, message string, err error) error {
	utils.LogMessage(utils.LevelError, message)
	utils.LogLineKeyValue(utils.LevelError, "Error", err)
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": message})
}
