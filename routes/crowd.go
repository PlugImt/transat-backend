package routes

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/plugimt/transat-backend/handlers/crowd"
	"github.com/plugimt/transat-backend/middlewares"
)

// SetupCrowdRoutes: the counts come in without a session and stay out of the logs (middlewares.IsPrivatePath). It
// must be called before the restaurant routes, whose "/:id" would take "/crowd".
func SetupCrowdRoutes(router fiber.Router, h *crowd.Handler) {
	// The whole campus shares a few addresses, hence a generous limit; it only stops a script inventing a crowd.
	visits := router.Group("/ru/visits", limiter.New(limiter.Config{Max: 240, Expiration: time.Minute}))
	visits.Post("", h.Enter)
	visits.Delete("/:visit", h.Leave)
	router.Get("/restaurant/crowd", middlewares.JWTMiddleware, h.Get)
}
