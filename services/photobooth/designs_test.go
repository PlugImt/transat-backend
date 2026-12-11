package photobooth

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"strings"
	"testing"
	"time"
)

func designJSON(t *testing.T, d DesignDocument) []byte {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func photoLayer(id string, shot int, x, y float64) DesignLayer {
	return DesignLayer{ID: id, Kind: DesignLayerPhoto, X: x, Y: y, W: 500, H: 400, Shot: shot, Opacity: 1}
}

func twoPhotos() DesignDocument {
	return DesignDocument{Width: 1800, Height: 1200, Background: DesignBackground{Color: "#112233"},
		Layers: []DesignLayer{photoLayer("p1", 1, 50, 50), photoLayer("p2", 2, 700, 50)}}
}

func jpegOf(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 30, 20)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// studioEvent files an event for [owner], where its collages go.
func studioEvent(t *testing.T, svc *Service, owner string) int64 {
	t.Helper()
	e, err := svc.CreateStudioEvent(context.Background(), owner, StudioEventInput{Name: "Gala", Date: "2026-11-20"})
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

func TestDesignLifecycle(t *testing.T) {
	svc, _ := setup(t)
	ctx := context.Background()
	const alice, bob = "alice@imt-atlantique.net", "bob@imt-atlantique.net"

	d, err := svc.CreateDesign(ctx, alice, "  Soirée   Gala ", "GRID_2X2", designJSON(t, twoPhotos()), studioEvent(t, svc, alice))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := NormalizeDesignCode(d.Code); !ok || d.Name != "Soirée Gala" || d.PhotoCount != 2 || d.Revision != 1 {
		t.Fatalf("created %+v", d.DesignSummary)
	}
	if got := d.ExpiresAt.Sub(d.CreatedAt); got != DesignLifetime {
		t.Fatalf("lifetime %v", got)
	}

	// Pictures belong to the design; a layer may only draw one of them.
	asset, err := svc.AddDesignAsset(ctx, alice, d.ID, pngOf(t, 40, 30))
	if err != nil || asset.Mime != "image/png" || asset.Width != 40 {
		t.Fatalf("asset %+v %v", asset, err)
	}
	if _, err := svc.AddDesignAsset(ctx, alice, d.ID, []byte("GIF89a....")); status(err) != 400 {
		t.Fatalf("a GIF must be refused: %v", err)
	}
	if _, err := svc.AddDesignAsset(ctx, bob, d.ID, pngOf(t, 4, 4)); status(err) != 404 {
		t.Fatalf("another user's design: %v", err)
	}
	doc := twoPhotos()
	doc.Background.Asset = asset.ID
	doc.Layers = append(doc.Layers,
		DesignLayer{ID: "img", Kind: DesignLayerImage, X: 0, Y: 0, W: 1800, H: 1200, Asset: asset.ID, Opacity: 0.5},
		DesignLayer{ID: "txt", Kind: DesignLayerText, X: 100, Y: 1000, W: 600, H: 120, Opacity: 1,
			Text: &DesignText{Content: "Gala 2026", Font: "Poppins", Color: "#FFFFFF", Size: 90}})
	updated, err := svc.UpdateDesign(ctx, alice, d.ID, "Gala", designJSON(t, doc), d.Revision)
	if err != nil || updated.Revision != 2 || len(updated.Document.Layers) != 4 || updated.Document.Layers[3].Text.Align != "center" {
		t.Fatalf("updated %+v %v", updated, err)
	}
	if _, err := svc.UpdateDesign(ctx, alice, d.ID, "Gala", designJSON(t, doc), d.Revision); status(err) != 409 {
		t.Fatalf("an editor working on an old revision must be told: %v", err)
	}
	bad := doc
	bad.Layers = append([]DesignLayer(nil), doc.Layers...)
	bad.Layers[2].Asset = "999999"
	if _, err := svc.UpdateDesign(ctx, alice, d.ID, "Gala", designJSON(t, bad), 0); status(err) != 400 {
		t.Fatalf("unknown picture accepted: %v", err)
	}
	if _, err := svc.UpdateDesign(ctx, bob, d.ID, "Gala", designJSON(t, doc), 0); status(err) != 404 {
		t.Fatalf("bob edited alice's design: %v", err)
	}

	// A booth gets the document and the pictures it draws, with the code typed any way.
	typed := strings.ToLower(d.Code[:3]) + " " + d.Code[3:]
	booth, err := svc.BoothDesignByCode(ctx, typed)
	if err != nil || booth.Name != "Gala" || booth.PhotoCount != 2 || len(booth.Assets) != 1 {
		t.Fatalf("booth design %+v %v", booth, err)
	}
	if mime, data, err := svc.BoothDesignAsset(ctx, d.Code, asset.ID); err != nil || mime != "image/png" || len(data) != asset.Size {
		t.Fatalf("booth asset %s %d %v", mime, len(data), err)
	}
	if _, err := svc.BoothDesignByCode(ctx, "ZZZZZZ"); status(err) != 404 {
		t.Fatalf("unknown code: %v", err)
	}
	if _, err := svc.BoothDesignByCode(ctx, "ABC"); status(err) != 400 {
		t.Fatalf("short code: %v", err)
	}
	again, _ := svc.Design(ctx, alice, d.ID)
	if again.AppliedCount != 1 || again.LastAppliedAt == nil {
		t.Fatalf("use not counted: %+v", again.DesignSummary)
	}

	// Previews, listing, duplicating.
	if err := svc.SetDesignPreview(ctx, alice, d.ID, jpegOf(t)); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDesignPreview(ctx, alice, d.ID, pngOf(t, 4, 4)); status(err) != 400 {
		t.Fatalf("PNG preview accepted: %v", err)
	}
	dup, err := svc.DuplicateDesign(ctx, alice, d.ID)
	if err != nil || dup.Code == d.Code || dup.EventID != d.EventID || len(dup.Assets) != 1 || dup.Document.Background.Asset == asset.ID ||
		dup.Document.Layers[2].Asset != dup.Assets[0].ID {
		t.Fatalf("duplicate %+v %v", dup, err)
	}
	list, err := svc.Designs(ctx, alice)
	if err != nil || len(list) != 2 || list[0].ID != dup.ID || !list[1].HasPreview {
		t.Fatalf("list %+v %v", list, err)
	}
	if others, _ := svc.Designs(ctx, bob); len(others) != 0 {
		t.Fatalf("bob sees %+v", others)
	}

	// A year later the designs are gone, for the booths too.
	svc.now = func() time.Time { return time.Now().Add(DesignLifetime + time.Hour) }
	if _, err := svc.BoothDesignByCode(ctx, d.Code); status(err) != 404 {
		t.Fatalf("expired design still served: %v", err)
	}
	if n, err := svc.PurgeExpiredDesigns(ctx); err != nil || n != 2 {
		t.Fatalf("purged %d %v", n, err)
	}
	var assets int
	_ = svc.db.QueryRow(`SELECT count(*) FROM photobooth_design_assets`).Scan(&assets)
	if assets != 0 {
		t.Fatalf("%d pictures left", assets)
	}
}

func TestBoothNeedsPhotosNumberedWithoutGaps(t *testing.T) {
	svc, _ := setup(t)
	ctx := context.Background()
	empty := DesignDocument{Width: 1200, Height: 1800}
	d, err := svc.CreateDesign(ctx, "a@b.c", "", "", designJSON(t, empty), studioEvent(t, svc, "a@b.c"))
	if err != nil || d.Name != "Mon collage" {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := svc.BoothDesignByCode(ctx, d.Code); status(err) != 400 {
		t.Fatalf("a design without photo reached the booth: %v", err)
	}
	gap := DesignDocument{Width: 1200, Height: 1800, Layers: []DesignLayer{photoLayer("a", 1, 0, 0), photoLayer("b", 3, 0, 600)}}
	if _, err := svc.UpdateDesign(ctx, "a@b.c", d.ID, "x", designJSON(t, gap), 0); err != nil {
		t.Fatal(err) // a draft may have gaps
	}
	if _, err := svc.BoothDesignByCode(ctx, d.Code); status(err) != 400 {
		t.Fatalf("photo 2 missing but accepted: %v", err)
	}
}

func TestDesignDocumentChecks(t *testing.T) {
	ok := twoPhotos()
	for name, mutate := range map[string]func(*DesignDocument){
		"A4 sheet":       func(d *DesignDocument) { d.Width = 2480 },
		"bad colour":     func(d *DesignDocument) { d.Background.Color = "red" },
		"repeated id":    func(d *DesignDocument) { d.Layers[1].ID = "p1" },
		"shot 0":         func(d *DesignDocument) { d.Layers[0].Shot = 0 },
		"shot 9":         func(d *DesignDocument) { d.Layers[0].Shot = 9 },
		"tiny":           func(d *DesignDocument) { d.Layers[0].W = 2 },
		"far away":       func(d *DesignDocument) { d.Layers[0].X = 1e6 },
		"unknown kind":   func(d *DesignDocument) { d.Layers[0].Kind = "video" },
		"image no asset": func(d *DesignDocument) { d.Layers[0].Kind = DesignLayerImage },
		"text no text":   func(d *DesignDocument) { d.Layers[0].Kind = DesignLayerText },
	} {
		d := ok
		d.Layers = append([]DesignLayer(nil), ok.Layers...)
		mutate(&d)
		raw, _ := json.Marshal(d)
		if _, err := ParseDesignDocument(raw, map[string]bool{}); status(err) != 400 {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	// Photos are never hidden; a missing opacity means opaque.
	d := ok
	d.Layers = append([]DesignLayer(nil), ok.Layers...)
	d.Layers[0].Hidden, d.Layers[0].Opacity = true, 0
	raw, _ := json.Marshal(d)
	got, err := ParseDesignDocument(raw, nil)
	if err != nil || got.Layers[0].Hidden || got.Layers[0].Opacity != 1 {
		t.Fatalf("%+v %v", got.Layers[0], err)
	}
	if c, ok := NormalizeDesignCode(" ab-c2 34 "); !ok || c != "ABC234" {
		t.Fatalf("code %q %v", c, ok)
	}
	if _, ok := NormalizeDesignCode("ABC1O0"); ok {
		t.Fatal("ambiguous characters accepted")
	}
}
