package favorites_test

import (
	"context"
	"testing"
	"time"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/services/favorites"
)

func TestSame(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"poulet rôti", "Poulets rotis maison", true}, {"lasagnes à la bolognaise", "lasagne bolognaise", true}, {"œufs mayonnaise", "oeuf mayonnaise", true},
		{"pizza au chèvre", "pizza végétarienne", false}, {"filet de poulet", "filet de poulet tandoori", false}, {"riz", "riz pilaf", false}, {"riz", "riz", true},
	} {
		if got := favorites.Same(c.a, c.b); got != c.same {
			t.Errorf("%q / %q: %v", c.a, c.b, got)
		}
	}
}

func TestNotifyOncePerDay(t *testing.T) {
	f := campustest.New(t, "a", "b", "c")
	f.Exec(`INSERT INTO restaurant_articles (id_restaurant_articles, name) VALUES (1, 'poulet rôti'), (2, 'poulets rotis maison'), (3, 'riz'), (4, 'endives')`)
	f.Exec(`INSERT INTO restaurant_favorites (email, id_restaurant_articles) VALUES ('a@example.org', 1), ('b@example.org', 1), ('b@example.org', 3), ('c@example.org', 4)`)
	f.Exec(`INSERT INTO restaurant_meals (id_restaurant, id_restaurant_articles, date_served) VALUES (1, 2, '2027-01-14'), (4, 3, '2027-01-14')`)
	for range 2 {
		if err := favorites.Notify(context.Background(), f.DB, f.Push, "2027-01-14", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]int{}
	for _, n := range f.Push.Sent {
		for _, e := range n.Audience.Emails {
			got[e]++
		}
	}
	if len(got) != 2 || got["a@example.org"] != 1 || got["b@example.org"] != 1 {
		t.Errorf("told: %v", got)
	}
	if err := favorites.Notify(context.Background(), f.DB, f.Push, "2027-01-15", time.Now()); err != nil || len(f.Push.Sent) != 2 {
		t.Errorf("nothing served, yet told: %v %d", err, len(f.Push.Sent))
	}
}
