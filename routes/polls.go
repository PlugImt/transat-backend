package routes

import (
	"database/sql"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/handlers/polls"
	"github.com/plugimt/transat-backend/handlers/predictions"
	"github.com/plugimt/transat-backend/handlers/search"
	"github.com/plugimt/transat-backend/middlewares"
	"github.com/plugimt/transat-backend/utils"
)

// SetupPollRoutes exposes the polls of clubs and the guessing game, for students like the clubs.
func SetupPollRoutes(router fiber.Router, db *sql.DB, announcer campus.Announcer) {
	poll := polls.NewHandler(db, announcer)
	g := router.Group("/polls", middlewares.JWTMiddleware, middlewares.NewfAuthMiddleware(db), utils.EnhanceSentryEventWithEmail)
	g.Get("", poll.List)
	g.Post("", poll.Create)
	g.Get("/:id", poll.Get)
	g.Delete("/:id", poll.Delete)
	g.Put("/:id/vote", poll.Vote)
	g.Post("/:id/close", poll.Close)

	router.Get("/search", middlewares.JWTMiddleware, middlewares.NewfAuthMiddleware(db), search.NewHandler(db).Get)

	guess := predictions.NewHandler(db, announcer)
	p := router.Group("/predictions", middlewares.JWTMiddleware, middlewares.NewfAuthMiddleware(db), utils.EnhanceSentryEventWithEmail)
	p.Get("", guess.List)
	p.Post("", guess.Create)
	p.Get("/ranking", guess.Ranking)
	p.Get("/:id", guess.Get)
	p.Delete("/:id", guess.Delete)
	p.Put("/:id/bet", guess.Bet)
	p.Post("/:id/result", guess.Resolve)
}
