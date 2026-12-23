// Package polls serves the polls clubs ask their members, or everybody.
package polls

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	maxOptions  = 10
	maxDuration = 90 * 24 * time.Hour
)

type Handler struct {
	db       *sql.DB
	announce campus.Announcer
	now      func() time.Time
}

func NewHandler(db *sql.DB, announcer campus.Announcer) *Handler {
	return &Handler{db: db, announce: announcer, now: time.Now}
}

type Option struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
	Mine  bool   `json:"mine"`
	// Votes and Voters only once the caller may see the results.
	Votes  *int            `json:"votes,omitempty"`
	Voters []campus.Person `json:"voters,omitempty"`
}

type Poll struct {
	ID          int         `json:"id"`
	Club        campus.Club `json:"club"`
	Question    string      `json:"question"`
	Multiple    bool        `json:"multiple"`
	Anonymous   bool        `json:"anonymous"`
	MembersOnly bool        `json:"members_only"`
	ClosesAt    time.Time   `json:"closes_at"`
	Closed      bool        `json:"closed"`
	Voted       bool        `json:"voted"`
	CanManage   bool        `json:"can_manage"`
	Voters      int         `json:"voters"`
	Options     []Option    `json:"options"`
}

// visible: open to all, or one belongs to the club, or manages it. $1 is the caller.
const manages = `EXISTS (SELECT 1 FROM newf_roles nr JOIN roles r ON r.id_roles = nr.id_roles WHERE nr.email = $1 AND (r.name = 'ADMIN' OR r.name = ` + campus.RespoRole + `))`
const visible = `(NOT p.members_only OR EXISTS (SELECT 1 FROM clubs_members m WHERE m.id_clubs = p.id_clubs AND m.email = $1) OR ` + manages + `)`

func (h *Handler) list(ctx context.Context, who, where string, args ...any) ([]Poll, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT p.id, c.id_clubs, c.name, c.picture, p.question, p.multiple, p.anonymous, p.members_only, p.closes_at, `+manages+`,
		       (SELECT count(DISTINCT v.email) FROM poll_votes v JOIN poll_options o ON o.id = v.id_option WHERE o.id_poll = p.id)
		FROM polls p JOIN clubs c ON c.id_clubs = p.id_clubs WHERE `+visible+` AND `+where, append([]any{who}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Poll{}
	at := map[int]int{}
	var ids []int64
	for rows.Next() {
		p := Poll{Options: []Option{}}
		if err := rows.Scan(&p.ID, &p.Club.ID, &p.Club.Name, &p.Club.Picture, &p.Question, &p.Multiple, &p.Anonymous, &p.MembersOnly, &p.ClosesAt, &p.CanManage, &p.Voters); err != nil {
			return nil, err
		}
		p.Closed = !h.now().Before(p.ClosesAt)
		at[p.ID] = len(out)
		ids = append(ids, int64(p.ID))
		out = append(out, p)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	options, err := h.db.QueryContext(ctx, `
		SELECT o.id_poll, o.id, o.label, count(v.email), COALESCE(bool_or(v.email = $1), false)
		FROM poll_options o LEFT JOIN poll_votes v ON v.id_option = o.id WHERE o.id_poll = ANY($2)
		GROUP BY o.id ORDER BY o.id_poll, o.position`, who, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer options.Close()
	for options.Next() {
		var poll, votes int
		var o Option
		if err := options.Scan(&poll, &o.ID, &o.Label, &votes, &o.Mine); err != nil {
			return nil, err
		}
		o.Votes = &votes
		p := &out[at[poll]]
		p.Voted = p.Voted || o.Mine
		p.Options = append(p.Options, o)
	}
	for i := range out {
		// Results show after voting, so that nobody follows the crowd.
		if p := &out[i]; !p.Voted && !p.Closed && !p.CanManage {
			for j := range p.Options {
				p.Options[j].Votes = nil
			}
		}
	}
	return out, options.Err()
}

// List returns the polls of a club, or the open ones of every club: GET /polls?club=.
func (h *Handler) List(c *fiber.Ctx) error {
	ctx, who := c.UserContext(), campus.Email(c)
	club := c.QueryInt("club")
	var polls []Poll
	var err error
	canCreate := false
	if club > 0 {
		if canCreate, err = campus.ManagesClub(ctx, h.db, who, club); err == nil {
			polls, err = h.list(ctx, who, `p.id_clubs = $2 ORDER BY (p.closes_at > now()) DESC, p.created_at DESC LIMIT 30`, club)
		}
	} else {
		polls, err = h.list(ctx, who, `p.closes_at > now() ORDER BY p.closes_at LIMIT 30`)
	}
	if err != nil {
		return campus.ServerError(c, "polls", err)
	}
	return c.JSON(fiber.Map{"polls": polls, "can_create": canCreate})
}

func (h *Handler) one(c *fiber.Ctx) (*Poll, error) {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return nil, campus.Invalid(c, "Invalid poll")
	}
	list, err := h.list(c.UserContext(), campus.Email(c), `p.id = $2`, id)
	if err != nil {
		return nil, campus.ServerError(c, "poll", err)
	}
	if len(list) == 0 {
		return nil, campus.NotFound(c)
	}
	return &list[0], nil
}

// Get returns a poll, with who voted what when it is not anonymous and the results are shown: GET /polls/:id.
func (h *Handler) Get(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	if !p.Anonymous && p.Options[0].Votes != nil {
		rows, err := h.db.QueryContext(c.UserContext(), `SELECT v.id_option, `+campus.PersonColumns+` FROM poll_votes v JOIN poll_options o ON o.id = v.id_option
			JOIN newf n ON n.email = v.email WHERE o.id_poll = $1 ORDER BY v.voted_at LIMIT 1000`, p.ID)
		if err != nil {
			return campus.ServerError(c, "voters", err)
		}
		defer rows.Close()
		for rows.Next() {
			var option int
			var who campus.Person
			if err := rows.Scan(append([]any{&option}, who.Fields()...)...); err != nil {
				return campus.ServerError(c, "voters", err)
			}
			for i := range p.Options {
				if p.Options[i].ID == option {
					p.Options[i].Voters = append(p.Options[i].Voters, who)
				}
			}
		}
	}
	return c.JSON(p)
}

// Create asks a question in the name of a club: POST /polls.
func (h *Handler) Create(c *fiber.Ctx) error {
	var req struct {
		Club        int       `json:"club_id"`
		Question    string    `json:"question"`
		Options     []string  `json:"options"`
		Multiple    bool      `json:"multiple"`
		Anonymous   bool      `json:"anonymous"`
		MembersOnly bool      `json:"members_only"`
		ClosesAt    time.Time `json:"closes_at"`
	}
	if err := c.BodyParser(&req); err != nil {
		return campus.Invalid(c, "Invalid poll")
	}
	req.Question = strings.TrimSpace(req.Question)
	labels, ok := campus.Labels(req.Options, maxOptions)
	now := h.now()
	if !ok || req.Question == "" || campus.TooLong(req.Question, 200) || !req.ClosesAt.After(now) || req.ClosesAt.Sub(now) > maxDuration {
		return campus.Invalid(c, "A poll needs a question, two different answers and an end date")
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
	var club string
	err = campus.Tx(ctx, h.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT name FROM clubs WHERE id_clubs = $1`, req.Club).Scan(&club); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO polls (id_clubs, question, multiple, anonymous, members_only, closes_at, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
			req.Club, req.Question, req.Multiple, req.Anonymous, req.MembersOnly, req.ClosesAt, who).Scan(&id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO poll_options (id_poll, label, position) SELECT $1, l, i FROM unnest($2::text[]) WITH ORDINALITY x(l, i)`, id, pq.Array(labels))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return campus.NotFound(c)
	}
	if err != nil {
		return campus.ServerError(c, "create poll", err)
	}
	if _, err := h.announce.Announce(ctx, services.Announcement{
		Kind: "poll", Category: models.NotificationPolls, DedupeKey: fmt.Sprintf("poll:%d", id),
		Audience: push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceAll}, InterestedClubID: req.Club},
		Compose: func(_ string, l *i18n.Localizer) (string, string) {
			return appI18n.Localize(l, "poll_notification.title", "{{.Club}}: your opinion?", map[string]any{"Club": club}), req.Question
		},
		Navigation: models.ClubNavigation(req.Club), ExpiresAt: req.ClosesAt,
	}); err != nil {
		utils.LogLineKeyValue(utils.LevelError, "Poll notification", err)
	}
	c.Status(fiber.StatusCreated)
	list, err := h.list(ctx, who, `p.id = $2`, id)
	if err != nil || len(list) == 0 {
		return campus.ServerError(c, "poll", err)
	}
	return c.JSON(list[0])
}

// Vote replaces the caller's answers; none takes the vote back: PUT /polls/:id/vote {options: [ids]}.
func (h *Handler) Vote(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	var req struct {
		Options []int `json:"options"`
	}
	if err := c.BodyParser(&req); err != nil || (!p.Multiple && len(req.Options) > 1) {
		return campus.Invalid(c, "Invalid vote")
	}
	if p.Closed {
		return campus.Fail(c, fiber.StatusConflict, "closed", "This poll is closed")
	}
	mine := map[int]bool{}
	for _, o := range p.Options {
		mine[o.ID] = true
	}
	for _, id := range req.Options {
		if !mine[id] {
			return campus.Invalid(c, "Unknown answer")
		}
	}
	ctx, who := c.UserContext(), campus.Email(c)
	if err := campus.Tx(ctx, h.db, func(tx *sql.Tx) error {
		// One vote at a time per person: two taps at once must not leave two answers to a single-choice poll.
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('poll:' || $1::text || ':' || $2::text, 0))`, p.ID, who); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM poll_votes v USING poll_options o WHERE o.id = v.id_option AND o.id_poll = $1 AND v.email = $2`, p.ID, who); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO poll_votes (id_option, email) SELECT DISTINCT unnest($1::int[]), $2::varchar`, pq.Array(req.Options), who)
		return err
	}); err != nil {
		return campus.ServerError(c, "vote", err)
	}
	return h.Get(c)
}

// Close ends a poll now: POST /polls/:id/close.
func (h *Handler) Close(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	if !p.CanManage {
		return campus.Forbidden(c)
	}
	if _, err := h.db.ExecContext(c.UserContext(), `UPDATE polls SET closes_at = LEAST(closes_at, $2) WHERE id = $1`, p.ID, h.now()); err != nil {
		return campus.ServerError(c, "close poll", err)
	}
	return h.Get(c)
}

// Delete removes a poll and its votes: DELETE /polls/:id.
func (h *Handler) Delete(c *fiber.Ctx) error {
	p, err := h.one(c)
	if p == nil {
		return err
	}
	if !p.CanManage {
		return campus.Forbidden(c)
	}
	if _, err := h.db.ExecContext(c.UserContext(), `DELETE FROM polls WHERE id = $1`, p.ID); err != nil {
		return campus.ServerError(c, "delete poll", err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}
