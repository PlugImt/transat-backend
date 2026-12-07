package photoreport_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	reportHandler "github.com/plugimt/transat-backend/handlers/photoreport"
	"github.com/plugimt/transat-backend/middlewares"
	"github.com/plugimt/transat-backend/models"
	"github.com/plugimt/transat-backend/routes"
	service "github.com/plugimt/transat-backend/services/photoreport"
	"github.com/plugimt/transat-backend/services/photos"
)

type linkMailer struct {
	mu   sync.Mutex
	data map[string]service.EmailData
}

func (m *linkMailer) SendEmail(mail models.Email, d interface{}) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[mail.Recipient] = d.(service.EmailData)
	return nil
}

type trash struct{ ids []string }

func (t *trash) Trash(_ context.Context, id string) error { t.ids = append(t.ids, id); return nil }

type media struct{}

func (media) Thumbnail(_ context.Context, id string, _ int) (photos.Media, error) {
	return photos.Media{Body: io.NopCloser(strings.NewReader("JPEG:" + id)), ContentType: "image/jpeg", Size: -1}, nil
}
func (media) Original(context.Context, string) (photos.Media, error) {
	return photos.Media{}, photos.ErrMediaNotFound
}

func TestEmailLinksDecideWithoutAnAccount(t *testing.T) {
	a := newAPI(t)
	m := &linkMailer{data: map[string]service.EmailData{}}
	svc := service.NewService(a.db, m, "")
	svc.SetLinks("https://api.example.test", "link-secret")
	removed := &trash{}
	svc.SetRemover(removed)
	// The production middleware chain: the page's form posts an empty body.
	app := fiber.New()
	app.Use(middlewares.SecurityHeadersMiddleware(), middlewares.ValidationMiddleware(),
		middlewares.SQLInjectionProtectionMiddleware(), middlewares.XSSProtectionMiddleware())
	routes.SetupPhotosRoutes(app, a.db, nil, nil, reportHandler.NewHandler(svc).WithMedia(media{}))
	a.app = app

	if r := a.report("student@x.test", "inappropriate", "<b>hey</b>"); r.status != http.StatusCreated {
		t.Fatalf("report: %d %s", r.status, r.body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		d, ok := m.data["admin@x.test"]
		m.mu.Unlock()
		if ok {
			path := strings.TrimPrefix(d.ReviewURL, "https://api.example.test")
			testLinks(t, a, path, removed)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no email")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func testLinks(t *testing.T, a *api, path string, removed *trash) {
	send := func(method, p string) reply {
		req := httptest.NewRequest(method, p, nil)
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		res, err := a.app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return reply{res.StatusCode, res.Header, string(raw)}
	}

	page := send(http.MethodGet, path+"?decision=approve")
	if page.status != http.StatusOK || !strings.Contains(page.body, `action="`+path+`/approve"`) ||
		!strings.Contains(page.body, `src="`+path+`/image"`) || strings.Contains(page.body, "<b>hey") {
		t.Fatalf("page: %d %s", page.status, page.body)
	}
	// The page tells who asked, why, and in whose name the decision will be recorded.
	for _, want := range []string{"student", "student@x.test", "&lt;b&gt;hey&lt;/b&gt;", "Contenu inapproprié", "Vous agissez en tant que", "admin@x.test"} {
		if !strings.Contains(page.body, want) {
			t.Fatalf("page misses %q", want)
		}
	}
	if csp := page.header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("csp %q", csp)
	}
	if len(removed.ids) != 0 {
		t.Fatal("opening the link must not decide anything")
	}
	if img := send(http.MethodGet, path+"/image"); img.status != http.StatusOK || img.body != "JPEG:"+photoID {
		t.Fatalf("image: %d %s", img.status, img.body)
	}
	if bad := send(http.MethodGet, path+"0"); bad.status != http.StatusNotFound {
		t.Fatalf("forged link: %d", bad.status)
	}
	if bad := send(http.MethodPost, path+"0/approve"); bad.status != http.StatusNotFound || len(removed.ids) != 0 {
		t.Fatalf("forged decision: %d", bad.status)
	}

	done := send(http.MethodPost, path+"/approve")
	if done.status != http.StatusOK || !strings.Contains(done.body, "la photo a été supprimée") || strings.Contains(done.body, "<form") {
		t.Fatalf("approve: %d %s", done.status, done.body)
	}
	if len(removed.ids) != 1 || removed.ids[0] != photoID {
		t.Fatalf("trashed %v", removed.ids)
	}
	again := send(http.MethodPost, path+"/reject")
	if again.status != http.StatusOK || !strings.Contains(again.body, "admin@x.test") || len(removed.ids) != 1 {
		t.Fatalf("second decision: %d %s", again.status, again.body)
	}
	if img := send(http.MethodGet, path+"/image"); img.status != http.StatusNotFound {
		t.Fatalf("deleted photo still served: %d", img.status)
	}
}
