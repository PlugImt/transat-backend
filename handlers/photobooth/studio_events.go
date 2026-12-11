package photobooth

import (
	"encoding/json"
	"strconv"

	"github.com/gofiber/fiber/v2"
	pb "github.com/plugimt/transat-backend/services/photobooth"
)

// Events prepared in the collage studio: each author edits their own; a booth brings one in with its code.

func parseStudioEvent(c *fiber.Ctx) (pb.StudioEventInput, bool) {
	var in pb.StudioEventInput
	if len(c.Body()) > maxEventJSON {
		_ = c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "body too large"})
		return in, false
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		_ = c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid JSON body"})
		return in, false
	}
	return in, true
}

// ListStudioEvents handles GET /photobooth/studio/events.
func (h *Handler) ListStudioEvents(c *fiber.Ctx) error {
	list, err := h.svc.StudioEvents(c.UserContext(), owner(c))
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(fiber.Map{"events": list, "max_designs": pb.MaxEventDesigns})
}

// CreateStudioEvent handles POST /photobooth/studio/events.
func (h *Handler) CreateStudioEvent(c *fiber.Ctx) error {
	in, ok := parseStudioEvent(c)
	if !ok {
		return nil
	}
	e, err := h.svc.CreateStudioEvent(c.UserContext(), owner(c), in)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.Status(fiber.StatusCreated).JSON(e)
}

// GetStudioEvent handles GET /photobooth/studio/events/:id.
func (h *Handler) GetStudioEvent(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return notFound(c)
	}
	e, err := h.svc.StudioEvent(c.UserContext(), owner(c), id)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(e)
}

// UpdateStudioEvent handles PUT /photobooth/studio/events/:id.
func (h *Handler) UpdateStudioEvent(c *fiber.Ctx) error {
	id, found := eventID(c)
	if !found {
		return notFound(c)
	}
	in, ok := parseStudioEvent(c)
	if !ok {
		return nil
	}
	e, err := h.svc.UpdateStudioEvent(c.UserContext(), owner(c), id, in)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(e)
}

// DeleteStudioEvent handles DELETE /photobooth/studio/events/:id: the event and its collages.
func (h *Handler) DeleteStudioEvent(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return notFound(c)
	}
	if err := h.svc.DeleteStudioEvent(c.UserContext(), owner(c), id); err != nil {
		return fail(c, err)
	}
	return c.JSON(fiber.Map{"ok": true})
}

// MoveDesign handles PUT /photobooth/studio/designs/:id/event: {"event_id": n} moves it to another of the author's
// events (a collage never leaves events altogether).
func (h *Handler) MoveDesign(c *fiber.Ctx) error {
	id, found := designID(c)
	if !found {
		return notFound(c)
	}
	var b struct {
		EventID int64 `json:"event_id"`
	}
	if err := json.Unmarshal(c.Body(), &b); err != nil || b.EventID < 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid JSON body"})
	}
	d, err := h.svc.SetDesignEvent(c.UserContext(), owner(c), id, b.EventID)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(d)
}

// BoothEventByCode handles GET /photobooth/booth/events/code/:code: a studio event and its collages.
func (h *Handler) BoothEventByCode(c *fiber.Ctx) error {
	e, err := h.svc.BoothEventByCode(c.UserContext(), c.Params("code"))
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(e)
}

// EventDesignPreview handles GET /admin/photobooth/events/:id/designs/:design/preview.
func (h *Handler) EventDesignPreview(c *fiber.Ctx) error {
	id, ok := eventID(c)
	design, err := strconv.ParseInt(c.Params("design"), 10, 64)
	if !ok || err != nil {
		return notFound(c)
	}
	jpeg, err := h.svc.EventDesignPreview(c.UserContext(), id, design)
	if err != nil {
		return fail(c, err)
	}
	c.Set(fiber.HeaderContentType, "image/jpeg")
	c.Set(fiber.HeaderCacheControl, "private, max-age=60")
	return c.Send(jpeg)
}
