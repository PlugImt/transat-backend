package photoreport

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"time"

	"github.com/gofiber/fiber/v2"
	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/plugimt/transat-backend/i18n"
	service "github.com/plugimt/transat-backend/services/photoreport"
	"github.com/plugimt/transat-backend/services/photos"
	"github.com/plugimt/transat-backend/utils"
)

// The public side of the emails' decision links: no account, the signed token is the only credential. GET shows
// the report and asks; only the POST of the page's buttons decides, so a mail scanner following links does nothing.

const (
	previewSize    = 800
	previewTimeout = 30 * time.Second
)

// WithMedia lets the email links show the reported photo, streamed from the Drive. Nil leaves them without preview.
func (h *Handler) WithMedia(m photos.MediaSource) *Handler {
	h.media = m
	return h
}

// ReviewPage handles GET /public/photo-reports/:token (?decision=approve|reject puts that button first).
func (h *Handler) ReviewPage(c *fiber.Ctx) error {
	a, err := h.svc.ResolveLink(c.Context(), c.Params("token"))
	return h.renderPage(c, a, err, "", c.Query("decision"))
}

// DecideFromEmail handles POST /public/photo-reports/:token/:decision.
func (h *Handler) DecideFromEmail(c *fiber.Ctx) error {
	var decision service.Decision
	switch c.Params("decision") {
	case "approve":
		decision = service.DecisionApprove
	case "reject":
		decision = service.DecisionReject
	default:
		return h.renderPage(c, service.LinkAccess{}, service.ErrInvalidLink, "", "")
	}
	a, err := h.svc.DecideByLink(c.Context(), c.Params("token"), decision)
	if err == nil {
		return h.renderPage(c, a, nil, "", "")
	}
	if errors.Is(err, service.ErrAlreadyDecided) {
		// Decided meanwhile, from the panel or another email: show who did.
		a, err = h.svc.ResolveLink(c.Context(), c.Params("token"))
		return h.renderPage(c, a, err, "", "")
	}
	msg := ""
	switch {
	case errors.Is(err, service.ErrInvalidLink), errors.Is(err, service.ErrLinkExpired), errors.Is(err, service.ErrNoLongerReviewer):
	case errors.Is(err, service.ErrRemovalUnavailable):
		msg = "removal_unavailable"
	default:
		utils.LogMessage(utils.LevelError, "Photo report decision from an email failed")
		utils.LogLineKeyValue(utils.LevelError, "Error", err)
		msg = "drive_error"
	}
	return h.renderPage(c, a, err, msg, "")
}

// Preview handles GET /public/photo-reports/:token/image: the reported photo, for the email and the page.
func (h *Handler) Preview(c *fiber.Ctx) error {
	a, err := h.svc.ResolveLink(c.Context(), c.Params("token"))
	if err != nil || h.media == nil || !a.Report.PhotoAvailable {
		return c.SendStatus(fiber.StatusNotFound)
	}
	ctx, cancel := context.WithTimeout(context.Background(), previewTimeout)
	m, err := h.media.Thumbnail(ctx, a.Report.PhotoID, previewSize)
	if err != nil {
		cancel()
		if !errors.Is(err, photos.ErrMediaNotFound) {
			utils.LogLineKeyValue(utils.LevelError, "Photo report preview", err)
		}
		return c.SendStatus(fiber.StatusNotFound)
	}
	c.Set(fiber.HeaderContentType, m.ContentType)
	c.Set(fiber.HeaderCacheControl, "private, max-age=3600")
	c.Set("X-Robots-Tag", "noindex")
	c.Set("Referrer-Policy", "no-referrer")
	body := &closeCancel{rc: m.Body, cancel: cancel}
	if m.Size >= 0 {
		return c.SendStream(body, int(m.Size))
	}
	return c.SendStream(body)
}

type closeCancel struct {
	rc     io.ReadCloser
	cancel context.CancelFunc
}

func (r *closeCancel) Read(p []byte) (int, error) { return r.rc.Read(p) }
func (r *closeCancel) Close() error {
	defer r.cancel()
	return r.rc.Close()
}

type pageData struct {
	Lang        string
	Title       string
	Message     string // outcome or error, empty while the report waits for a decision
	IsError     bool
	Report      *service.Report
	ReasonText  string
	Preview     string
	NoPreview   string
	Labels      map[string]string
	Pending     bool
	CanApprove  bool
	ApproveAct  string
	RejectAct   string
	RejectFirst bool
	DecidedBy   string
	Recipient   string // who the link was sent to: the decision is recorded in their name
	SubmittedAt string
	NoComment   string
	DecidedAt   string
}

func (h *Handler) renderPage(c *fiber.Ctx, a service.LinkAccess, err error, errKey, preferred string) error {
	lang := a.Language
	if lang == "" {
		lang = "fr"
	}
	loc := i18n.GetLocalizer(lang)
	t := func(id string) string {
		msg, lerr := loc.Localize(&goi18n.LocalizeConfig{MessageID: id})
		if lerr != nil {
			return id
		}
		return msg
	}

	d := pageData{Lang: lang, Title: t("photo_report_action.title"), NoPreview: t("photo_report_action.no_preview")}
	status := fiber.StatusOK
	switch {
	case errors.Is(err, service.ErrInvalidLink):
		d.Message, d.IsError, status = t("photo_report_action.invalid"), true, fiber.StatusNotFound
		return sendPage(c, status, d)
	case errors.Is(err, service.ErrLinkExpired):
		d.Message, d.IsError, status = t("photo_report_action.expired"), true, fiber.StatusGone
	case errors.Is(err, service.ErrNoLongerReviewer):
		d.Message, d.IsError, status = t("photo_report_action.not_reviewer"), true, fiber.StatusForbidden
		return sendPage(c, status, d)
	case errKey != "":
		d.Message, d.IsError, status = t("photo_report_action."+errKey), true, fiber.StatusBadGateway
		if errKey == "removal_unavailable" {
			status = fiber.StatusServiceUnavailable
		}
	case err != nil:
		utils.LogMessage(utils.LevelError, "Photo report email link failed")
		utils.LogLineKeyValue(utils.LevelError, "Error", err)
		d.Message, d.IsError, status = t("photo_report_action.error"), true, fiber.StatusInternalServerError
		return sendPage(c, status, d)
	}

	r := a.Report
	d.Report = &r
	d.ReasonText = t("photo_report_email.reason_" + r.Reason)
	d.Labels = map[string]string{
		"reason": t("photo_report_email.reason"), "comment": t("photo_report_email.comment"),
		"photo": t("photo_report_email.photo"), "event": t("photo_report_email.event"),
		"approve": t("photo_report_action.approve"), "reject": t("photo_report_action.reject"),
		"confirm_approve": t("photo_report_action.confirm_approve"), "confirm_reject": t("photo_report_action.confirm_reject"),
		"decided_by": t("photo_report_action.decided_by"), "acting_as": t("photo_report_action.acting_as"),
		"reporter": t("photo_report_email.reporter"), "submitted": t("photo_report_email.submitted"),
		"club": t("photo_report_email.club"),
	}
	d.Recipient = a.Recipient
	d.SubmittedAt = r.CreatedAt.UTC().Format("2006-01-02 15:04 UTC")
	d.NoComment = t("photo_report_email.no_comment")
	token := c.Params("token")
	// Expired links keep showing which report they were about, but neither the photo nor the buttons.
	usable := err == nil || errKey != ""
	if usable && r.PhotoAvailable && h.media != nil {
		d.Preview = "/public/photo-reports/" + token + "/image"
	}
	switch r.Status {
	case "pending":
		d.Pending = usable
		d.CanApprove = h.svc.CanRemove()
		d.ApproveAct = "/public/photo-reports/" + token + "/approve"
		d.RejectAct = "/public/photo-reports/" + token + "/reject"
		d.RejectFirst = preferred == "reject"
	case "approved", "rejected":
		if d.Message == "" {
			d.Message = t("photo_report_action." + r.Status)
		}
		if r.DecidedBy != nil {
			d.DecidedBy = *r.DecidedBy
		}
		if r.DecidedAt != nil {
			d.DecidedAt = r.DecidedAt.UTC().Format("2006-01-02 15:04 UTC")
		}
	}
	return sendPage(c, status, d)
}

func sendPage(c *fiber.Ctx, status int, d pageData) error {
	var buf bytes.Buffer
	if err := pageTemplate.Execute(&buf, d); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("error")
	}
	// The page is self-contained: inline styles, its own preview, forms posting back here. No script at all.
	c.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("X-Robots-Tag", "noindex, nofollow")
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	return c.Status(status).Send(buf.Bytes())
}

var pageTemplate = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}} · Transat</title>
<style>
body{margin:0;background:#0D0505;color:#ffe6cc;font-family:roboto,'helvetica neue',helvetica,arial,sans-serif}
main{max-width:560px;margin:0 auto;padding:32px 20px}
h1{font-size:26px;margin:0 0 20px}
.card{background:#181010;border-radius:10px;padding:20px}
.msg{padding:12px 14px;border-radius:8px;margin:0 0 16px;background:#22301f;color:#d4f5c9}
.msg.err{background:#3a1717;color:#ffcfcf}
img{display:block;width:100%;height:auto;border-radius:8px;background:#352723;margin:0 0 16px}
.nopreview{padding:40px 0;text-align:center;color:#b9a99c;background:#352723;border-radius:8px;margin:0 0 16px}
dl{margin:0 0 16px;font-size:14px;line-height:21px}
dt{color:#c5b4a8;margin-top:8px}
dd{margin:0;white-space:pre-wrap;word-break:break-word}
.actions{display:flex;flex-direction:column;gap:10px}
.actions.rev{flex-direction:column-reverse}
form{margin:0}
p.hint{margin:0 0 6px;font-size:13px;color:#b9a99c}
button{width:100%;border:0;border-radius:6px;padding:14px 16px;font-size:16px;font-weight:600;cursor:pointer}
.approve{background:#e5484d;color:#fff}
.reject{background:#ffe6cc;color:#181010}
.small{font-size:12px;color:#b9a99c}
.who{margin:0 0 14px;padding:10px 12px;border-radius:6px;background:#352723;font-size:13px}
</style>
</head>
<body><main>
<h1>📸 {{.Title}}</h1>
<div class="card">
{{if .Message}}<p class="msg{{if .IsError}} err{{end}}">{{.Message}}</p>{{end}}
{{with .Report}}
{{if $.Preview}}<img src="{{$.Preview}}" alt="{{.PhotoName}}">{{else}}<div class="nopreview">{{$.NoPreview}}</div>{{end}}
<dl>
<dt>{{index $.Labels "reason"}}</dt><dd>{{$.ReasonText}}</dd>
<dt>{{index $.Labels "comment"}}</dt><dd>{{if .Comment}}{{.Comment}}{{else}}<span class="small">{{$.NoComment}}</span>{{end}}</dd>
<dt>{{index $.Labels "reporter"}}</dt><dd>{{.Reporter.Name}}{{with .Reporter.Email}}<br><span class="small">{{.}}</span>{{end}}{{if or .Reporter.Formation .Reporter.GraduationYear}}<br><span class="small">{{.Reporter.Formation}}{{with .Reporter.GraduationYear}} · {{.}}{{end}}</span>{{end}}</dd>
<dt>{{index $.Labels "submitted"}}</dt><dd>{{$.SubmittedAt}} <span class="small">(#{{.ID}})</span></dd>
<dt>{{index $.Labels "photo"}}</dt><dd>{{.PhotoName}}</dd>
{{if .AlbumTitle}}<dt>{{index $.Labels "event"}}</dt><dd>{{.AlbumTitle}}</dd>{{end}}
{{if .ClubName}}<dt>{{index $.Labels "club"}}</dt><dd>{{.ClubName}}</dd>{{end}}
</dl>
{{if $.Pending}}
<p class="who">{{index $.Labels "acting_as"}} <strong>{{$.Recipient}}</strong></p>
<div class="actions{{if $.RejectFirst}} rev{{end}}">
{{if $.CanApprove}}<form method="post" action="{{$.ApproveAct}}"><p class="hint">{{index $.Labels "confirm_approve"}}</p><button class="approve" type="submit">{{index $.Labels "approve"}}</button></form>{{end}}
<form method="post" action="{{$.RejectAct}}"><p class="hint">{{index $.Labels "confirm_reject"}}</p><button class="reject" type="submit">{{index $.Labels "reject"}}</button></form>
</div>
{{end}}
{{if $.DecidedBy}}<p class="small">{{index $.Labels "decided_by"}} {{$.DecidedBy}}{{if $.DecidedAt}} · {{$.DecidedAt}}{{end}}</p>{{end}}
{{end}}
</div>
</main></body>
</html>`))
