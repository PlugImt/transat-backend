package tickets

import (
	"context"
	"fmt"
	"time"

	"github.com/lib/pq"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	appI18n "github.com/plugimt/transat-backend/i18n"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/services"
	"github.com/plugimt/transat-backend/services/push"
)

// AnnounceOpenings tells the people interested in an event that its tickets are available, once. Called every minute.
func (h *Handler) AnnounceOpenings(ctx context.Context) error {
	now := h.now()
	// Marked before sending, so that two servers never send twice.
	rows, err := h.db.QueryContext(ctx, `
		UPDATE event_ticketing t SET opening_notified_at = $1 FROM events e
		WHERE e.id_events = t.id_events AND t.enabled AND t.opening_notified_at IS NULL AND (t.opens_at IS NULL OR t.opens_at <= $1)
			AND (t.closes_at IS NULL OR t.closes_at > $1) AND COALESCE(e.end_date, e.start_date) AT TIME ZONE 'UTC' > $1
		RETURNING e.id_events, e.name, COALESCE(e.end_date, e.start_date) AT TIME ZONE 'UTC'`, now)
	if err != nil {
		return err
	}
	type opening struct {
		id   int
		name string
		end  time.Time
	}
	var list []opening
	for rows.Next() {
		var o opening
		if err := rows.Scan(&o.id, &o.name, &o.end); err != nil {
			rows.Close()
			return err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var failed error
	for _, o := range list {
		if err := h.tellOpening(ctx, o.id, o.name, o.end, now); err != nil {
			// The next minute tries again.
			_, _ = h.db.ExecContext(ctx, `UPDATE event_ticketing SET opening_notified_at = NULL WHERE id_events = $1`, o.id)
			failed = err
		}
	}
	return failed
}

func (h *Handler) tellOpening(ctx context.Context, event int, name string, end, now time.Time) error {
	var emails []string
	if err := h.db.QueryRowContext(ctx, `
		SELECT COALESCE(array_agg(DISTINCT a.email), '{}') FROM events_attendents a JOIN events e ON e.id_events = a.id_events
		WHERE a.id_events = $1 AND a.email <> e.creator
			AND NOT EXISTS (SELECT 1 FROM event_tickets t WHERE t.id_events = a.id_events AND t.email = a.email)`, event).Scan(pq.Array(&emails)); err != nil {
		return err
	}
	if h.announce == nil || len(emails) == 0 {
		return nil
	}
	// No category: they said they were interested, and places go fast.
	_, err := h.announce.Announce(ctx, services.Announcement{
		Kind:      "event_tickets_open",
		DedupeKey: fmt.Sprintf("event_tickets_open:%d:%d", event, now.Unix()/60),
		Audience:  push.Audience{NotificationAudience: models.NotificationAudience{Type: models.AudienceUsers, Emails: emails}},
		Compose: func(_ string, l *i18n.Localizer) (string, string) {
			return name, appI18n.Localize(l, "ticket_notification.open", "Tickets are available!", nil)
		},
		Navigation: models.EventNavigation(event),
		ExpiresAt:  end,
	})
	return err
}
