package badges_test

import (
	"context"
	"testing"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/services/badges"
)

func TestBadges(t *testing.T) {
	f := campustest.New(t, "a")
	ctx, who := context.Background(), "a@example.org"
	get := func() map[string]badges.Progress {
		list, err := badges.Update(ctx, f.DB, who)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]badges.Progress{}
		for _, p := range list {
			out[p.ID] = p
		}
		return out
	}
	if b := get(); b["critic"].Level != 0 || b["pioneer"].Level != 1 || !b["pioneer"].New || b["critic"].Levels[0] != 10 {
		t.Fatalf("start: %+v", b)
	}
	// Opinions given long before the badge existed count.
	f.Exec(`INSERT INTO restaurant_articles (name) SELECT 'plat ' || g FROM generate_series(1, 31) g`)
	f.Exec(`INSERT INTO restaurant_articles_notes (email, id_restaurant_articles, note, date) SELECT $1, id_restaurant_articles, 4, now() - interval '1 year' FROM restaurant_articles`, who)
	if b := get()["critic"]; b.Level != 2 || b.Count != 31 || !b.New {
		t.Errorf("critic: %+v", b)
	}
	if err := badges.Seen(ctx, f.DB, who); err != nil || get()["critic"].New {
		t.Error("still new after being shown")
	}
	// What is earned stays earned.
	f.Exec(`DELETE FROM restaurant_articles_notes`)
	if b := get()["critic"]; b.Level != 2 || b.New {
		t.Errorf("after deleting: %+v", b)
	}
	shown, err := badges.Featured(ctx, f.DB, who)
	if err != nil || len(shown) != 2 || shown[0].ID != "critic" {
		t.Errorf("best first: %v %v", shown, err)
	}
	if err := badges.Choose(ctx, f.DB, who, []string{"pioneer", "oracle", "nonsense", "pioneer"}); err != nil {
		t.Fatal(err)
	}
	if shown, _ = badges.Featured(ctx, f.DB, who); len(shown) != 1 || shown[0].ID != "pioneer" {
		t.Errorf("chosen: %v", shown)
	}
	if err := badges.Choose(ctx, f.DB, who, nil); err != nil {
		t.Fatal(err)
	}
	if shown, _ = badges.Featured(ctx, f.DB, who); len(shown) != 0 {
		t.Errorf("none chosen: %v", shown)
	}
}
