package models

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxBioLength        = 160
	MaxEmojiRunes       = 10 // enough for ZWJ sequences such as family or profession emojis
	MaxInterests        = 6
	MaxDecorationImages = 3
	MaxDecorationEmojis = 4
	PioneerMemberLimit  = 100 // accounts numbered up to this value are pioneers
	CriticReviews       = 10  // RU reviews needed for the "critic" badge
	MaxPronounsLength   = 30
	MaxHometownLength   = 60
	MaxPrompts          = 3
	MaxPromptAnswer     = 120
	MaxClubTitleLength  = 60
)

// Prompts a user can answer on their profile ("My favourite spot on campus: ..."). The app owns the wording.
var PromptCatalog = []string{
	"campus_spot", "ru_dish", "after_class", "superpower", "looking_for", "hot_take", "song", "dream_job",
}

// Social networks a profile can link to. Handles are stored, the app builds the links.
var SocialCatalog = []string{"instagram", "linkedin", "github", "discord", "spotify", "website"}

var (
	handlePattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
	discordPattern = regexp.MustCompile(`^[a-z0-9._]{2,32}$`)
	colorPattern   = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	urlPrefixes    = regexp.MustCompile(`(?i)^(https?://)?(www\.)?(instagram\.com|github\.com|linkedin\.com/in|open\.spotify\.com/user)/`)
)

type ProfilePrompt struct {
	ID     string `json:"id"`
	Answer string `json:"answer"`
}

// Interests a user can pick. The app maps each id to an icon and a label.
var InterestCatalog = []string{
	"music", "sport", "gaming", "movies", "series", "reading", "cooking", "travel",
	"tech", "art", "photography", "nature", "board_games", "fashion", "volunteering", "parties",
}

// Badges are computed server-side from account data, never stored or sent by clients.
const (
	BadgePioneer    = "pioneer"
	BadgeClubLeader = "club_leader"
	BadgeCritic     = "critic"
)

var publicIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsPublicID reports whether s looks like a user public id.
func IsPublicID(s string) bool { return publicIDPattern.MatchString(s) }

type ProfileClub struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Picture string `json:"picture"`
	IsRespo bool   `json:"is_respo"`
	// Title in the club ("Président", "Trésorière"...), set by the club's respos. Nil when none.
	Title *string `json:"title"`
}

type ProfileDecorationImage struct {
	ID  int    `json:"id"`
	URL string `json:"url"`
}

type ProfileBassine struct {
	Score int `json:"score"`
	Rank  int `json:"rank"`
}

type ProfileStats struct {
	Reviews int             `json:"reviews"`
	Events  int             `json:"events"`
	Bassine *ProfileBassine `json:"bassine"`
	// RespoVSS is how many past events they were on duty at for OL'IMT'PE, in the team or not.
	RespoVSS int `json:"respo_vss"`
}

// ProfileBadge is a badge shown on a profile, at level 1 to 3.
type ProfileBadge struct {
	ID    string `json:"id"`
	Level int    `json:"level"`
}

// ProfileOlimtpe is somebody's place in the OL'IMT'PE team. Events repeats ProfileStats.RespoVSS for older apps.
type ProfileOlimtpe struct {
	IsReferent bool   `json:"is_referent"`
	Duty       string `json:"duty"`
	Events     int    `json:"events"`
}

// PublicProfile is everything another student may see about a user. It never contains an email,
// phone number, language, roles or any authentication data.
type PublicProfile struct {
	ID             string   `json:"id"`
	FirstName      string   `json:"first_name"`
	LastName       string   `json:"last_name"`
	ProfilePicture *string  `json:"profile_picture"`
	FormationName  *string  `json:"formation_name"`
	GraduationYear *int     `json:"graduation_year"`
	Campus         *string  `json:"campus"`
	JoinedAt       string   `json:"joined_at"`
	MemberNumber   int      `json:"member_number"`
	Badges         []string `json:"badges"`
	// Showcase holds the badges put forward, with their level. Badges stays for older apps.
	Showcase         []ProfileBadge           `json:"showcase"`
	Bio              string                   `json:"bio"`
	Emoji            string                   `json:"emoji"`
	Interests        []string                 `json:"interests"`
	Pronouns         string                   `json:"pronouns"`
	Hometown         string                   `json:"hometown"`
	AccentColor      string                   `json:"accent_color"`
	Socials          map[string]string        `json:"socials"`
	Prompts          []ProfilePrompt          `json:"prompts"`
	DecorationImages []ProfileDecorationImage `json:"decoration_images"`
	DecorationEmojis []string                 `json:"decoration_emojis"`
	Clubs            []ProfileClub            `json:"clubs"`
	Stats            ProfileStats             `json:"stats"`
	// Olimtpe is set for the members of the OL'IMT'PE team.
	Olimtpe *ProfileOlimtpe `json:"olimtpe"`
	IsMe    bool            `json:"is_me"`
}

// ProfileUpdateRequest holds the profile fields a user may edit; nil fields are left unchanged.
type ProfileUpdateRequest struct {
	Bio                *string            `json:"bio"`
	Emoji              *string            `json:"emoji"`
	Interests          *[]string          `json:"interests"`
	DecorationImageIDs *[]int64           `json:"decoration_image_ids"`
	DecorationEmojis   *[]string          `json:"decoration_emojis"`
	Pronouns           *string            `json:"pronouns"`
	Hometown           *string            `json:"hometown"`
	AccentColor        *string            `json:"accent_color"`
	Socials            *map[string]string `json:"socials"`
	Prompts            *[]ProfilePrompt   `json:"prompts"`
}

// cleanText trims s, drops control characters (newlines too unless keepNewlines) and checks its length.
func cleanText(s string, max int, keepNewlines bool, field string) (string, error) {
	out := strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && !(keepNewlines && c == '\n') {
			return ' '
		}
		return c
	}, s))
	if utf8.RuneCountInString(out) > max {
		return "", fmt.Errorf("%s must be at most %d characters", field, max)
	}
	return out, nil
}

// NormalizeSocial turns what a user typed (a handle, @handle or a profile link) into the stored value.
func NormalizeSocial(network, raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	switch network {
	case "website":
		if !strings.Contains(value, "://") {
			value = "https://" + value
		}
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || !strings.Contains(u.Host, ".") || len(value) > 200 {
			return "", fmt.Errorf("invalid website")
		}
		return value, nil
	case "discord":
		value = strings.ToLower(strings.TrimPrefix(value, "@"))
		if !discordPattern.MatchString(value) {
			return "", fmt.Errorf("invalid discord username")
		}
		return value, nil
	default:
		value = urlPrefixes.ReplaceAllString(value, "")
		value = strings.TrimPrefix(strings.Trim(value, "/"), "@")
		if i := strings.IndexAny(value, "/?#"); i >= 0 {
			value = value[:i]
		}
		if !handlePattern.MatchString(value) {
			return "", fmt.Errorf("invalid %s handle", network)
		}
		return value, nil
	}
}

// NormalizeClubTitle trims a club title; an empty result removes the title.
func NormalizeClubTitle(raw string) (string, error) {
	title, err := cleanText(raw, MaxClubTitleLength, false, "title")
	if err != nil {
		return "", err
	}
	return strings.Join(strings.Fields(title), " "), nil
}

// Normalize trims and validates the request in place.
func (r *ProfileUpdateRequest) Normalize() error {
	if r.Bio != nil {
		bio := strings.Map(func(c rune) rune {
			if unicode.IsControl(c) && c != '\n' {
				return -1
			}
			return c
		}, strings.TrimSpace(*r.Bio))
		if utf8.RuneCountInString(bio) > MaxBioLength {
			return fmt.Errorf("bio must be at most %d characters", MaxBioLength)
		}
		r.Bio = &bio
	}

	if r.Pronouns != nil {
		v, err := cleanText(*r.Pronouns, MaxPronounsLength, false, "pronouns")
		if err != nil {
			return err
		}
		r.Pronouns = &v
	}
	if r.Hometown != nil {
		v, err := cleanText(*r.Hometown, MaxHometownLength, false, "hometown")
		if err != nil {
			return err
		}
		r.Hometown = &v
	}
	if r.AccentColor != nil {
		v := strings.ToUpper(strings.TrimSpace(*r.AccentColor))
		if v != "" && !colorPattern.MatchString(v) {
			return fmt.Errorf("accent_color must be a #RRGGBB color")
		}
		r.AccentColor = &v
	}
	if r.Socials != nil {
		known := make(map[string]bool, len(SocialCatalog))
		for _, id := range SocialCatalog {
			known[id] = true
		}
		clean := make(map[string]string, len(*r.Socials))
		for network, raw := range *r.Socials {
			if !known[network] {
				return fmt.Errorf("unknown social network %q", network)
			}
			v, err := NormalizeSocial(network, raw)
			if err != nil {
				return err
			}
			if v != "" {
				clean[network] = v
			}
		}
		r.Socials = &clean
	}
	if r.Prompts != nil {
		if len(*r.Prompts) > MaxPrompts {
			return fmt.Errorf("at most %d prompts", MaxPrompts)
		}
		known := make(map[string]bool, len(PromptCatalog))
		for _, id := range PromptCatalog {
			known[id] = true
		}
		seen := make(map[string]bool, len(*r.Prompts))
		clean := make([]ProfilePrompt, 0, len(*r.Prompts))
		for _, p := range *r.Prompts {
			if !known[p.ID] {
				return fmt.Errorf("unknown prompt %q", p.ID)
			}
			answer, err := cleanText(p.Answer, MaxPromptAnswer, false, "prompt answer")
			if err != nil {
				return err
			}
			if answer == "" || seen[p.ID] {
				continue
			}
			seen[p.ID] = true
			clean = append(clean, ProfilePrompt{ID: p.ID, Answer: answer})
		}
		r.Prompts = &clean
	}

	if r.Emoji != nil {
		emoji := strings.TrimSpace(*r.Emoji)
		if !isEmoji(emoji) {
			return fmt.Errorf("emoji must be a single emoji")
		}
		r.Emoji = &emoji
	}

	if r.Interests != nil {
		if len(*r.Interests) > MaxInterests {
			return fmt.Errorf("at most %d interests", MaxInterests)
		}
		known := make(map[string]bool, len(InterestCatalog))
		for _, id := range InterestCatalog {
			known[id] = true
		}
		seen := make(map[string]bool, len(*r.Interests))
		unique := make([]string, 0, len(*r.Interests))
		for _, id := range *r.Interests {
			if !known[id] {
				return fmt.Errorf("unknown interest %q", id)
			}
			if !seen[id] {
				seen[id] = true
				unique = append(unique, id)
			}
		}
		r.Interests = &unique
	}

	if r.DecorationImageIDs != nil {
		if len(*r.DecorationImageIDs) > MaxDecorationImages {
			return fmt.Errorf("at most %d decoration images", MaxDecorationImages)
		}
		seen := make(map[int64]bool, len(*r.DecorationImageIDs))
		unique := make([]int64, 0, len(*r.DecorationImageIDs))
		for _, id := range *r.DecorationImageIDs {
			if id <= 0 {
				return fmt.Errorf("invalid decoration image id")
			}
			if !seen[id] {
				seen[id] = true
				unique = append(unique, id)
			}
		}
		r.DecorationImageIDs = &unique
	}

	if r.DecorationEmojis != nil {
		if len(*r.DecorationEmojis) > MaxDecorationEmojis {
			return fmt.Errorf("at most %d decoration emojis", MaxDecorationEmojis)
		}
		seen := make(map[string]bool, len(*r.DecorationEmojis))
		unique := make([]string, 0, len(*r.DecorationEmojis))
		for _, raw := range *r.DecorationEmojis {
			emoji := strings.TrimSpace(raw)
			if emoji == "" || !isEmoji(emoji) {
				return fmt.Errorf("decoration values must be emojis")
			}
			if !seen[emoji] {
				seen[emoji] = true
				unique = append(unique, emoji)
			}
		}
		r.DecorationEmojis = &unique
	}
	return nil
}

// isEmoji accepts the empty string (clears the emoji) or a short run of symbol characters.
func isEmoji(s string) bool {
	if s == "" {
		return true
	}
	if utf8.RuneCountInString(s) > MaxEmojiRunes {
		return false
	}
	hasKeycap := strings.ContainsRune(s, '\u20e3')
	hasSymbol := false
	for _, c := range s {
		if unicode.IsSymbol(c) {
			hasSymbol = true
			continue
		}
		if c == '\u200d' || c == '\ufe0e' || c == '\ufe0f' || c == '\u20e3' || (c >= '\U000e0020' && c <= '\U000e007f') {
			continue
		}
		if hasKeycap && (unicode.IsDigit(c) || c == '#' || c == '*') {
			hasSymbol = true
			continue
		}
		if !hasSymbol || unicode.IsLetter(c) || unicode.IsSpace(c) || unicode.IsControl(c) || unicode.IsPunct(c) {
			return false
		}
	}
	return hasSymbol
}
