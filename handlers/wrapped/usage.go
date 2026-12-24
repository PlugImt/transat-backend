package wrapped

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/plugimt/transat-backend/utils"
)

// Usage is the time spent in the app: an estimate, from the first to the last request of each opening.
type Usage struct {
	Seconds int `json:"seconds"`
	Opens   int `json:"opens"`
	// Days the app was opened; for the campus, People who opened it.
	Days   int `json:"days,omitempty"`
	People int `json:"people,omitempty"`
	Streak int `json:"streak,omitempty"`
	// Moment is when the app is opened the most: morning, noon, afternoon, evening or night.
	Moment string `json:"moment"`
	// The day it was used the longest.
	TopDay        string `json:"top_day,omitempty"`
	TopDaySeconds int    `json:"top_day_seconds,omitempty"`
	// Top is the share of people who used it at least as long; 0 when it means nothing.
	Top int `json:"top"`
	// Versus is absent when there is nothing to compare with.
	Versus *Versus `json:"versus,omitempty"`
}

// Versus compares the same months of two years: days for a person, people for the campus. Never the time spent:
// apps report to the server every five minutes only since October 2026, which makes later years look longer.
type Versus struct {
	Now    int `json:"now"`
	Before int `json:"before"`
}

const (
	day = 24 * time.Hour
	// Two years are compared on at least this much.
	comparable = 60 * day
	// An open app shows up every five minutes: past this, it was closed.
	closed = "7 minutes"
)

// countUsage works out the days from one date to another, the second one left out. Washing machines are watched from
// the background, and a widget never says who it is: neither counts as an opening. Times are kept in Paris time.
const countUsage = `WITH r AS (
		SELECT user_email, id, request_received AS at, endpoint = '/newf/me' OR endpoint LIKE '/devices/%' OR endpoint LIKE '/auth/%' AS opening,
			lag(request_received) OVER (PARTITION BY user_email ORDER BY request_received, id) AS before
		FROM request_statistics
		WHERE user_email IS NOT NULL AND request_received >= $1::date - 1 AND request_received < $2::date + 1
			AND endpoint NOT LIKE '/washingmachines%' AND endpoint NOT LIKE '/admin%' AND endpoint NOT LIKE '/statistics%'
	), numbered AS (
		SELECT *, count(*) FILTER (WHERE before IS NULL OR at - before > interval '` + closed + `') OVER (PARTITION BY user_email ORDER BY at, id) AS n FROM r
	), openings AS (
		SELECT user_email, min(at) AS start, LEAST(extract(epoch FROM max(at) - min(at)), 3 * 3600) AS seconds FROM numbered GROUP BY user_email, n HAVING bool_or(opening)
	)
	INSERT INTO app_usage (email, day, seconds, hours)
	SELECT user_email, start::date, sum(GREATEST(seconds, 20))::int, array_agg(extract(hour FROM start)::smallint ORDER BY start)
	FROM openings WHERE start >= $1::date AND start < $2::date GROUP BY user_email, start::date
	ON CONFLICT (email, day) DO UPDATE SET seconds = EXCLUDED.seconds, hours = EXCLUDED.hours`

// CountUsage brings app_usage up to date: everything the first time, a month at a time, then the last days.
func CountUsage(ctx context.Context, db *sql.DB, now time.Time) error {
	var from sql.NullTime
	if err := db.QueryRowContext(ctx, `SELECT COALESCE((SELECT max(day) - 1 FROM app_usage), (SELECT min(request_received)::date FROM request_statistics))`).Scan(&from); err != nil || !from.Valid {
		return err
	}
	const format = "2006-01-02"
	n := now.In(utils.ParisLocation)
	end := time.Date(n.Year(), n.Month(), n.Day()+1, 0, 0, 0, 0, time.UTC)
	for d := from.Time; d.Before(end); d = d.AddDate(0, 1, 0) {
		to := d.AddDate(0, 1, 0)
		if to.After(end) {
			to = end
		}
		if _, err := db.ExecContext(ctx, countUsage, d.Format(format), to.Format(format)); err != nil {
			return fmt.Errorf("usage from %s: %w", d.Format(format), err)
		}
	}
	return nil
}

const (
	usageDays = `u.day >= ($1::timestamptz AT TIME ZONE 'Europe/Paris')::date AND u.day < ($2::timestamptz AT TIME ZONE 'Europe/Paris')::date`
	moment    = `SELECT CASE WHEN h BETWEEN 5 AND 10 THEN 'morning' WHEN h BETWEEN 11 AND 13 THEN 'noon' WHEN h BETWEEN 14 AND 17 THEN 'afternoon' WHEN h BETWEEN 18 AND 22 THEN 'evening' ELSE 'night' END AS m
		FROM app_usage u, unnest(u.hours) h WHERE ` + usageDays
)

func (r *reader) usage(who string) *Usage {
	var u Usage
	r.scan(`SELECT COALESCE(sum(u.seconds), 0), COALESCE(sum(cardinality(u.hours)), 0), count(*) FROM app_usage u WHERE u.email = $3 AND `+usageDays, []any{who}, &u.Seconds, &u.Opens, &u.Days)
	if u.Days == 0 {
		return nil
	}
	r.scan(moment+` AND u.email = $3 GROUP BY m ORDER BY count(*) DESC, m LIMIT 1`, []any{who}, &u.Moment)
	r.scan(`SELECT to_char(u.day, 'YYYY-MM-DD'), u.seconds FROM app_usage u WHERE u.email = $3 AND `+usageDays+` ORDER BY u.seconds DESC, u.day LIMIT 1`, []any{who}, &u.TopDay, &u.TopDaySeconds)
	// Days in a row share the same day once their rank is taken off.
	r.scan(`SELECT count(*) AS n FROM (SELECT u.day - row_number() OVER (ORDER BY u.day)::int AS island FROM app_usage u WHERE u.email = $3 AND `+usageDays+`) x GROUP BY island ORDER BY n DESC LIMIT 1`, []any{who}, &u.Streak)
	return &u
}

func (r *reader) campusUsage() *Usage {
	var u Usage
	r.scan(`SELECT COALESCE(sum(u.seconds), 0), COALESCE(sum(cardinality(u.hours)), 0), count(DISTINCT u.email) FROM app_usage u WHERE `+usageDays, nil, &u.Seconds, &u.Opens, &u.People)
	if u.People == 0 {
		return nil
	}
	r.scan(moment+` GROUP BY m ORDER BY count(*) DESC, m LIMIT 1`, nil, &u.Moment)
	r.scan(`SELECT to_char(u.day, 'YYYY-MM-DD'), sum(u.seconds) FROM app_usage u WHERE `+usageDays+` GROUP BY u.day ORDER BY sum(u.seconds) DESC, u.day LIMIT 1`, nil, &u.TopDay, &u.TopDaySeconds)
	return &u
}

// versus counts something of app_usage over the months both years have on record.
func (h *Handler) versus(ctx context.Context, e, before Edition, what string, args ...any) (*Versus, error) {
	var first sql.NullTime
	if err := h.db.QueryRowContext(ctx, `SELECT min(day) FROM app_usage`).Scan(&first); err != nil || !first.Valid {
		return nil, err
	}
	from := before.Start
	if f := first.Time; f.After(from) {
		from = time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, utils.ParisLocation)
	}
	if before.End.Sub(from) < comparable {
		return nil, nil
	}
	var v Versus
	then := &reader{ctx: ctx, db: h.db, from: from, to: before.End}
	then.count(&v.Before, what, args...)
	now := &reader{ctx: ctx, db: h.db, from: from.AddDate(1, 0, 0), to: before.End.AddDate(1, 0, 0), err: then.err}
	now.count(&v.Now, what, args...)
	if now.err != nil || v.Before == 0 {
		return nil, now.err
	}
	return &v, nil
}
