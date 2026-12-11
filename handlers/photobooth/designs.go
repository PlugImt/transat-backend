package photobooth

import (
	"encoding/json"
	"io"
	"strconv"

	"github.com/gofiber/fiber/v2"
	pb "github.com/plugimt/transat-backend/services/photobooth"
)

// The collage studio (photobooth.transat.dev): any logged-in user edits their own designs, each in one of their
// events. Booths read the event with its code, then fetch each of its designs with the design's internal code.

func owner(c *fiber.Ctx) string {
	email, _ := c.Locals("email").(string)
	return email
}

func designID(c *fiber.Ctx) (int64, bool) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	return id, err == nil && id > 0
}

type designBody struct {
	Name     string          `json:"name"`
	Preset   string          `json:"preset"`
	Revision int             `json:"revision"`
	EventID  int64           `json:"event_id"`
	Document json.RawMessage `json:"document"`
}

// parseDesignBody answers the request itself and returns false when the body is unusable.
func parseDesignBody(c *fiber.Ctx) (designBody, bool) {
	var b designBody
	if len(c.Body()) > pb.MaxDesignJSON {
		_ = c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "design too large"})
		return b, false
	}
	if err := json.Unmarshal(c.Body(), &b); err != nil || len(b.Document) == 0 {
		_ = c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid JSON body"})
		return b, false
	}
	return b, true
}

func noStore(c *fiber.Ctx) { c.Set(fiber.HeaderCacheControl, "no-store") }

// ListDesigns handles GET /photobooth/studio/designs.
func (h *Handler) ListDesigns(c *fiber.Ctx) error {
	list, err := h.svc.Designs(c.UserContext(), owner(c))
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(fiber.Map{"designs": list, "lifetime_days": int(pb.DesignLifetime.Hours() / 24)})
}

// CreateDesign handles POST /photobooth/studio/designs; "event_id" (one of the user's events) is required.
func (h *Handler) CreateDesign(c *fiber.Ctx) error {
	b, ok := parseDesignBody(c)
	if !ok {
		return nil
	}
	d, err := h.svc.CreateDesign(c.UserContext(), owner(c), b.Name, b.Preset, b.Document, b.EventID)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.Status(fiber.StatusCreated).JSON(d)
}

// GetDesign handles GET /photobooth/studio/designs/:id.
func (h *Handler) GetDesign(c *fiber.Ctx) error {
	id, ok := designID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	d, err := h.svc.Design(c.UserContext(), owner(c), id)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(d)
}

// UpdateDesign handles PUT /photobooth/studio/designs/:id.
func (h *Handler) UpdateDesign(c *fiber.Ctx) error {
	id, found := designID(c)
	if !found {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	b, ok := parseDesignBody(c)
	if !ok {
		return nil
	}
	d, err := h.svc.UpdateDesign(c.UserContext(), owner(c), id, b.Name, b.Document, b.Revision)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(d)
}

// DeleteDesign handles DELETE /photobooth/studio/designs/:id.
func (h *Handler) DeleteDesign(c *fiber.Ctx) error {
	id, ok := designID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	if err := h.svc.DeleteDesign(c.UserContext(), owner(c), id); err != nil {
		return fail(c, err)
	}
	return c.JSON(fiber.Map{"ok": true})
}

// DuplicateDesign handles POST /photobooth/studio/designs/:id/duplicate.
func (h *Handler) DuplicateDesign(c *fiber.Ctx) error {
	id, ok := designID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	d, err := h.svc.DuplicateDesign(c.UserContext(), owner(c), id)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.Status(fiber.StatusCreated).JSON(d)
}

func readUpload(c *fiber.Ctx, limit int) ([]byte, error) {
	header, err := c.FormFile("file")
	if err != nil {
		return nil, c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "send the picture in the \"file\" field"})
	}
	if header.Size > int64(limit) {
		return nil, c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "picture too large"})
	}
	f, err := header.Open()
	if err != nil {
		return nil, c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "unreadable file"})
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "unreadable file"})
	}
	return data, nil
}

// AddDesignAsset handles POST /photobooth/studio/designs/:id/assets (multipart, field "file").
func (h *Handler) AddDesignAsset(c *fiber.Ctx) error {
	id, ok := designID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	data, err := readUpload(c, pb.MaxDesignAssetBytes)
	if data == nil {
		return err
	}
	a, err := h.svc.AddDesignAsset(c.UserContext(), owner(c), id, data)
	if err != nil {
		return fail(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(a)
}

func sendImage(c *fiber.Ctx, mime string, data []byte) error {
	c.Set(fiber.HeaderContentType, mime)
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(data)
}

// DesignAsset handles GET /photobooth/studio/designs/:id/assets/:asset.
func (h *Handler) DesignAsset(c *fiber.Ctx) error {
	id, ok := designID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	mime, data, err := h.svc.DesignAssetData(c.UserContext(), owner(c), id, c.Params("asset"))
	if err != nil {
		return fail(c, err)
	}
	// An asset id never changes content.
	c.Set(fiber.HeaderCacheControl, "private, max-age=31536000, immutable")
	return sendImage(c, mime, data)
}

// SetDesignPreview handles PUT /photobooth/studio/designs/:id/preview (multipart, field "file", a JPEG).
func (h *Handler) SetDesignPreview(c *fiber.Ctx) error {
	id, ok := designID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	data, err := readUpload(c, pb.MaxDesignPreviewBytes)
	if data == nil {
		return err
	}
	if err := h.svc.SetDesignPreview(c.UserContext(), owner(c), id, data); err != nil {
		return fail(c, err)
	}
	return c.JSON(fiber.Map{"ok": true})
}

// DesignPreview handles GET /photobooth/studio/designs/:id/preview.
func (h *Handler) DesignPreview(c *fiber.Ctx) error {
	id, ok := designID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	}
	data, err := h.svc.DesignPreview(c.UserContext(), owner(c), id)
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return sendImage(c, "image/jpeg", data)
}

// BoothDesign handles GET /photobooth/booth/designs/:code: the design typed in the booth's admin panel.
func (h *Handler) BoothDesign(c *fiber.Ctx) error {
	d, err := h.svc.BoothDesignByCode(c.UserContext(), c.Params("code"))
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return c.JSON(d)
}

// BoothDesignAsset handles GET /photobooth/booth/designs/:code/assets/:asset.
func (h *Handler) BoothDesignAsset(c *fiber.Ctx) error {
	mime, data, err := h.svc.BoothDesignAsset(c.UserContext(), c.Params("code"), c.Params("asset"))
	if err != nil {
		return fail(c, err)
	}
	noStore(c)
	return sendImage(c, mime, data)
}
