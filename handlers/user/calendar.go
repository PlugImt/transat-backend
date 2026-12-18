package user

import (
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/utils"
)

// CalendarResponse is the user's timetable feed: url is null when none is saved.
type CalendarResponse struct {
	URL       *string    `json:"url"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// NormalizeCalendarURL checks an ICS feed address and returns it as the apps should fetch it: webcal:// and
// webcals:// links (what calendar exports often give) become https://. Only http(s) addresses with a host are kept.
func NormalizeCalendarURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", errors.New("empty")
	}
	if len(value) > 2048 {
		return "", errors.New("too long")
	}
	lower := strings.ToLower(value)
	switch {
	case strings.HasPrefix(lower, "webcals://"):
		value = "https://" + value[len("webcals://"):]
	case strings.HasPrefix(lower, "webcal://"):
		value = "https://" + value[len("webcal://"):]
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return "", errors.New("invalid")
	}
	return parsed.String(), nil
}

// GetCalendar handles GET /newf/me/calendar: the timetable feed saved on the account.
func (h *UserHandler) GetCalendar(c *fiber.Ctx) error {
	email := c.Locals("email").(string)
	var value string
	var updated time.Time
	err := h.DB.QueryRowContext(c.UserContext(), `SELECT url, updated_at FROM user_calendars WHERE email = $1`, email).Scan(&value, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return c.JSON(CalendarResponse{})
	}
	if err != nil {
		utils.LogMessage(utils.LevelError, "Failed to read calendar url")
		utils.LogLineKeyValue(utils.LevelError, "Error", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to read the calendar"})
	}
	return c.JSON(CalendarResponse{URL: &value, UpdatedAt: &updated})
}

// SetCalendar handles PUT /newf/me/calendar {"url": "..."}: saves the feed, or forgets it when url is null or
// empty. Idempotent, so an app can simply resend its current value.
func (h *UserHandler) SetCalendar(c *fiber.Ctx) error {
	email := c.Locals("email").(string)
	var req struct {
		URL *string `json:"url"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Expected {\"url\": \"https://...\"}"})
	}
	if req.URL == nil || strings.TrimSpace(*req.URL) == "" {
		if _, err := h.DB.ExecContext(c.UserContext(), `DELETE FROM user_calendars WHERE email = $1`, email); err != nil {
			utils.LogMessage(utils.LevelError, "Failed to delete calendar url")
			utils.LogLineKeyValue(utils.LevelError, "Error", err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save the calendar"})
		}
		return c.JSON(CalendarResponse{})
	}
	value, err := NormalizeCalendarURL(*req.URL)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid calendar url"})
	}
	var updated time.Time
	err = h.DB.QueryRowContext(c.UserContext(), `
		INSERT INTO user_calendars (email, url) VALUES ($1, $2)
		ON CONFLICT (email) DO UPDATE SET url = EXCLUDED.url, updated_at = now()
		RETURNING updated_at`, email, value).Scan(&updated)
	if err != nil {
		utils.LogMessage(utils.LevelError, "Failed to save calendar url")
		utils.LogLineKeyValue(utils.LevelError, "Error", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save the calendar"})
	}
	return c.JSON(CalendarResponse{URL: &value, UpdatedAt: &updated})
}
