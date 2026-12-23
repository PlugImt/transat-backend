package routes

import (
	"database/sql"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/olimtpe"
	"github.com/plugimt/transat-backend/middlewares"
)

// SetupOlimtpeRoutes exposes OL'IMT'PE. Every path stays under "/olimtpe", which middlewares.IsPrivatePath keeps
// out of the logs and statistics.
func SetupOlimtpeRoutes(router fiber.Router, _ *sql.DB, h *olimtpe.Handler) {
	// Without a session, on purpose: these handlers must not be able to know who is calling.
	anonymous := router.Group("/olimtpe/anonymous")
	anonymous.Post("/reports", h.CreateAnonymous)
	anonymous.Get("/report", h.GetMine)
	anonymous.Post("/report/messages", h.WriteMine)
	anonymous.Delete("/report", h.DeleteMine)

	group := router.Group("/olimtpe", middlewares.JWTMiddleware)
	group.Get("", h.Get)
	group.Get("/events/:id", h.GetEvent)
	group.Post("/reports", h.Create)
	// Who may read which report is decided for each one.
	group.Get("/reports", h.List)
	group.Get("/reports/:id", h.GetReport)
	group.Patch("/reports/:id", h.SetStatus)
	group.Post("/reports/:id/messages", h.Reply)
	group.Post("/reports/:id/share", h.Share)

	plan := h.Require(func(r olimtpe.Rights) bool { return r.CanPlan })
	group.Get("/people", plan, h.SearchPeople)
	group.Put("/events/:id", plan, h.SetEvent)

	manage := h.Require(func(r olimtpe.Rights) bool { return r.CanManage })
	group.Put("/team/:public_id", manage, h.SetMember)
	group.Delete("/team/:public_id", manage, h.RemoveMember)
	group.Post("/contacts", manage, h.SaveContact)
	group.Put("/contacts/:id", manage, h.SaveContact)
	group.Delete("/contacts/:id", manage, h.DeleteContact)
}
