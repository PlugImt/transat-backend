package profile

import (
	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/services/badges"
)

// GetBadges returns the caller's badges and how far the next ones are: GET /users/me/badges.
func (h *ProfileHandler) GetBadges(c *fiber.Ctx) error {
	ctx, who := c.UserContext(), campus.Email(c)
	list, err := badges.Update(ctx, h.DB, who)
	if err != nil {
		return campus.ServerError(c, "badges", err)
	}
	featured, err := badges.Featured(ctx, h.DB, who)
	if err != nil {
		return campus.ServerError(c, "badges", err)
	}
	ids := make([]string, len(featured))
	for i, f := range featured {
		ids[i] = f.ID
	}
	return c.JSON(fiber.Map{"badges": list, "featured": ids, "max_featured": badges.MaxFeatured})
}

// SeenBadges: the new badges were shown: POST /users/me/badges/seen.
func (h *ProfileHandler) SeenBadges(c *fiber.Ctx) error {
	if err := badges.Seen(c.UserContext(), h.DB, campus.Email(c)); err != nil {
		return campus.ServerError(c, "badges", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// FeatureBadges chooses those shown on the profile: PUT /users/me/badges/featured {badges: [ids]}.
func (h *ProfileHandler) FeatureBadges(c *fiber.Ctx) error {
	var req struct {
		Badges []string `json:"badges"`
	}
	if err := c.BodyParser(&req); err != nil || len(req.Badges) > badges.MaxFeatured {
		return campus.Invalid(c, "Invalid badges")
	}
	if err := badges.Choose(c.UserContext(), h.DB, campus.Email(c), req.Badges); err != nil {
		return campus.ServerError(c, "badges", err)
	}
	return h.GetBadges(c)
}
