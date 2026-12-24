package tickets

import (
	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/services/eventalbums"
)

// GetAlbum returns the photo album of an event: GET /event/:id/album.
func (h *Handler) GetAlbum(c *fiber.Ctx) error {
	id, ok := eventID(c)
	if !ok {
		return campus.Invalid(c, "Invalid event")
	}
	return h.sendAlbum(c, id)
}

func (h *Handler) sendAlbum(c *fiber.Ctx, id int) error {
	manage, err := campus.ManagesEvent(c.UserContext(), h.db, campus.Email(c), id)
	if err != nil {
		return problem(c, "album", err)
	}
	st, err := eventalbums.Get(c.UserContext(), h.db, id, manage)
	if err != nil {
		return campus.ServerError(c, "album", err)
	}
	return c.JSON(fiber.Map{"album": st.Album, "source": st.Source, "suggestions": st.Suggestions, "can_manage": manage})
}

// Albums returns every event that has an album: GET /event/albums.
func (h *Handler) Albums(c *fiber.Ctx) error {
	links, err := eventalbums.All(c.UserContext(), h.db)
	if err != nil {
		return campus.ServerError(c, "albums", err)
	}
	return c.JSON(links)
}

// SetAlbum links the event to an album, or to none (album_id 0): PUT /event/:id/album.
func (h *Handler) SetAlbum(c *fiber.Ctx) error {
	id, err := h.manager(c)
	if id == 0 {
		return err
	}
	var req struct {
		AlbumID int `json:"album_id"`
	}
	if err := c.BodyParser(&req); err != nil || req.AlbumID < 0 {
		return campus.Invalid(c, "Invalid album")
	}
	if req.AlbumID > 0 {
		var exists bool
		if err := h.db.QueryRowContext(c.UserContext(), `SELECT EXISTS (SELECT 1 FROM photo_albums a WHERE a.id_photo_albums = $1
			AND a.visibility = 'published' AND a.deleted_at IS NULL AND NOT a.hidden)`, req.AlbumID).Scan(&exists); err != nil {
			return campus.ServerError(c, "album", err)
		}
		if !exists {
			return campus.NotFound(c)
		}
	}
	if err := eventalbums.Set(c.UserContext(), h.db, h.announce, id, req.AlbumID); err != nil {
		return campus.ServerError(c, "album", err)
	}
	return h.sendAlbum(c, id)
}
