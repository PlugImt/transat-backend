package photobooth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg" // registers the JPEG decoder for image.DecodeConfig
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Designs are collages made by users on photobooth.transat.dev: a 10x15 cm sheet with a background and layers
// (the guests' photos, pictures, texts drawn as pictures) in any order, position, size and angle. Every design
// belongs to one of its author's studio events (see studio_events.go): the event's code, typed on a booth, is the
// only code the author sees. Each design keeps an internal 6-character code, which the booths use to download it
// after reading the event (and which booths installed before events still accept on their own). Whoever can open a
// booth's admin panel may use any design, with no review. Designs are deleted DesignLifetime after they were
// created.

const (
	DesignLifetime = 365 * 24 * time.Hour
	// MaxDesignAssetBytes stays under the API's 15 MB request limit, multipart envelope included.
	MaxDesignAssetBytes = 12 << 20
	// MaxDesignJSON fits the largest document the editor makes.
	MaxDesignJSON = 256 << 10
	// MaxDesignPreviewBytes is the list's thumbnail, a JPEG the editor draws.
	MaxDesignPreviewBytes = 1 << 20

	DesignCodeLength  = 6
	maxDesignsPerUser = 100
	maxDesignAssets   = 80
	maxDesignLayers   = 60
	maxDesignShots    = 8
	maxAssetPx        = 6000
	maxDesignTextLen  = 300
	// An asset no layer uses any more is deleted only after this, so the editor's undo can bring it back.
	unusedAssetGrace = 24 * time.Hour

	DesignLayerPhoto = "photo"
	DesignLayerImage = "image"
	DesignLayerText  = "text"
)

// designCodeAlphabet leaves out the characters read one for another (0/O, 1/I/L).
const designCodeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

var (
	hexColorRe   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	layerIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	designCodeRe = regexp.MustCompile(`^[` + designCodeAlphabet + `]{6}$`)
	presetRe     = regexp.MustCompile(`^[A-Za-z0-9_:-]{0,60}$`)
	fontRe       = regexp.MustCompile(`^[A-Za-z0-9 _-]{1,40}$`)

	errDesignNotFound = &Error{Status: 404, Message: "design not found"}
)

// DesignBackground fills the sheet: a colour, then a picture covering it.
type DesignBackground struct {
	Color string `json:"color"`
	Asset string `json:"asset,omitempty"`
}

// DesignText is what the editor needs to edit a text again; the booths only draw its Asset.
type DesignText struct {
	Content string  `json:"content"`
	Font    string  `json:"font"`
	Color   string  `json:"color"`
	Size    float64 `json:"size"`
	Align   string  `json:"align"`
	Bold    bool    `json:"bold,omitempty"`
	Italic  bool    `json:"italic,omitempty"`
}

// DesignLayer is one element of the sheet, in canvas pixels; Rotation is in degrees clockwise around its centre.
// Photo layers show shot Shot (1 = first), centre-cropped; image and text layers draw Asset stretched to the box.
type DesignLayer struct {
	ID       string      `json:"id"`
	Kind     string      `json:"kind"`
	Name     string      `json:"name,omitempty"`
	X        float64     `json:"x"`
	Y        float64     `json:"y"`
	W        float64     `json:"w"`
	H        float64     `json:"h"`
	Rotation float64     `json:"rotation"`
	Opacity  float64     `json:"opacity"`
	Hidden   bool        `json:"hidden,omitempty"`
	Locked   bool        `json:"locked,omitempty"`
	Shot     int         `json:"shot,omitempty"`
	Asset    string      `json:"asset,omitempty"`
	Text     *DesignText `json:"text,omitempty"`
}

// DesignDocument is the whole collage; Layers are drawn first to last.
type DesignDocument struct {
	Version    int              `json:"version"`
	Width      int              `json:"width"`
	Height     int              `json:"height"`
	Background DesignBackground `json:"background"`
	Layers     []DesignLayer    `json:"layers"`
}

// DesignAsset describes a picture of a design, without its bytes.
type DesignAsset struct {
	ID     string `json:"id"`
	Mime   string `json:"mime"`
	SHA256 string `json:"sha256"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Size   int    `json:"size"`
}

// DesignSummary is a design as the list shows it.
type DesignSummary struct {
	ID            int64      `json:"id"`
	Code          string     `json:"code"`
	Name          string     `json:"name"`
	Preset        string     `json:"preset"`
	EventID       int64      `json:"event_id"`
	Revision      int        `json:"revision"`
	Width         int        `json:"width"`
	Height        int        `json:"height"`
	PhotoCount    int        `json:"photo_count"`
	HasPreview    bool       `json:"has_preview"`
	AppliedCount  int        `json:"applied_count"`
	LastAppliedAt *time.Time `json:"last_applied_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
}

// Design is a design with its document and pictures.
type Design struct {
	DesignSummary
	Document DesignDocument `json:"document"`
	Assets   []DesignAsset  `json:"assets"`
}

// ---- Document checks ------------------------------------------------------------------------------------

func finite(values ...float64) bool {
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// ParseDesignDocument decodes and checks a document; [assets] are the ids of the design's pictures.
func ParseDesignDocument(raw []byte, assets map[string]bool) (DesignDocument, error) {
	var d DesignDocument
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&d); err != nil {
		return d, invalid("the design is not valid JSON")
	}
	return d, validateDesign(&d, assets)
}

func validateDesign(d *DesignDocument, assets map[string]bool) error {
	d.Version = 1
	// Every booth prints 10x15 cm at 300 DPI, in either orientation.
	if !(d.Width == 1800 && d.Height == 1200) && !(d.Width == 1200 && d.Height == 1800) {
		return invalid("the sheet must be 1800x1200 or 1200x1800 pixels")
	}
	if d.Background.Color == "" {
		d.Background.Color = "#FFFFFF"
	}
	if !hexColorRe.MatchString(d.Background.Color) {
		return invalid("invalid background colour")
	}
	if d.Background.Asset != "" && !assets[d.Background.Asset] {
		return invalid("the background picture is missing")
	}
	if len(d.Layers) > maxDesignLayers {
		return invalid("at most %d layers", maxDesignLayers)
	}
	if d.Layers == nil {
		d.Layers = []DesignLayer{}
	}
	seen := map[string]bool{}
	w, h := float64(d.Width), float64(d.Height)
	for i := range d.Layers {
		l := &d.Layers[i]
		if !layerIDRe.MatchString(l.ID) || seen[l.ID] {
			return invalid("invalid or repeated layer id")
		}
		seen[l.ID] = true
		l.Name = truncateRunes(CleanEventName(l.Name), 60)
		if !finite(l.X, l.Y, l.W, l.H, l.Rotation, l.Opacity) {
			return invalid("invalid layer geometry")
		}
		if l.W < 10 || l.H < 10 || l.W > 4*w || l.H > 4*h || math.Abs(l.X) > 4*w || math.Abs(l.Y) > 4*h {
			return invalid("layer %q is too small or too far off the sheet", l.Name)
		}
		l.Rotation = math.Mod(l.Rotation, 360)
		if l.Opacity <= 0 || l.Opacity > 1 {
			l.Opacity = 1
		}
		switch l.Kind {
		case DesignLayerPhoto:
			if l.Shot < 1 || l.Shot > maxDesignShots {
				return invalid("photo numbers go from 1 to %d", maxDesignShots)
			}
			// The guests' photos are what the booth is for: they are never hidden.
			l.Hidden, l.Asset, l.Text = false, "", nil
		case DesignLayerImage:
			if !assets[l.Asset] {
				return invalid("a picture of the design is missing")
			}
			l.Shot, l.Text = 0, nil
		case DesignLayerText:
			if l.Text == nil {
				return invalid("a text layer has no text")
			}
			t := l.Text
			if len([]rune(t.Content)) > maxDesignTextLen {
				return invalid("texts are at most %d characters", maxDesignTextLen)
			}
			if t.Font == "" {
				t.Font = "Poppins"
			}
			if !fontRe.MatchString(t.Font) || !hexColorRe.MatchString(t.Color) || !finite(t.Size) || t.Size < 4 || t.Size > 2000 {
				return invalid("invalid text style")
			}
			if t.Align != "left" && t.Align != "right" {
				t.Align = "center"
			}
			// A text is drawn as a picture by the editor; until then the booths skip it.
			if l.Asset != "" && !assets[l.Asset] {
				l.Asset = ""
			}
			l.Shot = 0
		default:
			return invalid("unknown layer kind")
		}
	}
	return nil
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n]))
	}
	return s
}

// photoCount is the number of shots the guests take: the highest photo number used.
func (d DesignDocument) photoCount() int {
	n := 0
	for _, l := range d.Layers {
		if l.Kind == DesignLayerPhoto && l.Shot > n {
			n = l.Shot
		}
	}
	return n
}

// boothReady tells what stops a booth from using the design.
func (d DesignDocument) boothReady() error {
	used := map[int]bool{}
	for _, l := range d.Layers {
		if l.Kind == DesignLayerPhoto {
			used[l.Shot] = true
		}
	}
	if len(used) == 0 {
		return invalid("this design has no photo: add at least one on photobooth.transat.dev")
	}
	for n := 1; n <= d.photoCount(); n++ {
		if !used[n] {
			return invalid("photo %d is not on the sheet: the photos must be numbered from 1 without gaps", n)
		}
	}
	return nil
}

// usedAssets lists the pictures the document draws.
func (d DesignDocument) usedAssets() map[string]bool {
	out := map[string]bool{}
	if d.Background.Asset != "" {
		out[d.Background.Asset] = true
	}
	for _, l := range d.Layers {
		if l.Asset != "" {
			out[l.Asset] = true
		}
	}
	return out
}

// NormalizeDesignCode reads a code as typed: case, spaces and dashes do not matter.
func NormalizeDesignCode(raw string) (string, bool) {
	s := strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(raw))
	return s, designCodeRe.MatchString(s)
}

func newDesignCode() (string, error) {
	b := make([]byte, DesignCodeLength)
	max := big.NewInt(int64(len(designCodeAlphabet)))
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = designCodeAlphabet[n.Int64()]
	}
	return string(b), nil
}

func cleanDesignName(name string) string {
	n := truncateRunes(CleanEventName(name), 60)
	if n == "" {
		return "Mon collage"
	}
	return n
}

// ---- Storage --------------------------------------------------------------------------------------------

const designColumns = `id, code, name, preset, event_id, revision, document, preview_jpeg IS NOT NULL, applied_count, last_applied_at,
	created_at, updated_at, expires_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanDesign(r rowScanner) (Design, error) {
	var d Design
	var raw []byte
	err := r.Scan(&d.ID, &d.Code, &d.Name, &d.Preset, &d.EventID, &d.Revision, &raw, &d.HasPreview, &d.AppliedCount,
		&d.LastAppliedAt, &d.CreatedAt, &d.UpdatedAt, &d.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return d, errDesignNotFound
	}
	if err != nil {
		return d, err
	}
	if err := json.Unmarshal(raw, &d.Document); err != nil {
		return d, err
	}
	if d.Document.Layers == nil {
		d.Document.Layers = []DesignLayer{}
	}
	d.Width, d.Height, d.PhotoCount = d.Document.Width, d.Document.Height, d.Document.photoCount()
	return d, nil
}

func (s *Service) designAssets(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, designID int64) ([]DesignAsset, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, mime, sha256, width, height, length(data) FROM photobooth_design_assets
		WHERE design_id = $1 ORDER BY id`, designID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DesignAsset{}
	for rows.Next() {
		var a DesignAsset
		var id int64
		if err := rows.Scan(&id, &a.Mime, &a.SHA256, &a.Width, &a.Height, &a.Size); err != nil {
			return nil, err
		}
		a.ID = strconv.FormatInt(id, 10)
		out = append(out, a)
	}
	return out, rows.Err()
}

func assetSet(list []DesignAsset) map[string]bool {
	out := map[string]bool{}
	for _, a := range list {
		out[a.ID] = true
	}
	return out
}

// Designs lists the user's designs, the most recently edited first.
func (s *Service) Designs(ctx context.Context, owner string) ([]DesignSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+designColumns+` FROM photobooth_designs
		WHERE owner_email = $1 AND expires_at > $2 ORDER BY updated_at DESC, id DESC`, owner, s.now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DesignSummary{}
	for rows.Next() {
		d, err := scanDesign(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d.DesignSummary)
	}
	return out, rows.Err()
}

// Design returns one of the user's designs.
func (s *Service) Design(ctx context.Context, owner string, id int64) (Design, error) {
	d, err := scanDesign(s.db.QueryRowContext(ctx, `SELECT `+designColumns+` FROM photobooth_designs
		WHERE id = $1 AND owner_email = $2 AND expires_at > $3`, id, owner, s.now()))
	if err != nil {
		return d, err
	}
	d.Assets, err = s.designAssets(ctx, s.db, id)
	return d, err
}

// CreateDesign files a new design for [owner] in [eventID], one of their studio events with room left.
func (s *Service) CreateDesign(ctx context.Context, owner, name, preset string, raw []byte, eventID int64) (Design, error) {
	if owner == "" {
		return Design{}, &Error{Status: 401, Message: "log in first"}
	}
	if eventID <= 0 {
		return Design{}, invalid("a collage belongs to an event: create or choose the event first")
	}
	if !presetRe.MatchString(preset) {
		return Design{}, invalid("invalid preset")
	}
	doc, err := ParseDesignDocument(raw, map[string]bool{})
	if err != nil {
		return Design{}, err
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM photobooth_designs WHERE owner_email = $1 AND expires_at > $2`,
		owner, s.now()).Scan(&count); err != nil {
		return Design{}, err
	}
	if count >= maxDesignsPerUser {
		return Design{}, conflict("you already have %d designs: delete some first", maxDesignsPerUser)
	}
	if err := s.requireEventRoom(ctx, owner, eventID); err != nil {
		return Design{}, err
	}
	stored, err := json.Marshal(doc)
	if err != nil {
		return Design{}, err
	}
	now := s.now()
	for range 10 {
		code, err := newDesignCode()
		if err != nil {
			return Design{}, err
		}
		var id int64
		err = s.db.QueryRowContext(ctx, `INSERT INTO photobooth_designs (code, owner_email, name, preset, document,
			event_id, created_at, updated_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $8)
			ON CONFLICT (code) DO NOTHING RETURNING id`,
			code, owner, cleanDesignName(name), preset, stored, eventID, now, now.Add(DesignLifetime)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue // that code is taken: draw another
		}
		if err != nil {
			return Design{}, err
		}
		// The booths notice the new collage through the event's date.
		if err := s.touchEvents(ctx, eventID); err != nil {
			return Design{}, err
		}
		return s.Design(ctx, owner, id)
	}
	return Design{}, errors.New("no free design code after 10 draws")
}

// UpdateDesign replaces a design's name and document. [baseRevision] (when not 0) must be the revision the editor
// started from, so two open editors do not silently overwrite each other.
func (s *Service) UpdateDesign(ctx context.Context, owner string, id int64, name string, raw []byte, baseRevision int) (Design, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Design{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var revision int
	err = tx.QueryRowContext(ctx, `SELECT revision FROM photobooth_designs WHERE id = $1 AND owner_email = $2
		AND expires_at > $3 FOR UPDATE`, id, owner, s.now()).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return Design{}, errDesignNotFound
	}
	if err != nil {
		return Design{}, err
	}
	if baseRevision != 0 && baseRevision != revision {
		return Design{}, conflict("this design was changed elsewhere: reload it")
	}
	assets, err := s.designAssets(ctx, tx, id)
	if err != nil {
		return Design{}, err
	}
	doc, err := ParseDesignDocument(raw, assetSet(assets))
	if err != nil {
		return Design{}, err
	}
	stored, err := json.Marshal(doc)
	if err != nil {
		return Design{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE photobooth_designs SET name = $2, document = $3, revision = revision + 1,
		updated_at = $4 WHERE id = $1`, id, cleanDesignName(name), stored, s.now()); err != nil {
		return Design{}, err
	}
	// The booths notice the change through the event's date (and the collage's revision).
	if _, err := tx.ExecContext(ctx, `UPDATE photobooth_events SET updated_at = now()
		WHERE id = (SELECT event_id FROM photobooth_designs WHERE id = $1)`, id); err != nil {
		return Design{}, err
	}
	// Pictures no layer uses any more, once the editor's undo can no longer want them.
	keep := []int64{}
	for a := range doc.usedAssets() {
		if n, err := strconv.ParseInt(a, 10, 64); err == nil {
			keep = append(keep, n)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM photobooth_design_assets WHERE design_id = $1 AND NOT (id = ANY($2))
		AND created_at < $3`, id, pq.Array(keep), s.now().Add(-unusedAssetGrace)); err != nil {
		return Design{}, err
	}
	if err := tx.Commit(); err != nil {
		return Design{}, err
	}
	return s.Design(ctx, owner, id)
}

// DeleteDesign removes a design and its pictures; booths keep the copy they have until they refresh the event.
func (s *Service) DeleteDesign(ctx context.Context, owner string, id int64) error {
	var eventID int64
	err := s.db.QueryRowContext(ctx, `DELETE FROM photobooth_designs WHERE id = $1 AND owner_email = $2 RETURNING event_id`,
		id, owner).Scan(&eventID)
	if errors.Is(err, sql.ErrNoRows) {
		return errDesignNotFound
	}
	if err != nil {
		return err
	}
	return s.touchEvents(ctx, eventID)
}

// DuplicateDesign copies a design and its pictures into the same event (which must have room left); the copy lives
// a full year.
func (s *Service) DuplicateDesign(ctx context.Context, owner string, id int64) (Design, error) {
	src, err := s.Design(ctx, owner, id)
	if err != nil {
		return Design{}, err
	}
	stored, err := json.Marshal(src.Document)
	if err != nil {
		return Design{}, err
	}
	copyDesign, err := s.CreateDesign(ctx, owner, truncateRunes(src.Name+" (copie)", 60), src.Preset, []byte(`{"width":`+
		strconv.Itoa(src.Document.Width)+`,"height":`+strconv.Itoa(src.Document.Height)+`,"layers":[]}`), src.EventID)
	if err != nil {
		return Design{}, err
	}
	// Copy the pictures, then point the document at the new ids.
	ids := map[string]string{}
	for _, a := range src.Assets {
		var newID int64
		srcID, _ := strconv.ParseInt(a.ID, 10, 64)
		if err := s.db.QueryRowContext(ctx, `INSERT INTO photobooth_design_assets (design_id, mime, sha256, width, height, data)
			SELECT $1, mime, sha256, width, height, data FROM photobooth_design_assets WHERE id = $2 AND design_id = $3
			RETURNING id`, copyDesign.ID, srcID, src.ID).Scan(&newID); err != nil {
			return Design{}, err
		}
		ids[a.ID] = strconv.FormatInt(newID, 10)
	}
	doc := src.Document
	doc.Background.Asset = ids[doc.Background.Asset]
	doc.Layers = append([]DesignLayer(nil), doc.Layers...)
	for i := range doc.Layers {
		if doc.Layers[i].Asset != "" {
			doc.Layers[i].Asset = ids[doc.Layers[i].Asset]
		}
	}
	stored, err = json.Marshal(doc)
	if err != nil {
		return Design{}, err
	}
	return s.UpdateDesign(ctx, owner, copyDesign.ID, copyDesign.Name, stored, 0)
}

// AddDesignAsset stores a PNG or JPEG picture for a design.
func (s *Service) AddDesignAsset(ctx context.Context, owner string, id int64, data []byte) (DesignAsset, error) {
	if len(data) == 0 {
		return DesignAsset{}, invalid("the file is empty")
	}
	if len(data) > MaxDesignAssetBytes {
		return DesignAsset{}, invalid("the picture is larger than %d MB", MaxDesignAssetBytes>>20)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return DesignAsset{}, invalid("the picture must be a PNG or a JPEG")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxAssetPx || cfg.Height > maxAssetPx {
		return DesignAsset{}, invalid("pictures are at most %d pixels wide and tall", maxAssetPx)
	}
	var count int
	err = s.db.QueryRowContext(ctx, `SELECT count(a.id) FROM photobooth_designs d
		LEFT JOIN photobooth_design_assets a ON a.design_id = d.id
		WHERE d.id = $1 AND d.owner_email = $2 AND d.expires_at > $3 GROUP BY d.id`, id, owner, s.now()).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return DesignAsset{}, errDesignNotFound
	}
	if err != nil {
		return DesignAsset{}, err
	}
	if count >= maxDesignAssets {
		return DesignAsset{}, conflict("this design already has %d pictures", maxDesignAssets)
	}
	sum := sha256.Sum256(data)
	a := DesignAsset{Mime: "image/" + format, SHA256: hex.EncodeToString(sum[:]), Width: cfg.Width, Height: cfg.Height, Size: len(data)}
	var newID int64
	if err := s.db.QueryRowContext(ctx, `INSERT INTO photobooth_design_assets (design_id, mime, sha256, width, height, data, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`, id, a.Mime, a.SHA256, a.Width, a.Height, data, s.now()).Scan(&newID); err != nil {
		return DesignAsset{}, err
	}
	a.ID = strconv.FormatInt(newID, 10)
	return a, nil
}

// DesignAssetData returns a picture of one of the user's designs.
func (s *Service) DesignAssetData(ctx context.Context, owner string, id int64, assetID string) (string, []byte, error) {
	n, err := strconv.ParseInt(assetID, 10, 64)
	if err != nil {
		return "", nil, errDesignNotFound
	}
	var mime string
	var data []byte
	err = s.db.QueryRowContext(ctx, `SELECT a.mime, a.data FROM photobooth_design_assets a
		JOIN photobooth_designs d ON d.id = a.design_id
		WHERE a.id = $1 AND d.id = $2 AND d.owner_email = $3 AND d.expires_at > $4`, n, id, owner, s.now()).Scan(&mime, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, errDesignNotFound
	}
	return mime, data, err
}

// SetDesignPreview stores the thumbnail the editor drew (a JPEG).
func (s *Service) SetDesignPreview(ctx context.Context, owner string, id int64, jpeg []byte) error {
	if len(jpeg) > MaxDesignPreviewBytes {
		return invalid("preview too large")
	}
	if _, format, err := image.DecodeConfig(bytes.NewReader(jpeg)); err != nil || format != "jpeg" {
		return invalid("the preview must be a JPEG")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE photobooth_designs SET preview_jpeg = $3 WHERE id = $1 AND owner_email = $2
		AND expires_at > $4`, id, owner, jpeg, s.now())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errDesignNotFound
	}
	return nil
}

// DesignPreview returns the thumbnail of one of the user's designs.
func (s *Service) DesignPreview(ctx context.Context, owner string, id int64) ([]byte, error) {
	var jpeg []byte
	err := s.db.QueryRowContext(ctx, `SELECT preview_jpeg FROM photobooth_designs WHERE id = $1 AND owner_email = $2
		AND expires_at > $3 AND preview_jpeg IS NOT NULL`, id, owner, s.now()).Scan(&jpeg)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errDesignNotFound
	}
	return jpeg, err
}

// ---- Booths ---------------------------------------------------------------------------------------------

// BoothDesign is what a booth downloads for a code: the document and the list of its pictures.
type BoothDesign struct {
	Code       string         `json:"code"`
	Name       string         `json:"name"`
	Revision   int            `json:"revision"`
	PhotoCount int            `json:"photo_count"`
	UpdatedAt  time.Time      `json:"updated_at"`
	Document   DesignDocument `json:"document"`
	Assets     []DesignAsset  `json:"assets"`
}

// BoothDesignByCode returns the design a code names, checked for the booth, and counts the use.
func (s *Service) BoothDesignByCode(ctx context.Context, rawCode string) (BoothDesign, error) {
	code, ok := NormalizeDesignCode(rawCode)
	if !ok {
		return BoothDesign{}, invalid("a design code has 6 letters and digits")
	}
	d, err := scanDesign(s.db.QueryRowContext(ctx, `SELECT `+designColumns+` FROM photobooth_designs
		WHERE code = $1 AND expires_at > $2`, code, s.now()))
	if err != nil {
		if errors.Is(err, errDesignNotFound) {
			return BoothDesign{}, &Error{Status: 404, Message: "no design has this code (or it has expired)"}
		}
		return BoothDesign{}, err
	}
	if err := d.Document.boothReady(); err != nil {
		return BoothDesign{}, err
	}
	assets, err := s.designAssets(ctx, s.db, d.ID)
	if err != nil {
		return BoothDesign{}, err
	}
	// Only the pictures the sheet draws travel to the booth.
	used := d.Document.usedAssets()
	sent := []DesignAsset{}
	for _, a := range assets {
		if used[a.ID] {
			sent = append(sent, a)
		}
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE photobooth_designs SET applied_count = applied_count + 1,
		last_applied_at = $2 WHERE id = $1`, d.ID, s.now()); err != nil {
		return BoothDesign{}, err
	}
	return BoothDesign{Code: d.Code, Name: d.Name, Revision: d.Revision, PhotoCount: d.PhotoCount, UpdatedAt: d.UpdatedAt,
		Document: d.Document, Assets: sent}, nil
}

// BoothDesignAsset returns a picture of the design a code names.
func (s *Service) BoothDesignAsset(ctx context.Context, rawCode, assetID string) (string, []byte, error) {
	code, ok := NormalizeDesignCode(rawCode)
	n, err := strconv.ParseInt(assetID, 10, 64)
	if !ok || err != nil {
		return "", nil, errDesignNotFound
	}
	var mime string
	var data []byte
	err = s.db.QueryRowContext(ctx, `SELECT a.mime, a.data FROM photobooth_design_assets a
		JOIN photobooth_designs d ON d.id = a.design_id WHERE a.id = $1 AND d.code = $2 AND d.expires_at > $3`,
		n, code, s.now()).Scan(&mime, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, errDesignNotFound
	}
	return mime, data, err
}

// PurgeExpiredDesigns deletes the designs past their year, with their pictures.
func (s *Service) PurgeExpiredDesigns(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM photobooth_designs WHERE expires_at <= $1`, s.now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
