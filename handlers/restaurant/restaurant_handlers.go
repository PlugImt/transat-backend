package restaurant

import (
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/plugimt/transat-backend/models"

	"github.com/plugimt/transat-backend/handlers/restaurant/repository"
	"github.com/plugimt/transat-backend/handlers/restaurant/service"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/utils"

	"github.com/gofiber/fiber/v2"
)

type RestaurantHandler struct {
	MenuRepository *repository.MenuRepository
	MenuService    *service.MenuService
	Scheduler      *Scheduler
}

func NewRestaurantHandler(db *sql.DB, transService *services.TranslationService, notifService *services.NotificationService) *RestaurantHandler {
	menuRepo := repository.NewMenuRepository(db, notifService)
	menuService := service.NewMenuService()
	scheduler := NewScheduler(menuRepo, menuService)

	return &RestaurantHandler{
		MenuRepository: menuRepo,
		MenuService:    menuService,
		Scheduler:      scheduler,
	}
}

func (h *RestaurantHandler) GetRestaurantMenu(c *fiber.Ctx) error {
	utils.LogHeader("🍽️ Get Restaurant Menu")

	language := c.Query("language")

	if language == "" {
		utils.LogMessage(utils.LevelWarn, "No language specified, defaulting to French")
		language = "fr"
	}

	// ?date=YYYY-MM-DD: a past day of the last week, so people can still rate what they ate (default: today).
	day := utils.FormatParis(utils.Now(), "2006-01-02")
	if raw := c.Query("date"); raw != "" {
		parsed, err := ParseMenuDate(raw, utils.Now())
		if err != nil {
			utils.LogFooter()
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		day = parsed
	}
	menuResponse, err := h.MenuRepository.GetMenuCategorized(c.Locals("email").(string), day)
	if err != nil {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Failed to get today's menu: %v", err))
		utils.LogFooter()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to retrieve menu",
		})
	}

	totalItems := len(menuResponse.GrilladesMidi) + len(menuResponse.Migrateurs) + len(menuResponse.Cibo) +
		len(menuResponse.AccompMidi) + len(menuResponse.GrilladesSoir) + len(menuResponse.AccompSoir)

	if totalItems == 0 {
		utils.LogMessage(utils.LevelInfo, "No menu found for today")
		utils.LogFooter()
		return c.Status(fiber.StatusOK).JSON(menuResponse)
	}

	utils.LogMessage(utils.LevelInfo, fmt.Sprintf("Retrieved categorized menu with %d total items", totalItems))
	utils.LogFooter()

	return c.JSON(menuResponse)
}

// GetDishDetails retrieves detailed information about a specific dish
func (h *RestaurantHandler) GetDishDetails(c *fiber.Ctx) error {
	utils.LogHeader("🍽️ Get Dish Details")

	dishIDParam := c.Params("id")
	if dishIDParam == "" {
		utils.LogMessage(utils.LevelError, "Missing dish ID parameter")
		utils.LogFooter()
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Dish ID is required",
		})
	}

	dishID, err := strconv.Atoi(dishIDParam)
	if err != nil {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Invalid dish ID: %s", dishIDParam))
		utils.LogFooter()
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid dish ID format",
		})
	}

	dishDetails, err := h.MenuRepository.GetDishDetails(dishID)
	if err != nil {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Failed to get dish details: %v", err))
		utils.LogFooter()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to retrieve dish details",
		})
	}

	if dishDetails == nil {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Dish not found: ID %d", dishID))
		utils.LogFooter()
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"error": "Dish not found",
		})
	}

	utils.LogMessage(utils.LevelInfo, fmt.Sprintf("Retrieved details for dish"))
	utils.LogFooter()
	return c.JSON(dishDetails)
}

// PostDishReview allows users to post a review/rating for a specific dish
func (h *RestaurantHandler) PostDishReview(c *fiber.Ctx) error {
	utils.LogHeader("🌟 Post Dish Review")

	dishIDParam := c.Params("id")
	if dishIDParam == "" {
		utils.LogMessage(utils.LevelError, "Missing dish ID parameter")
		utils.LogFooter()
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Dish ID is required",
		})
	}

	dishID, err := strconv.Atoi(dishIDParam)
	if err != nil {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Invalid dish ID: %s", dishIDParam))
		utils.LogFooter()
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid dish ID format",
		})
	}

	userEmail, ok := c.Locals("email").(string)
	if !ok || userEmail == "" {
		utils.LogMessage(utils.LevelError, "No email found in JWT token")
		utils.LogFooter()
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"error": "Authentication required",
		})
	}

	var reviewRequest struct {
		Rating  int    `json:"rating" validate:"required,min=1,max=5"`
		Comment string `json:"comment,omitempty"`
	}

	if err := c.BodyParser(&reviewRequest); err != nil {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Failed to parse request body: %v", err))
		utils.LogFooter()
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Invalid request format",
		})
	}

	if reviewRequest.Rating < 1 || reviewRequest.Rating > 5 {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Invalid rating: %d", reviewRequest.Rating))
		utils.LogFooter()
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Rating must be between 1 and 5",
		})
	}

	result, err := h.MenuRepository.SaveDishReview(dishID, userEmail, reviewRequest.Rating, reviewRequest.Comment)
	if err != nil {
		utils.LogMessage(utils.LevelError, fmt.Sprintf("Failed to save review: %v", err))
		utils.LogFooter()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to save review",
		})
	}

	utils.LogMessage(utils.LevelInfo, fmt.Sprintf("Review saved for dish %s by %s: %d stars", result.DishName, userEmail, reviewRequest.Rating))
	utils.LogFooter()

	return c.JSON(result)
}

func (h *RestaurantHandler) GetRestaurantTestMenu(c *fiber.Ctx) error {
	utils.LogHeader("🍽️ Get Restaurant Test Menu")

	utils.LogMessage(utils.LevelInfo, "Returning test menu data")
	utils.LogFooter()

	return c.JSON(&models.CategorizedMenuResponse{
		GrilladesMidi: []models.MenuItemWithRating{
			{ID: 20, Name: "poulet rôti", AverageRating: 0, Rated: false, NumberOfServices: 1},
			{ID: 84, Name: "spaghetti à la bolognaise", AverageRating: 4.7, Rated: true, NumberOfServices: 2},
			{ID: 68, Name: "vol au vent de colin", AverageRating: 0, Rated: false, NumberOfServices: 1},
		},
		Migrateurs: []models.MenuItemWithRating{
			{ID: 165, Name: "estouffade de calamars à la nazaré", AverageRating: 4.8, Rated: true, NumberOfServices: 5},
			{ID: 164, Name: "boulette de boeuf à la crème de champignons", AverageRating: 4.3, Rated: false, NumberOfServices: 4},
		},
		Cibo: []models.MenuItemWithRating{
			{ID: 52, Name: "risotto aux champignons et courgettes", AverageRating: 4.6, Rated: false, NumberOfServices: 8},
			{ID: 67, Name: "pizza végétarienne", AverageRating: 4.4, Rated: false, NumberOfServices: 3},
		},
		AccompMidi: []models.MenuItemWithRating{
			{ID: 12, Name: "gâteau de choux fleurs noix et mimolette", AverageRating: 0, Rated: false, NumberOfServices: 140},
			{ID: 15, Name: "fenouil rôti", AverageRating: 4.0, Rated: true, NumberOfServices: 7},
		},
		GrilladesSoir: []models.MenuItemWithRating{
			{ID: 66, Name: "filet deiglegin croûte dolives", AverageRating: 0, Rated: false, NumberOfServices: 1},
			{ID: 59, Name: "filet de poulet tandoori", AverageRating: 4.7, Rated: false, NumberOfServices: 4},
			{ID: 86, Name: "pizza au chèvre", AverageRating: 0, Rated: false, NumberOfServices: 13590809362},
		},
		AccompSoir: []models.MenuItemWithRating{
			{ID: 103, Name: "haricots beurre persillées", AverageRating: 4.1, Rated: false, NumberOfServices: 2},
			{ID: 50, Name: "lentilles vertes bio", AverageRating: 4.0, Rated: true, NumberOfServices: 2},
		},
		UpdatedDate: utils.FormatParis(h.MenuRepository.GetLastMenuUpdateTime(), time.RFC3339),
	})
}

// CheckAndUpdateMenuCron is the cron endpoint
func (h *RestaurantHandler) CheckAndUpdateMenuCron() (bool, error) {
	return h.Scheduler.CheckAndUpdateMenuCron()
}

// MenuHistoryDays is how far back a menu can be asked for (to rate a dish eaten a few days ago).
const MenuHistoryDays = 7

// ParseMenuDate checks a requested menu day: YYYY-MM-DD, not in the future, at most MenuHistoryDays back.
func ParseMenuDate(raw string, now time.Time) (string, error) {
	day, err := time.ParseInLocation("2006-01-02", raw, utils.ParisLocation)
	if err != nil {
		return "", fmt.Errorf("date must be YYYY-MM-DD")
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, utils.ParisLocation)
	if day.After(today) || day.Before(today.AddDate(0, 0, -MenuHistoryDays)) {
		return "", fmt.Errorf("date must be within the last %d days", MenuHistoryDays)
	}
	return day.Format("2006-01-02"), nil
}
