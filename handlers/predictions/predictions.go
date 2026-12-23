// Package predictions serves the guessing game: questions with a deadline, points for the right answer, rankings.
// There is never any money nor prize.
package predictions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/plugimt/transat-backend/handlers/campus"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
	"github.com/plugimt/transat-backend/utils"
)

const (
	maxOptions  = 12
	maxDuration = 365 * 24 * time.Hour
)

type Handler struct {
	db       *sql.DB
	announce campus.Announcer
	now      func() time.Time
}

func NewHandler(db *sql.DB, announcer campus.Announcer) *Handler {
	return &Handler{db: db, announce: announcer, now: time.Now}
}

// Points of a right answer, from 1 when everybody found it to 10 when nearly nobody did.
func Points(right, total int) int {
	if total == 0 || right == 0 {
		return 0
	}
	return 1 + int(math.Round(9*(1-float64(right)/float64(total))))
}

// SeasonStart is the 1st of September before now: the ranking starts again every school year.
func SeasonStart(now time.Time) time.Time {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		paris = time.UTC
	}
	t := now.In(paris)
	year := t.Year()
	if t.Month() < time.September {
		year--
	}
	return time.Date(year, time.September, 1, 0, 0, 0, 0, paris)
}

type Option struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
	Bets  *int   `json:"bets,omitempty"`
}

type Prediction struct {
	ID        int          `json:"id"`
	Club      *campus.Club `json:"club"`
	Question  string       `json:"question"`
	ClosesAt  time.Time    `json:"closes_at"`
	Closed    bool         `json:"closed"`
	Result    *int         `json:"result"`
	Points    int          `json:"points"`
	Mine      *int         `json:"mine"`
	Bets      int          `json:"bets"`
	CanManage bool         `json:"can_manage"`
	// CanBet: whoever asks the question, and will give its answer, does not play.
	CanBet  bool     `json:"can_bet"`
	Options []Option `json:"options"`
}

func (h *Handler) list(ctx context.Context, who, where string, args ...any) ([]Prediction, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT p.id, c.id_clubs, c.name, c.picture, p.question, p.closes_at, p.result, p.points, b.id_option,
		       (SELECT count(*) FROM prediction_bets x WHERE x.id_prediction = p.id), p.created_by IS NOT DISTINCT FROM $1,
		       EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles WHERE nr.email = $1 AND (r.name = 'ADMIN' OR r.name = `+campus.RespoRole+`))
		FROM predictions p LEFT JOIN clubs c ON c.id_clubs = p.id_clubs LEFT JOIN prediction_bets b ON b.id_prediction = p.id AND b.email = $1
		WHERE `+where, append([]any{who}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Prediction{}
	at := map[int]int{}
	var ids []int64
	for rows.Next() {
		p := Prediction{Options: []Option{}}
		var club sql.NullInt64
		var name, picture sql.NullString
		var author bool
		if err := rows.Scan(&p.ID, &club, &name, &picture, &p.Question, &p.ClosesAt, &p.Result, &p.Points, &p.Mine, &p.Bets, &author, &p.CanManage); err != nil {
			return nil, err
		}
		if club.Valid {
			p.Club = &campus.Club{ID: int(club.Int64), Name: name.String, Picture: picture.String}
		}
		p.CanManage = p.CanManage || author
		p.Closed = p.Result != nil || !h.now().Before(p.ClosesAt)
		p.CanBet = !author && !p.Closed
		at[p.ID] = len(out)
		ids = append(ids, int64(p.ID))
		out = append(out, p)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	options, err := h.db.QueryContext(ctx, `SELECT o.id_prediction, o.id, o.label, (SELECT count(*) FROM prediction_bets b WHERE b.id_option = o.id)
		FROM prediction_options o WHERE o.id_prediction = ANY($1) ORDER BY o.id_prediction, o.position`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer options.Close()
	for options.Next() {
		var id, bets int
		var o Option
		if err := options.Scan(&id, &o.ID, &o.Label, &bets); err != nil {
			return nil, err
		}
		p := &out[at[id]]
		// What others answered shows once one cannot copy it any more.
		if p.Closed || p.Mine != nil || !p.CanBet {
			o.Bets = &bets
		}
		p.Options = append(p.Options, o)
	}
	return out, options.Err()
}

type score struct {
	Rank int `json:"rank"`
	campus.Person
	GraduationYear *int `json:"graduation_year"`
	Points         int  `json:"points"`
	Right          int  `json:"right"`
	Total          int  `json:"total"`
	Me             bool `json:"me"`
}

func (h *Handler) scores(ctx context.Context, who string, year, limit int) ([]score, error) {
	rows, err := h.db.QueryContext(ctx, `
		WITH s AS (
			SELECT b.email, sum(CASE WHEN b.id_option = p.result THEN p.points ELSE 0 END) AS points,
			       count(*) FILTER (WHERE b.id_option = p.result) AS good, count(*) AS total
			FROM prediction_bets b JOIN predictions p ON p.id = b.id_prediction JOIN newf n ON n.email = b.email
			WHERE p.result IS NOT NULL AND p.resolved_at >= $1 AND ($2 = 0 OR n.graduation_year = $2) GROUP BY b.email),
		r AS (SELECT s.*, rank() OVER (ORDER BY points DESC, good DESC, total) AS rank FROM s)
		SELECT r.rank, `+campus.PersonColumns+`, n.graduation_year, r.points, r.good, r.total, r.email = $3
		FROM r JOIN newf n ON n.email = r.email WHERE r.rank <= $4 OR r.email = $3 ORDER BY r.rank, n.first_name`, SeasonStart(h.now()), year, who, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []score{}
	for rows.Next() {
		var s score
		if err := rows.Scan(append(append([]any{&s.Rank}, s.Fields()...), &s.GraduationYear, &s.Points, &s.Right, &s.Total, &s.Me)...); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// List returns the game: GET /predictions.
func (h *Handler) List(c *fiber.Ctx) error {
	ctx, who := c.UserContext(), campus.Email(c)
	open, err := h.list(ctx, who, `p.result IS NULL ORDER BY (p.closes_at > now()) DESC, p.closes_at LIMIT 100`)
	if err != nil {
		return campus.ServerError(c, "predictions", err)
	}
	done, err := h.list(ctx, who, `p.result IS NOT NULL ORDER BY p.resolved_at DESC LIMIT 30`)
	if err != nil {
		return campus.ServerError(c, "predictions", err)
	}
	clubs, err := campus.ManagedClubs(ctx, h.db, who)
	if err != nil {
		return campus.ServerError(c, "clubs", err)
	}
	admin, err := campus.IsAdmin(ctx, h.db, who)
	if err != nil {
		return campus.ServerError(c, "rights", err)
	}
	return c.JSON(fiber.Map{"open": open, "done": done, "clubs": clubs, "can_create": admin || len(clubs) > 0, "is_admin": admin})
}

// Ranking returns the best of the school year, of everybody or of one class: GET /predictions/ranking?year=.
func (h *Handler) Ranking(c *fiber.Ctx) error {
	list, err := h.scores(c.UserContext(), campus.Email(c), c.QueryInt("year"), 100)
	if err != nil {
		return campus.ServerError(c, "ranking", err)
	}
	return c.JSON(list)
}

func (h *Handler) one(c *fiber.Ctx) (*Prediction, error) {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return nil, campus.Invalid(c, "Invalid prediction")
	}
	list, err := h.list(c.UserContext(), campus.Email(c), `p.id = $2`, id)
	if err != nil {
		return nil, campus.ServerError(c, "prediction", err)
	}
	if len(list) == 0 {
		return nil, campus.NotFound(c)
	}
	return &list[0], nil
}

// Create asks something: POST /predictions. club_id is left out by administrators for the whole school.
func (h *Handler) Create(c *fiber.Ctx) error {
	var req struct {
		Club     int       `json:"club_id"`
		Question string    `json:"question"`
		Options  []string  `json:"options"`
		ClosesAt time.Time `json:"closes_at"`
	}
	if err := c.BodyParser(&req); err != nil {
		return campus.Invalid(c, "Invalid prediction")
	}
	req.Question = strings.TrimSpace(req.Question)
	labels, ok := campus.Labels(req.Options, maxOptions)
	now := h.now()
	if !ok || req.Question == "" || campus.TooLong(req.Question, 200) || !req.ClosesAt.After(now) || req.ClosesAt.Sub(now) > maxDuration {
		return campus.Invalid(c, "A prediction needs a question, two different answers and a deadline")
	}
	ctx, who := c.UserContext(), campus.Email(c)
	allowed, err := campus.ManagesClub(ctx, h.db, who, req.Club)
	if err != nil {
		return campus.ServerError(c, "rights", err)
	}
	if !allowed {
		return campus.Forbidden(c)
	}
	var id int
	if err := campus.Tx(ctx, h.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO predictions (id_clubs, question, closes_at, created_by) VALUES (NULLIF($1, 0), $2, $3, $4) RETURNING id`, req.Club, req.Question, req.ClosesAt, who).Scan(&id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO prediction_options (id_prediction, label, position) SELECT $1, l, i FROM unnest($2::text[]) WITH ORDINALITY x(l, i)`, id, pq.Array(labels))
		return err
	}); err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23503" {
			return campus.NotFound(c)
		}
		return campus.ServerError(c, "create prediction", err)
	}
	if req.Club > 0 {
		h.tell(ctx, services.Announcement{
			DedupeKey: fmt.Sprintf("prediction:%d", id), ExpiresAt: req.ClosesAt,
			Audience: push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceAll}, InterestedClubID: req.Club},
			Compose: func(_ string, l *i18n.Localizer) (string, string) {
				return "Transat", appI18n.Localize(l, "prediction_notification.new", "New prediction: {{.Question}}", map[string]any{"Question": req.Question})
			},
		})
	}
	c.Status(fiber.StatusCreated)
	list, err := h.list(ctx, who, `p.id = $2`, id)
	if err != nil || len(list) == 0 {
		return campus.ServerError(c, "prediction", err)
	}
	return c.JSON(list[0])
}

func (h *Handler) tell(ctx context.Context, a services.Announcement) {
	a.Kind, a.Category, a.Navigation = "prediction", models.NotificationPredictions, models.ServiceNavigation("predictions")
	if _, err := h.announce.Announce(ctx, a); err != nil {
		utils.LogLineKeyValue(utils.LevelError, "Prediction notification", err)
	}
}

// Bet chooses an answer, or changes it until the deadline: PUT /predictions/:id/bet {option}.
func (h *Handler) Bet(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	var req struct {
		Option int `json:"option"`
	}
	if err := c.BodyParser(&req); err != nil {
		return campus.Invalid(c, "Invalid answer")
	}
	if !p.CanBet {
		code := "own"
		if p.Closed {
			code = "closed"
		}
		return campus.Fail(c, fiber.StatusConflict, code, "You cannot answer this prediction")
	}
	res, err := h.db.ExecContext(c.UserContext(), `
		INSERT INTO prediction_bets (id_prediction, email, id_option)
		SELECT p.id, $2::varchar, o.id FROM predictions p JOIN prediction_options o ON o.id_prediction = p.id
		WHERE p.id = $1 AND o.id = $3 AND p.result IS NULL AND p.closes_at > $4
		ON CONFLICT (id_prediction, email) DO UPDATE SET id_option = EXCLUDED.id_option, placed_at = now()`, p.ID, campus.Email(c), req.Option, h.now())
	if err != nil {
		return campus.ServerError(c, "bet", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return campus.Invalid(c, "Unknown answer")
	}
	return h.Get(c)
}

func (h *Handler) Get(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	return c.JSON(p)
}

// Resolve gives the right answer: POST /predictions/:id/result {option}. Giving it again corrects a mistake; people
// are told once.
func (h *Handler) Resolve(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	if !p.CanManage {
		return campus.Forbidden(c)
	}
	var req struct {
		Option int `json:"option"`
	}
	if err := c.BodyParser(&req); err != nil {
		return campus.Invalid(c, "Invalid answer")
	}
	known := false
	for _, o := range p.Options {
		known = known || o.ID == req.Option
	}
	if !known {
		return campus.Invalid(c, "Unknown answer")
	}
	ctx := c.UserContext()
	var points int
	if err := campus.Tx(ctx, h.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE predictions SET result = $2, resolved_at = COALESCE(resolved_at, $3), closes_at = LEAST(closes_at, $3) WHERE id = $1`, p.ID, req.Option, h.now()); err != nil {
			return err
		}
		var right, total int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE id_option = $2), count(*) FROM prediction_bets WHERE id_prediction = $1`, p.ID, req.Option).Scan(&right, &total); err != nil {
			return err
		}
		points = Points(right, total)
		_, err := tx.ExecContext(ctx, `UPDATE predictions SET points = $2 WHERE id = $1`, p.ID, points)
		return err
	}); err != nil {
		return campus.ServerError(c, "resolve", err)
	}
	if p.Result == nil {
		for _, won := range []bool{true, false} {
			var emails []string
			if err := h.db.QueryRowContext(ctx, `SELECT COALESCE(array_agg(email), '{}') FROM prediction_bets WHERE id_prediction = $1 AND (id_option = $2) = $3`, p.ID, req.Option, won).Scan(pq.Array(&emails)); err != nil || len(emails) == 0 {
				continue
			}
			key := map[bool]string{true: "won", false: "lost"}[won]
			h.tell(ctx, services.Announcement{
				DedupeKey: fmt.Sprintf("prediction_result:%d:%s", p.ID, key),
				Audience:  push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceUsers, Emails: emails}},
				Compose: func(_ string, l *i18n.Localizer) (string, string) {
					return "Transat", appI18n.Localize(l, "prediction_notification."+key, "{{.Question}}", map[string]any{"Question": p.Question, "Points": points})
				},
			})
		}
	}
	return h.Get(c)
}

// Delete cancels a prediction, points included: DELETE /predictions/:id.
func (h *Handler) Delete(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	if !p.CanManage {
		return campus.Forbidden(c)
	}
	if _, err := h.db.ExecContext(c.UserContext(), `DELETE FROM predictions WHERE id = $1`, p.ID); err != nil {
		return campus.ServerError(c, "delete prediction", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}
