package routes

import (
	"database/sql"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/handlers/carpool"
	"github.com/plugimt/transat-backend/middlewares"
	"github.com/plugimt/transat-backend/utils"
)

func SetupCarpoolRoutes(router fiber.Router, db *sql.DB, h *carpool.Handler) {
	g := router.Group("/carpool", middlewares.JWTMiddleware, middlewares.NewfAuthMiddleware(db), utils.EnhanceSentryEventWithEmail)
	// The address service is free: it is asked with restraint.
	perPerson := limiter.New(limiter.Config{Max: 60, Expiration: time.Minute, KeyGenerator: func(c *fiber.Ctx) string { return "carpool-geo-" + campus.Email(c) }})
	g.Get("/places", perPerson, h.SearchPlaces)
	g.Post("/route", perPerson, h.Preview)
	g.Get("/trips", h.Search)
	g.Post("/trips", h.Create)
	g.Get("/mine", h.Mine)
	g.Get("/wishes", h.Wishes)
	g.Post("/wishes", h.Wish)
	g.Delete("/wishes/:id", h.Unwish)
	g.Get("/reports", h.Reports)
	g.Post("/reports/:id/handled", h.Handle)
	g.Get("/trips/:id", h.Get)
	g.Delete("/trips/:id", h.Cancel)
	g.Post("/trips/:id/request", h.Ask)
	g.Delete("/trips/:id/request", h.Withdraw)
	g.Put("/trips/:id/requests/:request", h.Answer)
	g.Post("/trips/:id/report", h.Report)
}
