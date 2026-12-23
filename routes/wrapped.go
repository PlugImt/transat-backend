package routes

import (
	"database/sql"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/wrapped"
	"github.com/plugimt/transat-backend/middlewares"
	"github.com/plugimt/transat-backend/utils"
)

func SetupWrappedRoutes(router fiber.Router, db *sql.DB) {
	h := wrapped.NewHandler(db)
	g := router.Group("/wrapped", middlewares.JWTMiddleware, middlewares.NewfAuthMiddleware(db), utils.EnhanceSentryEventWithEmail)
	g.Get("", h.List)
	g.Get("/:edition", h.Get)
}
