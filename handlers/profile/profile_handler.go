package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/badges"
	"github.com/plugimt/transat-backend/utils"
)

type ProfileHandler struct {
	DB        *sql.DB
	R2Service *services.R2Service
}

func NewProfileHandler(db *sql.DB, r2Service *services.R2Service) *ProfileHandler {
	return &ProfileHandler{DB: db, R2Service: r2Service}
}

var errProfileNotFound = errors.New("profile not found")

// Shared by both lookups: only student accounts have public profiles, like the other student features.
const profileSelect = `
	SELECT
		n.public_id::text,
		n.id_newf,
		n.email,
		n.first_name,
		n.last_name,
		NULLIF(n.profile_picture, ''),
		NULLIF(n.formation_name, ''),
		n.graduation_year,
		NULLIF(n.campus, ''),
		TO_CHAR(n.creation_date AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		COALESCE(p.bio, ''),
		COALESCE(p.emoji, ''),
		COALESCE(p.interests, '{}'),
		COALESCE(p.decoration_image_ids, '{}'),
		COALESCE(p.decoration_emojis, '{}'),
		COALESCE(p.pronouns, ''),
		COALESCE(p.hometown, ''),
		COALESCE(p.accent_color, ''),
		COALESCE(p.socials, '{}'::jsonb)::text,
		COALESCE(p.prompts, '[]'::jsonb)::text
	FROM newf n
	LEFT JOIN user_profiles p ON p.email = n.email
	WHERE EXISTS (
		SELECT 1 FROM newf_roles nr
		JOIN roles r ON nr.id_roles = r.id_roles
		WHERE nr.email = n.email AND r.name IN ('NEWF', 'ADMIN')
	)
`

// load builds a profile from a row filter ("n.public_id = $1::uuid" or "n.email = $1").
func (h *ProfileHandler) load(filter string, arg string, viewerEmail string) (*models.PublicProfile, error) {
	var (
		profile                    models.PublicProfile
		email                      string
		memberNumber               int
		picture, formation, campus sql.NullString
		graduationYear             sql.NullInt64
		interests                  []string
		decorationImageIDs         []int64
		decorationEmojis           []string
		socials, prompts           string
	)

	err := h.DB.QueryRow(profileSelect+" AND "+filter, arg).Scan(
		&profile.ID, &memberNumber, &email, &profile.FirstName, &profile.LastName,
		&picture, &formation, &graduationYear, &campus, &profile.JoinedAt,
		&profile.Bio, &profile.Emoji, pq.Array(&interests),
		pq.Array(&decorationImageIDs), pq.Array(&decorationEmojis),
		&profile.Pronouns, &profile.Hometown, &profile.AccentColor, &socials, &prompts,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errProfileNotFound
	}
	if err != nil {
		return nil, err
	}

	profile.MemberNumber = memberNumber
	profile.IsMe = strings.EqualFold(email, viewerEmail)
	profile.ProfilePicture = nullable(picture)
	profile.FormationName = nullable(formation)
	profile.Campus = nullable(campus)
	if graduationYear.Valid {
		year := int(graduationYear.Int64)
		profile.GraduationYear = &year
	}
	profile.Interests = interests
	if profile.Interests == nil {
		profile.Interests = []string{}
	}
	profile.DecorationEmojis = decorationEmojis
	if profile.DecorationEmojis == nil {
		profile.DecorationEmojis = []string{}
	}
	profile.Socials = map[string]string{}
	if err := json.Unmarshal([]byte(socials), &profile.Socials); err != nil || profile.Socials == nil {
		profile.Socials = map[string]string{}
	}
	profile.Prompts = []models.ProfilePrompt{}
	if err := json.Unmarshal([]byte(prompts), &profile.Prompts); err != nil || profile.Prompts == nil {
		profile.Prompts = []models.ProfilePrompt{}
	}
	if err := h.loadDecorationImages(&profile, email, decorationImageIDs); err != nil {
		return nil, err
	}

	if err := h.loadActivity(&profile, email); err != nil {
		return nil, err
	}
	profile.Badges = badgesFor(memberNumber, profile)
	if profile.Showcase, err = h.showcase(email); err != nil {
		return nil, err
	}
	return &profile, nil
}

func (h *ProfileHandler) loadDecorationImages(profile *models.PublicProfile, email string, ids []int64) error {
	profile.DecorationImages = []models.ProfileDecorationImage{}
	if len(ids) == 0 {
		return nil
	}

	rows, err := h.DB.Query(`
		SELECT selected.file_id, f.path
		FROM unnest($1::integer[]) WITH ORDINALITY AS selected(file_id, position)
		JOIN files f ON f.id_files = selected.file_id AND f.email = $2
			AND LOWER(f.path) ~ '[.](jpg|jpeg|png|webp)$'
		ORDER BY selected.position
	`, pq.Array(ids), email)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			return err
		}
		profile.DecorationImages = append(profile.DecorationImages, models.ProfileDecorationImage{
			ID:  id,
			URL: h.R2Service.GetPublicURL(path),
		})
	}
	return rows.Err()
}

// loadActivity fills data that is already visible elsewhere in the app (club and event member lists,
// reviews, the bassine leaderboard), only aggregated.
func (h *ProfileHandler) loadActivity(profile *models.PublicProfile, email string) error {
	profile.Clubs = []models.ProfileClub{}

	// Clubs the user belongs to, leads (respo role) or holds a title in; leads and titles first.
	rows, err := h.DB.Query(`
		SELECT c.id_clubs, c.name, COALESCE(c.picture, ''), lead.is_respo, t.title
		FROM clubs c
		LEFT JOIN club_titles t ON t.id_clubs = c.id_clubs AND t.email = $1
		CROSS JOIN LATERAL (
			SELECT EXISTS (
				SELECT 1 FROM newf_roles nr
				JOIN roles r ON nr.id_roles = r.id_roles
				WHERE nr.email = $1 AND r.name = LOWER(REPLACE(c.name, ' ', '')) || '_respo'
			) AS is_respo
		) lead
		WHERE lead.is_respo OR t.title IS NOT NULL
			OR EXISTS (SELECT 1 FROM clubs_members cm WHERE cm.id_clubs = c.id_clubs AND cm.email = $1)
		ORDER BY lead.is_respo DESC, (t.title IS NULL), c.name
	`, email)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var club models.ProfileClub
		var title sql.NullString
		if err := rows.Scan(&club.ID, &club.Name, &club.Picture, &club.IsRespo, &title); err != nil {
			return err
		}
		club.Title = nullable(title)
		profile.Clubs = append(profile.Clubs, club)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	if err := h.DB.QueryRow(`SELECT COUNT(*) FROM restaurant_articles_notes WHERE email = $1`, email).Scan(&profile.Stats.Reviews); err != nil {
		return err
	}
	if err := h.DB.QueryRow(`SELECT COUNT(*) FROM events_attendents WHERE email = $1`, email).Scan(&profile.Stats.Events); err != nil {
		return err
	}

	if err := h.DB.QueryRow(`SELECT count(DISTINCT s.id_events) FROM olimtpe_shift_people p JOIN olimtpe_shifts s ON s.id = p.id_shift
		WHERE p.email = $1 AND s.ends_at < now()`, email).Scan(&profile.Stats.RespoVSS); err != nil {
		return err
	}
	var team models.ProfileOlimtpe
	err = h.DB.QueryRow(`
		SELECT is_referent, duty FROM olimtpe_team WHERE email = $1`, email).Scan(&team.IsReferent, &team.Duty)
	team.Events = profile.Stats.RespoVSS
	if err == nil {
		profile.Olimtpe = &team
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	var bassine models.ProfileBassine
	err = h.DB.QueryRow(`
		SELECT score, rank FROM (
			SELECT email, score, RANK() OVER (ORDER BY score DESC, email ASC) AS rank FROM bassine_scores
		) ranked WHERE email = $1
	`, email).Scan(&bassine.Score, &bassine.Rank)
	if err == nil {
		profile.Stats.Bassine = &bassine
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// showcase brings somebody's badges up to date, so that they show even if they never opened their own page.
func (h *ProfileHandler) showcase(email string) ([]models.ProfileBadge, error) {
	ctx := context.Background()
	if _, err := badges.Update(ctx, h.DB, email); err != nil {
		return nil, err
	}
	shown, err := badges.Featured(ctx, h.DB, email)
	out := make([]models.ProfileBadge, len(shown))
	for i, b := range shown {
		out[i] = models.ProfileBadge(b)
	}
	return out, err
}

func badgesFor(memberNumber int, profile models.PublicProfile) []string {
	list := []string{}
	if memberNumber <= models.PioneerMemberLimit {
		list = append(list, models.BadgePioneer)
	}
	for _, club := range profile.Clubs {
		if club.IsRespo {
			list = append(list, models.BadgeClubLeader)
			break
		}
	}
	if profile.Stats.Reviews >= models.CriticReviews {
		list = append(list, models.BadgeCritic)
	}
	return list
}

func nullable(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

// GetMyProfile returns the logged-in user's own profile, as others see it.
func (h *ProfileHandler) GetMyProfile(c *fiber.Ctx) error {
	email := c.Locals("email").(string)
	return h.respond(c, "n.email = $1", email, email)
}

// GetProfile returns the public profile of the user with the given public id.
func (h *ProfileHandler) GetProfile(c *fiber.Ctx) error {
	id := c.Params("id")
	if !models.IsPublicID(id) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "User not found"})
	}
	return h.respond(c, "n.public_id = $1::uuid", id, c.Locals("email").(string))
}

func (h *ProfileHandler) respond(c *fiber.Ctx, filter, arg, viewerEmail string) error {
	profile, err := h.load(filter, arg, viewerEmail)
	if errors.Is(err, errProfileNotFound) {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "User not found"})
	}
	if err != nil {
		utils.LogMessage(utils.LevelError, "Failed to load profile")
		utils.LogLineKeyValue(utils.LevelError, "Error", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to load profile"})
	}
	return c.JSON(profile)
}

// UpdateMyProfile changes the customizable part of the logged-in user's profile.
func (h *ProfileHandler) UpdateMyProfile(c *fiber.Ctx) error {
	email := c.Locals("email").(string)

	var req models.ProfileUpdateRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request format"})
	}
	if err := req.Normalize(); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	// Absent fields keep their stored value.
	var interests interface{}
	if req.Interests != nil {
		interests = pq.Array(*req.Interests)
	}
	var decorationImageIDs interface{}
	if req.DecorationImageIDs != nil {
		if len(*req.DecorationImageIDs) > 0 {
			var owned int
			if err := h.DB.QueryRow(`
				SELECT COUNT(*) FROM files
				WHERE email = $1 AND id_files = ANY($2::integer[])
					AND LOWER(path) ~ '[.](jpg|jpeg|png|webp)$'
			`, email, pq.Array(*req.DecorationImageIDs)).Scan(&owned); err != nil {
				utils.LogMessage(utils.LevelError, "Failed to verify profile decoration images")
				utils.LogLineKeyValue(utils.LevelError, "Error", err)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save profile"})
			}
			if owned != len(*req.DecorationImageIDs) {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Decoration images must belong to your account"})
			}
		}
		decorationImageIDs = pq.Array(*req.DecorationImageIDs)
	}
	var decorationEmojis interface{}
	if req.DecorationEmojis != nil {
		decorationEmojis = pq.Array(*req.DecorationEmojis)
	}
	var socials, prompts interface{}
	if req.Socials != nil {
		raw, _ := json.Marshal(*req.Socials)
		socials = string(raw)
	}
	if req.Prompts != nil {
		raw, _ := json.Marshal(*req.Prompts)
		prompts = string(raw)
	}
	_, err := h.DB.Exec(`
		INSERT INTO user_profiles (email, bio, emoji, interests, decoration_image_ids, decoration_emojis,
			pronouns, hometown, accent_color, socials, prompts)
		VALUES ($1, COALESCE($2::text, ''), COALESCE($3::text, ''), COALESCE($4::text[], '{}'),
			COALESCE($5::integer[], '{}'), COALESCE($6::text[], '{}'),
			COALESCE($7::text, ''), COALESCE($8::text, ''), COALESCE($9::text, ''),
			COALESCE($10::jsonb, '{}'), COALESCE($11::jsonb, '[]'))
		ON CONFLICT (email) DO UPDATE SET
			bio = COALESCE($2::text, user_profiles.bio),
			emoji = COALESCE($3::text, user_profiles.emoji),
			interests = COALESCE($4::text[], user_profiles.interests),
			decoration_image_ids = COALESCE($5::integer[], user_profiles.decoration_image_ids),
			decoration_emojis = COALESCE($6::text[], user_profiles.decoration_emojis),
			pronouns = COALESCE($7::text, user_profiles.pronouns),
			hometown = COALESCE($8::text, user_profiles.hometown),
			accent_color = COALESCE($9::text, user_profiles.accent_color),
			socials = COALESCE($10::jsonb, user_profiles.socials),
			prompts = COALESCE($11::jsonb, user_profiles.prompts),
			updated_at = CURRENT_TIMESTAMP
	`, email, req.Bio, req.Emoji, interests, decorationImageIDs, decorationEmojis,
		req.Pronouns, req.Hometown, req.AccentColor, socials, prompts)
	if err != nil {
		utils.LogMessage(utils.LevelError, "Failed to save profile")
		utils.LogLineKeyValue(utils.LevelError, "Error", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save profile"})
	}

	return h.respond(c, "n.email = $1", email, email)
}
