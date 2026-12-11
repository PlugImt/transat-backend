package photobooth

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lib/pq"
)

// Events prepared on photobooth.transat.dev: a folder of collages (every collage is in one, at most
// MaxEventDesigns) with the event's name, date, print limit and whether its pictures wait for an approval. The
// event's code is the only code the author sees: a booth brings the event in with it, gets every collage of the
// event, and keeps them in step when it refreshes the event. The admin panel sees and edits them like its own.

const (
	// MaxEventDesigns is what a booth can hold: its custom layout slots.
	MaxEventDesigns    = 6
	maxEventsPerAuthor = 50
)

var errEventNotFound = &Error{Status: 404, Message: "event not found"}

// StudioEventInput is what the studio edits of an event; the other settings keep the booth's defaults, or what
// the admin panel set.
type StudioEventInput struct {
	Name                string `json:"name"`
	Date                string `json:"date"`
	PhotoAspect         string `json:"photo_aspect"`
	MaxPrintsPerSession int    `json:"max_prints_per_session"`
	ApprovalRequired    *bool  `json:"approval_required"`
}

func (in StudioEventInput) over(base EventSettings) EventSettings {
	base.Name, base.Date = in.Name, in.Date
	if in.PhotoAspect != "" {
		base.PhotoAspect = in.PhotoAspect
	}
	if in.MaxPrintsPerSession != 0 {
		base.MaxPrintsPerSession = in.MaxPrintsPerSession
	}
	if in.ApprovalRequired != nil {
		base.ApprovalRequired = *in.ApprovalRequired
	}
	return base
}

// StudioEvents lists the author's events, the soonest date last.
func (s *Service) StudioEvents(ctx context.Context, owner string) ([]BoothEvent, error) {
	return s.listEvents(ctx, `WHERE source = 'studio' AND created_by = $1 ORDER BY event_date DESC, id DESC`, owner)
}

// StudioEvent returns one of the author's events.
func (s *Service) StudioEvent(ctx context.Context, owner string, id int64) (BoothEvent, error) {
	list, err := s.listEvents(ctx, `WHERE source = 'studio' AND created_by = $1 AND id = $2`, owner, id)
	if err != nil {
		return BoothEvent{}, err
	}
	if len(list) == 0 {
		return BoothEvent{}, errEventNotFound
	}
	return list[0], nil
}

// CreateStudioEvent files a new event for [owner], with a fresh code.
func (s *Service) CreateStudioEvent(ctx context.Context, owner string, in StudioEventInput) (BoothEvent, error) {
	if owner == "" {
		return BoothEvent{}, &Error{Status: 401, Message: "log in first"}
	}
	settings := in.over(DefaultEventSettings())
	if err := s.validateSettings(ctx, &settings, EventSourceStudio); err != nil {
		return BoothEvent{}, err
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM photobooth_events WHERE source = 'studio' AND created_by = $1`,
		owner).Scan(&count); err != nil {
		return BoothEvent{}, err
	}
	if count >= maxEventsPerAuthor {
		return BoothEvent{}, conflict("you already have %d events: delete some first", maxEventsPerAuthor)
	}
	for range 10 {
		code, err := newDesignCode()
		if err != nil {
			return BoothEvent{}, err
		}
		var id int64
		err = s.db.QueryRowContext(ctx, `INSERT INTO photobooth_events (name, event_date, photo_aspect, countdown_seconds,
			max_prints_per_session, allow_retakes, digital_share, attract_slideshow, mirror_live_preview, approval_required,
			created_by, source, code) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'studio', $12)
			ON CONFLICT (code) DO NOTHING RETURNING id`,
			settings.Name, settings.Date, settings.PhotoAspect, settings.CountdownSeconds, settings.MaxPrintsPerSession,
			settings.AllowRetakes, settings.DigitalShare, settings.AttractSlideshow, settings.MirrorLivePreview,
			settings.ApprovalRequired, owner, code).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue // that code is taken: draw another
		}
		if err != nil {
			return BoothEvent{}, err
		}
		return s.StudioEvent(ctx, owner, id)
	}
	return BoothEvent{}, errors.New("no free event code after 10 draws")
}

// UpdateStudioEvent changes what the studio edits of one of the author's events.
func (s *Service) UpdateStudioEvent(ctx context.Context, owner string, id int64, in StudioEventInput) (BoothEvent, error) {
	current, err := s.StudioEvent(ctx, owner, id)
	if err != nil {
		return BoothEvent{}, err
	}
	settings := in.over(current.EventSettings)
	if err := s.validateSettings(ctx, &settings, EventSourceStudio); err != nil {
		return BoothEvent{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BoothEvent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := updateSettings(ctx, tx, id, settings); err != nil {
		return BoothEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return BoothEvent{}, err
	}
	return s.StudioEvent(ctx, owner, id)
}

// DeleteStudioEvent removes one of the author's events and its collages (the studio asks first). The booths keep
// their copy.
func (s *Service) DeleteStudioEvent(ctx context.Context, owner string, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM photobooth_events WHERE id = $1 AND source = 'studio' AND created_by = $2`,
		id, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errEventNotFound
	}
	return nil
}

// requireEventRoom accepts one of the author's studio events that can still take a collage.
func (s *Service) requireEventRoom(ctx context.Context, owner string, eventID int64) error {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM photobooth_designs d WHERE d.event_id = e.id
		AND d.expires_at > $3) FROM photobooth_events e WHERE e.id = $1 AND e.source = 'studio' AND e.created_by = $2`,
		eventID, owner, s.now()).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return errEventNotFound
	}
	if err != nil {
		return err
	}
	if count >= MaxEventDesigns {
		return conflict("an event holds at most %d collages", MaxEventDesigns)
	}
	return nil
}

// SetDesignEvent moves one of the author's designs into another of their events, which must have room left. A
// collage never leaves events altogether.
func (s *Service) SetDesignEvent(ctx context.Context, owner string, designID, eventID int64) (Design, error) {
	if eventID <= 0 {
		return Design{}, invalid("a collage always belongs to an event")
	}
	d, err := s.Design(ctx, owner, designID)
	if err != nil {
		return Design{}, err
	}
	if d.EventID == eventID {
		return d, nil
	}
	if err := s.requireEventRoom(ctx, owner, eventID); err != nil {
		return Design{}, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE photobooth_designs SET event_id = $3 WHERE id = $1 AND owner_email = $2`,
		designID, owner, eventID); err != nil {
		return Design{}, err
	}
	if err := s.touchEvents(ctx, eventID, d.EventID); err != nil {
		return Design{}, err
	}
	return s.Design(ctx, owner, designID)
}

// touchEvents dates a change of the events' collages: the booths notice it through the events' dates.
func (s *Service) touchEvents(ctx context.Context, ids ...int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE photobooth_events SET updated_at = now() WHERE id = ANY($1)`, pq.Array(ids))
	return err
}

// BoothEventByCode returns the studio event a code names, with its collages, for a booth to bring it in or
// bring its copy up to date.
func (s *Service) BoothEventByCode(ctx context.Context, rawCode string) (BoothEvent, error) {
	code, ok := NormalizeDesignCode(rawCode)
	if !ok {
		return BoothEvent{}, invalid("an event code has 6 letters and digits")
	}
	list, err := s.listEvents(ctx, `WHERE source = 'studio' AND code = $1`, code)
	if err != nil {
		return BoothEvent{}, err
	}
	if len(list) == 0 {
		return BoothEvent{}, &Error{Status: 404, Message: "no event has this code"}
	}
	return list[0], nil
}

// attachEventDesigns fills the collages of the studio events of [out].
func (s *Service) attachEventDesigns(ctx context.Context, out []BoothEvent, index map[int64]int, ids []int64) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+designColumns+` FROM photobooth_designs
		WHERE event_id = ANY($1) AND expires_at > $2 ORDER BY event_id, created_at, id`, pq.Array(ids), s.now())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDesign(rows)
		if err != nil {
			return err
		}
		e := &out[index[d.EventID]]
		e.Designs = append(e.Designs, EventDesign{ID: d.ID, Code: d.Code, Name: d.Name, Revision: d.Revision,
			PhotoCount: d.PhotoCount, HasPreview: d.HasPreview, UpdatedAt: d.UpdatedAt})
	}
	return rows.Err()
}

// EventDesignPreview returns the thumbnail of a collage of an event, for the admin panel.
func (s *Service) EventDesignPreview(ctx context.Context, eventID, designID int64) ([]byte, error) {
	var jpeg []byte
	err := s.db.QueryRowContext(ctx, `SELECT preview_jpeg FROM photobooth_designs WHERE id = $1 AND event_id = $2
		AND preview_jpeg IS NOT NULL`, designID, eventID).Scan(&jpeg)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errDesignNotFound
	}
	return jpeg, err
}

// eventPublishesDirectly tells whether the pictures of an event skip the approval (an unknown event: no).
func (s *Service) eventPublishesDirectly(ctx context.Context, eventID int64) (bool, error) {
	if eventID <= 0 {
		return false, nil
	}
	var required bool
	err := s.db.QueryRowContext(ctx, `SELECT approval_required FROM photobooth_events WHERE id = $1`, eventID).Scan(&required)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return !required, err
}
