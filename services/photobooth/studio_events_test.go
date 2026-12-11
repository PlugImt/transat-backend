package photobooth

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

func TestStudioEventHoldsCollagesAndReachesTheBoothByCode(t *testing.T) {
	svc, _ := setup(t)
	ctx := context.Background()
	const alice, bob = "alice@imt-atlantique.net", "bob@imt-atlantique.net"

	e, err := svc.CreateStudioEvent(ctx, alice, StudioEventInput{Name: " Gala  BDE ", Date: "2026-11-20",
		MaxPrintsPerSession: 12, ApprovalRequired: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if e.Source != EventSourceStudio || e.Name != "Gala BDE" || len(e.Code) != DesignCodeLength || e.MaxPrintsPerSession != 12 ||
		e.ApprovalRequired || e.CountdownSeconds != 5 || len(e.Designs) != 0 {
		t.Fatalf("created %+v", e)
	}
	if _, err := svc.CreateStudioEvent(ctx, alice, StudioEventInput{Name: "X", Date: "2026-11-20", MaxPrintsPerSession: 21}); status(err) != 400 {
		t.Fatalf("21 prints: %v", err)
	}

	// Every collage is created in one of its author's events, up to the booth's slots.
	if _, err := svc.CreateDesign(ctx, alice, "Sans événement", "", designJSON(t, twoPhotos()), 0); status(err) != 400 {
		t.Fatalf("collage without an event: %v", err)
	}
	first, err := svc.CreateDesign(ctx, alice, "Un", "", designJSON(t, twoPhotos()), e.ID)
	if err != nil || first.EventID != e.ID {
		t.Fatalf("design in event %+v %v", first.DesignSummary, err)
	}
	if _, err := svc.CreateDesign(ctx, bob, "Intrus", "", designJSON(t, twoPhotos()), e.ID); status(err) != 404 {
		t.Fatalf("someone else's event: %v", err)
	}
	other, err := svc.CreateStudioEvent(ctx, alice, StudioEventInput{Name: "Bal", Date: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < MaxEventDesigns; i++ {
		d, err := svc.CreateDesign(ctx, alice, fmt.Sprint("Collage ", i), "", designJSON(t, twoPhotos()), other.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SetDesignEvent(ctx, alice, d.ID, e.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateDesign(ctx, alice, "En trop", "", designJSON(t, twoPhotos()), e.ID); status(err) != 409 {
		t.Fatalf("seventh collage: %v", err)
	}
	extra, _ := svc.CreateDesign(ctx, alice, "En trop", "", designJSON(t, twoPhotos()), other.ID)
	if _, err := svc.SetDesignEvent(ctx, alice, extra.ID, e.ID); status(err) != 409 {
		t.Fatalf("seventh collage moved in: %v", err)
	}
	if _, err := svc.DuplicateDesign(ctx, alice, first.ID); status(err) != 409 {
		t.Fatalf("duplicate in a full event: %v", err)
	}
	if _, err := svc.SetDesignEvent(ctx, alice, first.ID, 0); status(err) != 400 {
		t.Fatalf("taken out of every event: %v", err)
	}
	if err := svc.DeleteDesign(ctx, alice, first.ID); err != nil {
		t.Fatal(err)
	}
	if dup, err := svc.DuplicateDesign(ctx, alice, extra.ID); err != nil || dup.EventID != other.ID {
		t.Fatalf("duplicate stays in its event: %+v %v", dup.DesignSummary, err)
	}

	// The booth gets the event and its collages from the code, typed loosely.
	got, err := svc.BoothEventByCode(ctx, " "+e.Code[:3]+"-"+e.Code[3:])
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != e.ID || len(got.Designs) != MaxEventDesigns-1 || got.Designs[0].Code == "" || got.Designs[0].PhotoCount != 2 {
		t.Fatalf("booth event %+v", got)
	}
	// One code for the whole event: each collage's internal code still downloads it, for the booths.
	for _, d := range got.Designs {
		if d.Code == e.Code {
			t.Fatalf("a collage shares the event's code")
		}
		if b, err := svc.BoothDesignByCode(ctx, d.Code); err != nil || b.Name != d.Name {
			t.Fatalf("collage %s of the event: %+v %v", d.Code, b, err)
		}
	}
	if _, err := svc.BoothEventByCode(ctx, "ZZZZZZ"); status(err) != 404 {
		t.Fatalf("unknown code: %v", err)
	}
	// ...but never in the list every booth downloads; the panel sees it.
	if list, _ := svc.BoothEvents(ctx); len(list) != 0 {
		t.Fatalf("studio event listed to the booths: %+v", list)
	}
	if list, _ := svc.Events(ctx); len(list) != 2 {
		t.Fatalf("panel list %+v", list)
	}

	// The studio edits its fields and keeps the panel's; the panel edits it without layouts.
	adminSide := got.EventSettings
	adminSide.CountdownSeconds = 9
	if _, err := svc.UpdateEvent(ctx, e.ID, adminSide); err != nil {
		t.Fatalf("panel edit: %v", err)
	}
	upd, err := svc.UpdateStudioEvent(ctx, alice, e.ID, StudioEventInput{Name: "Gala", Date: "2026-11-21", ApprovalRequired: boolPtr(true)})
	if err != nil || upd.CountdownSeconds != 9 || upd.MaxPrintsPerSession != 12 || !upd.ApprovalRequired || upd.Date != "2026-11-21" {
		t.Fatalf("studio edit %+v %v", upd, err)
	}
	if _, err := svc.UpdateStudioEvent(ctx, bob, e.ID, StudioEventInput{Name: "X", Date: "2026-11-21"}); status(err) != 404 {
		t.Fatalf("someone else's edit: %v", err)
	}

	// Deleting the event deletes its collages, and only them.
	if err := svc.DeleteStudioEvent(ctx, bob, e.ID); status(err) != 404 {
		t.Fatalf("someone else's delete: %v", err)
	}
	if err := svc.DeleteStudioEvent(ctx, alice, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Design(ctx, alice, got.Designs[0].ID); status(err) != 404 {
		t.Fatalf("collage survived its event: %v", err)
	}
	if list, _ := svc.Designs(ctx, alice); len(list) != 2 {
		t.Fatalf("the other event's collages: %+v", list)
	}
}

func TestEventWithoutApprovalPublishesStraightAway(t *testing.T) {
	svc, d := setup(t)
	ctx := context.Background()
	e, err := svc.CreateStudioEvent(ctx, "a@b.c", StudioEventInput{Name: event.Name, Date: event.Date,
		ApprovalRequired: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	start := func(sess string, eventID int64) StartResult {
		sum := md5.Sum([]byte(sess))
		ev := event
		ev.EventID = eventID
		res, err := svc.StartUpload(ctx, "booth-1", sess, StartRequest{Event: ev, Kind: KindPhoto, Number: 1,
			Size: int64(len(sess)), MD5: hex.EncodeToString(sum[:])})
		if err != nil {
			t.Fatal(err)
		}
		d.deliver(t, res.UploadURL, []byte(sess))
		return res
	}
	start("session-0001", e.ID)
	start("session-0002", e.ID)
	if fmt.Sprint(d.created) != "[2026-2027 2026.10.27 - Soirée Intégration Photobooth]" {
		t.Fatalf("created %v, want the published folder once", d.created)
	}
	// A booth's own event, or one that needs an approval, still goes to photobooth_temp.
	start("session-0003", 0)
	if d.created[len(d.created)-1] != "photobooth_temp" {
		t.Fatalf("created %v", d.created)
	}
}
