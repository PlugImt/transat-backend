package routes

import (
	"database/sql"

	"github.com/plugimt/transat-backend/handlers/event" // Import the event handlers
	"github.com/plugimt/transat-backend/handlers/tickets"
	"github.com/plugimt/transat-backend/middlewares"
	"github.com/plugimt/transat-backend/utils"

	"github.com/gofiber/fiber/v2"
)

func SetupEventRoutes(router fiber.Router, db *sql.DB, eventHandler *event.EventHandler, t *tickets.Handler) {

	eventGroup := router.Group("/event", middlewares.JWTMiddleware, middlewares.NewfAuthMiddleware(db), utils.EnhanceSentryEventWithEmail)

	eventGroup.Get("", eventHandler.GetEvent)
	eventGroup.Get("/", eventHandler.GetEvent)
	eventGroup.Get("/albums", t.Albums)
	eventGroup.Get("/:id", eventHandler.GetEventByID)
	eventGroup.Get("/:id/members", eventHandler.GetEventMembers)
	eventGroup.Post("", eventHandler.CreateEvent)
	eventGroup.Post("/", eventHandler.CreateEvent)
	eventGroup.Patch("/:id", eventHandler.UpdateEvent)
	eventGroup.Delete("/:id", eventHandler.DeleteEvent)
	eventGroup.Get("/club/:id", eventHandler.GetEventByClubID)

	eventGroup.Post("/:id/join", eventHandler.JoinEvent)
	eventGroup.Post("/:id/leave", eventHandler.LeaveEvent)

	eventGroup.Get("/:id/tickets", t.Get)
	eventGroup.Put("/:id/tickets", t.Set)
	eventGroup.Post("/:id/tickets/mine", t.Take)
	eventGroup.Delete("/:id/tickets/mine", t.Drop)
	eventGroup.Put("/:id/tickets/scanners", t.SetScanners)
	eventGroup.Get("/:id/tickets/people", t.People)
	eventGroup.Get("/:id/tickets/door", t.Door)
	eventGroup.Post("/:id/tickets/scan", t.Scan)
	eventGroup.Delete("/:id/tickets/scan/:ticket", t.Undo)
	eventGroup.Get("/:id/album", t.GetAlbum)
	eventGroup.Put("/:id/album", t.SetAlbum)
}
