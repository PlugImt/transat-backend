package restaurant

import (
	"context"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/plugimt/transat-backend/handlers/campus"
	"github.com/plugimt/transat-backend/handlers/restaurant/internal"
	"github.com/plugimt/transat-backend/services/favorites"
	"github.com/plugimt/transat-backend/utils"
)

type favorite struct {
	ID         int        `json:"id"`
	Name       string     `json:"name"`
	LastServed *time.Time `json:"last_served"`
	Times      int        `json:"times_served"`
	// Same holds the ids under which the kitchen wrote the same dish otherwise, its own included.
	Same []int `json:"same"`
}

// GetFavorites returns the caller's favourite dishes: GET /restaurant/favorites.
func (h *RestaurantHandler) GetFavorites(c *fiber.Ctx) error {
	ctx, db := c.UserContext(), h.MenuRepository.DB
	list := []favorite{}
	rows, err := db.QueryContext(ctx, `
		SELECT a.id_restaurant_articles, a.name, a.last_time_served, (SELECT count(DISTINCT date_served) FROM restaurant_meals m WHERE m.id_restaurant_articles = a.id_restaurant_articles)
		FROM restaurant_favorites f JOIN restaurant_articles a USING (id_restaurant_articles) WHERE f.email = $1 ORDER BY a.name`, campus.Email(c))
	if err != nil {
		return campus.ServerError(c, "favourite dishes", err)
	}
	for rows.Next() {
		var f favorite
		if err := rows.Scan(&f.ID, &f.Name, &f.LastServed, &f.Times); err != nil {
			rows.Close()
			return campus.ServerError(c, "favourite dishes", err)
		}
		list = append(list, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return campus.ServerError(c, "favourite dishes", err)
	}
	if len(list) > 0 {
		all, err := db.QueryContext(ctx, `SELECT id_restaurant_articles, name FROM restaurant_articles`)
		if err != nil {
			return campus.ServerError(c, "dishes", err)
		}
		defer all.Close()
		for all.Next() {
			var id int
			var name string
			if err := all.Scan(&id, &name); err != nil {
				return campus.ServerError(c, "dishes", err)
			}
			for i := range list {
				if id == list[i].ID || favorites.Same(list[i].Name, name) {
					list[i].Same = append(list[i].Same, id)
				}
			}
		}
	}
	for i := range list {
		list[i].Name = internal.CapitalizeItemName(list[i].Name)
	}
	return c.JSON(list)
}

// SetFavorite likes a dish, or stops: PUT and DELETE /restaurant/:id/favorite. Taking it back also takes back the
// same dish written otherwise.
func (h *RestaurantHandler) SetFavorite(c *fiber.Ctx) error {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return campus.Invalid(c, "Invalid dish")
	}
	ctx, db, who := c.UserContext(), h.MenuRepository.DB, campus.Email(c)
	if c.Method() == fiber.MethodPut {
		res, err := db.ExecContext(ctx, `INSERT INTO restaurant_favorites (email, id_restaurant_articles) SELECT $1::varchar, id_restaurant_articles FROM restaurant_articles WHERE id_restaurant_articles = $2
			ON CONFLICT (email, id_restaurant_articles) DO UPDATE SET created_at = restaurant_favorites.created_at`, who, id)
		if err != nil {
			return campus.ServerError(c, "favourite dish", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return campus.NotFound(c)
		}
		return h.GetFavorites(c)
	}
	rows, err := db.QueryContext(ctx, `SELECT f.id_restaurant_articles, a.name, (SELECT name FROM restaurant_articles WHERE id_restaurant_articles = $2)
		FROM restaurant_favorites f JOIN restaurant_articles a USING (id_restaurant_articles) WHERE f.email = $1`, who, id)
	if err != nil {
		return campus.ServerError(c, "favourite dish", err)
	}
	var gone []int
	for rows.Next() {
		var other int
		var name string
		var dish *string
		if err := rows.Scan(&other, &name, &dish); err != nil {
			rows.Close()
			return campus.ServerError(c, "favourite dish", err)
		}
		if other == id || (dish != nil && favorites.Same(name, *dish)) {
			gone = append(gone, other)
		}
	}
	rows.Close()
	for _, other := range gone {
		if _, err := db.ExecContext(ctx, `DELETE FROM restaurant_favorites WHERE email = $1 AND id_restaurant_articles = $2`, who, other); err != nil {
			return campus.ServerError(c, "favourite dish", err)
		}
	}
	return h.GetFavorites(c)
}

// tellFavorites runs after each look at the menu.
func (s *Scheduler) tellFavorites() {
	now := utils.Now()
	if s.MenuRepository.NotifService == nil || !internal.IsNotificationTimeAllowed(now) {
		return
	}
	if err := favorites.Notify(context.Background(), s.MenuRepository.DB, s.MenuRepository.NotifService, utils.FormatParis(now, "2006-01-02"), now.Add(3*time.Hour)); err != nil {
		utils.LogLineKeyValue(utils.LevelError, "Favourite dishes", err)
	}
}

// DishName writes the name of a dish as the app shows it.
func DishName(name string) string { return internal.CapitalizeItemName(name) }
