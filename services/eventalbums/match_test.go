package eventalbums

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func party(id int, name, start, end string) Party { return Party{id, name, at(start), at(end)} }

func shots(id int, title, day, first, last string) Shots {
	a := Shots{ID: id, Title: title, Day: at(day + " 00:00")}
	if first != "" {
		a.First, a.Last = at(first), at(last)
	}
	return a
}

// The shapes of real events and albums of the campus: vague names, puns, albums filed under the wrong day.
func TestLinks(t *testing.T) {
	events := []Party{
		party(1, "Soiree ABC ", "2025-08-23 20:00", "2025-08-24 02:00"),
		party(2, "Tonus BDE", "2025-08-24 19:00", "2025-08-25 02:00"),
		party(3, "Cabaret", "2025-09-03 19:00", "2025-09-04 01:00"),
		party(4, "Photos et afterwork 🕺", "2025-10-08 14:00", "2025-10-08 21:00"),
		party(5, "Tonus d'Halloween 🎃", "2025-10-23 20:00", "2025-10-24 01:00"),
		party(6, "Brunch IMT'MORTEL", "2025-12-06 10:00", "2025-12-06 13:00"),
		party(7, "Tonus", "2025-12-06 20:00", "2025-12-07 02:00"),
		party(8, "Tonus IMT'MORTEL", "2025-12-11 20:00", "2025-12-12 02:00"),
		party(9, "Tonus Dead or Alive", "2026-08-27 19:00", "2026-08-28 01:00"),
		party(10, "Ligue d'automne", "2025-11-05 11:00", "2025-11-23 23:00"),
		party(11, "Afterwork Art′illerie", "2026-12-02 16:30", "2026-12-02 18:30"),
		party(12, "Tournoi de pétanque", "2025-12-11 18:00", "2025-12-11 23:00"),
	}
	albums := []Shots{
		shots(101, "Soirée ABC", "2025-08-23", "2025-08-23 20:58", "2025-08-24 01:05"),
		shots(102, "Tonup #2", "2025-08-24", "2025-08-24 21:33", "2025-08-25 00:05"),
		shots(103, "Cabatonus", "2025-09-03", "2025-09-03 17:18", "2025-09-04 00:38"),
		shots(104, "Photos CV", "2025-10-08", "2025-10-08 15:55", "2025-10-08 17:02"),
		shots(105, "Halloween party", "2025-10-23", "2025-10-23 20:42", "2025-10-24 00:24"),
		shots(106, "AS'CENSION - Après-midi", "2025-12-06", "2025-12-06 14:22", "2025-12-06 17:53"),
		shots(107, "Cursed Tonus Wizart", "2025-12-09", "2025-12-06 23:00", "2025-12-07 01:46"),
		shots(108, "Dead or Alive Tonus Imt'mortel", "2025-12-11", "2025-12-11 20:50", "2025-12-12 02:57"),
		shots(109, "Tonus DeadOrAlive 2", "2026-08-27", "2026-08-27 18:20", "2026-08-28 18:58"),
		shots(110, "Tonus de Zeus", "2025-11-13", "2025-11-13 19:34", "2025-11-14 03:03"),
		shots(111, "Afterwork Art’illerie", "2026-12-02", "", ""),
		shots(112, "Synart", "2026-12-02", "2026-12-02 20:02", "2026-12-02 21:08"),
	}
	want := map[int]int{1: 101, 2: 102, 3: 103, 5: 105, 7: 107, 8: 108, 9: 109, 11: 111}
	got := Links(events, albums)
	for id, album := range want {
		if got[id].Album != album {
			t.Errorf("event %d: album %d, want %d", id, got[id].Album, album)
		}
	}
	for id, l := range got {
		if want[id] == 0 {
			t.Errorf("event %d should have no album, got %d (%d%%)", id, l.Album, l.Percent)
		}
	}
}
