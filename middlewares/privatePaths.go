package middlewares

import (
	"strings"

	"github.com/gofiber/fiber/v2"
)

// privatePrefix holds everything about OL'IMT'PE (help and reports of sexual and gender-based violence).
const privatePrefix = "/olimtpe"

// IsPrivatePath reports whether a request must leave no trace: no access log, no statistics, no Sentry data. A line
// saying who opened these pages, and when, would be enough to guess who sent an anonymous report. Routes ignore
// case, so this does too.
func IsPrivatePath(path string) bool {
	path = strings.ToLower(path)
	return path == privatePrefix || strings.HasPrefix(path, privatePrefix+"/")
}

// SkipPrivate runs a middleware on every request but the private ones. It also spares them the body filters, which
// refuse ordinary sentences (a semicolon, "--"): the OL'IMT'PE handlers check their own fields and every query is
// parameterized.
func SkipPrivate(next fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if IsPrivatePath(c.Path()) {
			return c.Next()
		}
		return next(c)
	}
}
