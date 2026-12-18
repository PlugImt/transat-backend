package routes

import (
	"database/sql"

	"github.com/plugimt/transat-backend/handlers/club" // Import the club handlers
	"github.com/plugimt/transat-backend/middlewares"
	"github.com/plugimt/transat-backend/utils"

	"github.com/gofiber/fiber/v2"
)

func SetupClubRoutes(router fiber.Router, db *sql.DB, clubHandler *club.ClubHandler) {

	clubGroup := router.Group("/club", middlewares.JWTMiddleware, middlewares.NewfAuthMiddleware(db), utils.EnhanceSentryEventWithEmail)

	clubGroup.Get("", clubHandler.GetClub)
	clubGroup.Get("/", clubHandler.GetClub)
	clubGroup.Get("/:id", clubHandler.GetClubByID)
	clubGroup.Get("/:id/members", clubHandler.GetClubMembers)
	clubGroup.Post("", clubHandler.CreateClub)
	clubGroup.Post("/", clubHandler.CreateClub)
	clubGroup.Patch("/:id", clubHandler.UpdateClub)
	clubGroup.Post("/:id/respo", clubHandler.AddClubRespo)
	clubGroup.Delete("/:id/respo", clubHandler.RemoveClubRespo)
	clubGroup.Put("/:id/titles/:public_id", clubHandler.SetMemberTitle)

	clubGroup.Post("/:id/join", clubHandler.JoinClub)
	clubGroup.Post("/:id/leave", clubHandler.LeaveClub)

}
