// Package favorites tells people when a dish they like is on the menu.
package favorites

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

var little = map[string]bool{"a": true, "au": true, "aux": true, "de": true, "des": true, "du": true, "d": true, "la": true, "le": true, "les": true, "l": true,
	"et": true, "en": true, "un": true, "une": true, "sur": true, "facon": true, "maison": true, "bio": true, "sauce": true}

// words of a dish's name, without accents, little words nor plurals.
func words(name string) map[string]bool {
	plain, _, err := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), strings.ToLower(strings.ReplaceAll(name, "œ", "oe")))
	if err != nil {
		plain = strings.ToLower(name)
	}
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(plain, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(w) > 3 {
			w = strings.TrimRight(w, "sx")
		}
		if !little[w] {
			out[w] = true
		}
	}
	return out
}

// Same reports whether two names are the same dish: "Poulet rôti" and "poulets rotis maison" are, "Pizza au
// chèvre" and "Pizza végétarienne" are not.
func Same(a, b string) bool {
	x, y := words(a), words(b)
	if len(x) == 0 || len(y) == 0 {
		return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	common := 0
	for w := range x {
		if y[w] {
			common++
		}
	}
	return float64(common)/float64(len(x)+len(y)-common) >= 0.75
}

func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

type Announcer interface {
	Announce(ctx context.Context, a services.Announcement) (push.EnqueueResult, error)
}

// Notify tells everybody whose favourite is served on the day (YYYY-MM-DD), once a day.
func Notify(ctx context.Context, db *sql.DB, announce Announcer, day string, expires time.Time) error {
	var menu []string
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT a.name FROM restaurant_meals m JOIN restaurant_articles a USING (id_restaurant_articles) WHERE m.date_served = $1`, day)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		menu = append(menu, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(menu) == 0 {
		return err
	}
	rows, err = db.QueryContext(ctx, `SELECT f.email, a.name FROM restaurant_favorites f JOIN restaurant_articles a USING (id_restaurant_articles)
		WHERE NOT EXISTS (SELECT 1 FROM restaurant_favorite_alerts x WHERE x.email = f.email AND x.day = $1) ORDER BY f.email`, day)
	if err != nil {
		return err
	}
	liked := map[string]map[string]bool{}
	for rows.Next() {
		var email, name string
		if err := rows.Scan(&email, &name); err != nil {
			rows.Close()
			return err
		}
		for _, dish := range menu {
			if Same(name, dish) {
				if liked[email] == nil {
					liked[email] = map[string]bool{}
				}
				liked[email][dish] = true
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// People with the same dishes get the same message.
	groups := map[string][]string{}
	for email, dishes := range liked {
		names := make([]string, 0, len(dishes))
		for d := range dishes {
			names = append(names, capitalize(d))
		}
		sort.Strings(names)
		text := strings.Join(names, ", ")
		groups[text] = append(groups[text], email)
	}
	for text, emails := range groups {
		sort.Strings(emails)
		// Claimed first: a crash loses an alert rather than sending it twice.
		var claimed []string
		for _, e := range emails {
			res, err := db.ExecContext(ctx, `INSERT INTO restaurant_favorite_alerts (email, day) VALUES ($1, $2) ON CONFLICT DO NOTHING`, e, day)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				claimed = append(claimed, e)
			}
		}
		if len(claimed) == 0 {
			continue
		}
		sum := sha256.Sum256([]byte(text + "|" + strings.Join(claimed, ",")))
		if _, err := announce.Announce(ctx, services.Announcement{
			Kind: "favorite_dish", Category: models.NotificationFavoriteDish, DedupeKey: fmt.Sprintf("favorite_dish:%s:%s", day, hex.EncodeToString(sum[:8])),
			Audience: push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceUsers, Emails: claimed}},
			Compose: func(_ string, l *i18n.Localizer) (string, string) {
				return appI18n.Localize(l, "favorite_dish_notification.title", "Your favourite dish", nil),
					appI18n.Localize(l, "favorite_dish_notification.message", "On the menu today: {{.Dish}}", map[string]any{"Dish": text})
			},
			Navigation: models.RestaurantNavigation(), ExpiresAt: expires,
		}); err != nil {
			return err
		}
	}
	return nil
}
