package photoreport

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// tokenOf returns the link token of one recipient's email, as the email carries it.
func tokenOf(t *testing.T, f *fx, to string) string {
	t.Helper()
	for _, s := range f.m.sent {
		if s.to == to {
			if s.data.ReviewURL == "" {
				t.Fatalf("%s: no review link", to)
			}
			return s.data.ReviewURL[strings.LastIndex(s.data.ReviewURL, "/")+1:]
		}
	}
	t.Fatalf("no email to %s", to)
	return ""
}

func TestEmailsCarryPersonalDecisionLinks(t *testing.T) {
	f, _ := standard(t)
	ctx := context.Background()
	f.svc.SetLinks("https://api.example.test/", "secret")
	remover := &fakeRemover{}
	f.svc.SetRemover(remover)
	r, err := f.submit("reporter@x.test", photoID, ReasonInappropriate, "")
	if err != nil {
		t.Fatal(err)
	}
	f.deliver()

	d := f.m.sent[0].data
	base := "https://api.example.test/public/photo-reports/"
	if !strings.HasPrefix(d.ReviewURL, base) || d.PreviewURL != d.ReviewURL+"/image" ||
		d.ApproveURL != d.ReviewURL+"?decision=approve" || d.RejectURL != d.ReviewURL+"?decision=reject" {
		t.Fatalf("links: %+v", d)
	}
	if strings.Contains(d.ReviewURL, "@") {
		t.Fatalf("the recipient's address must not be in the link: %s", d.ReviewURL)
	}

	owner, admin := tokenOf(t, f, "owner@x.test"), tokenOf(t, f, "admin1@x.test")
	if owner == admin {
		t.Fatal("each recipient gets a link of their own")
	}
	a, err := f.svc.ResolveLink(ctx, admin)
	if err != nil || a.Recipient != "admin1@x.test" || a.Report.ID != r.ID {
		t.Fatalf("resolve: %+v %v", a, err)
	}
	for _, bad := range []string{"", "x", admin + "x", strings.Replace(admin, ".", ".A", 1), "999." + strings.SplitN(admin, ".", 2)[1]} {
		if _, err := f.svc.ResolveLink(ctx, bad); !errors.Is(err, ErrInvalidLink) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// Another secret: every earlier link is void.
	other := NewService(f.db, f.m, "")
	other.SetLinks("https://api.example.test", "other")
	if _, err := other.ResolveLink(ctx, admin); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("other secret: %v", err)
	}

	got, err := f.svc.DecideByLink(ctx, admin, DecisionApprove)
	if err != nil || got.Report.Status != "approved" || *got.Report.DecidedBy != "admin1@x.test" || got.Report.DecisionNote != LinkNote {
		t.Fatalf("decide: %+v %v", got.Report, err)
	}
	if len(remover.trashed) != 1 || !f.deleted(photoID) {
		t.Fatal("the photo should be deleted")
	}
	if _, err := f.svc.DecideByLink(ctx, owner, DecisionReject); !errors.Is(err, ErrAlreadyDecided) {
		t.Fatalf("second decision: %v", err)
	}
	// The link still opens, to show what was decided.
	if a, err := f.svc.ResolveLink(ctx, owner); err != nil || a.Report.Status != "approved" {
		t.Fatalf("after the decision: %+v %v", a.Report, err)
	}
}

func TestLinksStopWorkingForFormerReviewersAndOldReports(t *testing.T) {
	f, _ := standard(t)
	ctx := context.Background()
	f.svc.SetLinks("https://api.example.test", "secret")
	r, err := f.submit("reporter@x.test", photoID, ReasonPoorQuality, "")
	if err != nil {
		t.Fatal(err)
	}
	f.deliver()
	admin := tokenOf(t, f, "admin2@x.test")

	f.exec(`DELETE FROM newf_roles WHERE email = 'admin2@x.test'`)
	if _, err := f.svc.DecideByLink(ctx, admin, DecisionReject); !errors.Is(err, ErrNoLongerReviewer) {
		t.Fatalf("former admin: %v", err)
	}
	f.exec(`INSERT INTO newf_roles (email, id_roles) SELECT 'admin2@x.test', id_roles FROM roles WHERE name = 'ADMIN'`)
	f.exec(`UPDATE photo_reports SET created_at = now() - interval '31 days' WHERE id_photo_reports = $1`, r.ID)
	if _, err := f.svc.DecideByLink(ctx, admin, DecisionReject); !errors.Is(err, ErrLinkExpired) {
		t.Fatalf("old report: %v", err)
	}
	if got, _ := f.svc.Get(ctx, r.ID); got.Status != "pending" {
		t.Fatalf("status %s", got.Status)
	}
}

func TestWithoutLinksOrRemoverTheEmailSaysLess(t *testing.T) {
	f, _ := standard(t)
	if _, err := f.submit("reporter@x.test", photoID, ReasonOther, "details"); err != nil {
		t.Fatal(err)
	}
	f.deliver()
	if d := f.m.sent[0].data; d.ReviewURL != "" || d.ApproveURL != "" {
		t.Fatalf("links without SetLinks: %+v", d)
	}

	g, _ := standard(t)
	g.svc.SetLinks("https://api.example.test", "secret")
	if _, err := g.submit("reporter@x.test", photoID, ReasonOther, "details"); err != nil {
		t.Fatal(err)
	}
	g.deliver()
	if d := g.m.sent[0].data; d.RejectURL == "" || d.ApproveURL != "" {
		t.Fatalf("no remover, no approve button: %+v", d)
	}
}

func TestEmailWithLinksShowsPreviewAndButtons(t *testing.T) {
	d := EmailData{SubjectTitle: "x", ReasonCode: "other", PhotoName: "x.jpg", PhotoURL: "https://drive.example/f",
		SubmittedAt: "now", ReviewURL: "https://api.example.test/public/photo-reports/1.abc",
		PreviewURL: "https://api.example.test/public/photo-reports/1.abc/image",
		ApproveURL: "https://api.example.test/public/photo-reports/1.abc?decision=approve",
		RejectURL:  "https://api.example.test/public/photo-reports/1.abc?decision=reject"}
	for _, lang := range []string{"fr", "en", "de", "es"} {
		_, body := renderEmail(t, lang, d)
		for _, want := range []string{`src="https://api.example.test/public/photo-reports/1.abc/image"`, "decision=approve", "decision=reject"} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: missing %q", lang, want)
			}
		}
		if strings.Contains(body, "drive.example/f") || strings.Contains(body, "!!!") {
			t.Fatalf("%s: Drive link or missing translation", lang)
		}
	}
}
