package photoreport

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The emails carry links that let their recipient decide a report without signing in. Each link is signed for one
// report and one recipient, so it works only for the person it was sent to, and only while that person still
// reviews photos. Opening a link never decides anything: the page asks for a click that sends a POST, so mail
// scanners that follow every link cannot delete a photo.

// LinkTTL is how long an email's links stay valid. Older reports are decided from the admin panel.
const LinkTTL = 30 * 24 * time.Hour

// LinkNote is the decision note of a report decided from an email.
const LinkNote = "Décidé depuis le lien de l'e-mail"

var (
	ErrInvalidLink      = errors.New("invalid link")
	ErrLinkExpired      = errors.New("link expired")
	ErrNoLongerReviewer = errors.New("recipient no longer reviews photos")
)

// SetLinks enables the decision links and the photo preview of the emails. baseURL is the API's public address
// (https://api.transat.dev); secret signs the links. Either empty leaves the emails without them.
func (s *Service) SetLinks(baseURL, secret string) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" || secret == "" {
		return
	}
	// A key of its own, so a link signature can never be mistaken for any other signature made with the secret.
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("transat/photo-report-email-links/v1"))
	s.linkKey = m.Sum(nil)
	s.publicURL = baseURL
}

// LinksEnabled tells whether the emails carry decision links.
func (s *Service) LinksEnabled() bool { return s.linkKey != nil }

// linkToken is "<report id>.<signature of the report and the recipient>". The recipient's address is not in it.
func (s *Service) linkToken(reportID int64, email string) string {
	m := hmac.New(sha256.New, s.linkKey)
	_, _ = fmt.Fprintf(m, "%d\x00%s", reportID, strings.ToLower(strings.TrimSpace(email)))
	return strconv.FormatInt(reportID, 10) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:18])
}

// linkBase is the review page of one recipient's email; the preview and the decisions hang off it.
func (s *Service) linkBase(reportID int64, email string) string {
	return s.publicURL + "/public/photo-reports/" + s.linkToken(reportID, email)
}

// LinkAccess is what a valid link opens: the report and the recipient it was sent to.
type LinkAccess struct {
	Report    Report
	Recipient string
	Language  string
}

// ResolveLink checks a link token. ErrInvalidLink: no such link. ErrLinkExpired and ErrNoLongerReviewer come with
// the access filled in, so the page can still say which report it was.
func (s *Service) ResolveLink(ctx context.Context, token string) (LinkAccess, error) {
	var a LinkAccess
	if s.linkKey == nil || len(token) > 64 {
		return a, ErrInvalidLink
	}
	idPart, _, ok := strings.Cut(token, ".")
	id, err := strconv.ParseInt(idPart, 10, 64)
	if !ok || err != nil || id < 1 {
		return a, ErrInvalidLink
	}

	rows, err := s.db.QueryContext(ctx, `SELECT recipient_email, language FROM photo_report_deliveries WHERE report_id = $1`, id)
	if err != nil {
		return a, err
	}
	for rows.Next() {
		var email, lang string
		if err := rows.Scan(&email, &lang); err != nil {
			rows.Close()
			return a, err
		}
		if hmac.Equal([]byte(s.linkToken(id, email)), []byte(token)) {
			a.Recipient, a.Language = email, lang
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return a, err
	}
	if a.Recipient == "" {
		return a, ErrInvalidLink
	}

	if a.Report, err = s.Get(ctx, id); err != nil {
		if errors.Is(err, ErrReportNotFound) {
			return a, ErrInvalidLink
		}
		return a, err
	}
	if time.Since(a.Report.CreatedAt) > LinkTTL {
		return a, ErrLinkExpired
	}
	if still, err := s.stillReviews(ctx, a.Report, a.Recipient); err != nil {
		return a, err
	} else if !still {
		return a, ErrNoLongerReviewer
	}
	return a, nil
}

// stillReviews tells whether the recipient would still receive this report today: someone who lost the role since
// cannot act on it with an old email.
func (s *Service) stillReviews(ctx context.Context, r Report, email string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var club sql.NullInt64
	if r.ClubID != nil {
		club = sql.NullInt64{Int64: *r.ClubID, Valid: true}
	}
	recipients, err := resolveRecipients(ctx, tx, club, r.ClubName)
	if err != nil {
		return false, err
	}
	for _, rc := range recipients {
		if strings.EqualFold(rc.email, email) {
			return true, nil
		}
	}
	return false, nil
}

// DecideByLink decides the report of a link, in the name of the recipient it was sent to.
func (s *Service) DecideByLink(ctx context.Context, token string, decision Decision) (LinkAccess, error) {
	a, err := s.ResolveLink(ctx, token)
	if err != nil {
		return a, err
	}
	r, err := s.Decide(ctx, a.Report.ID, decision, LinkNote, a.Recipient)
	if err != nil {
		return a, err
	}
	a.Report = r
	return a, nil
}
