package eventalbums

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/plugimt/transat-backend/utils"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// Party is an event to find an album for. End is zero when nobody said.
type Party struct {
	ID         int
	Name       string
	Start, End time.Time
}

// Shots is an album: the day it is filed under, and when its first and last pictures were taken when known.
type Shots struct {
	ID          int
	Title       string
	Count       int
	Day         time.Time
	First, Last time.Time
}

// sure is the score from which a link is made without asking anybody.
const sure = 0.55

var (
	// Short words stuck to the next one: "d'Halloween", "l'IMT". Other apostrophes are puns ("Imt'mortel"): one word.
	elision    = regexp.MustCompile(`(^|[^\pL\pN])(l|d|j|n|s|qu)['’‘′ʼ` + "`" + `´]`)
	apostrophe = regexp.MustCompile(`['’‘′ʼ` + "`" + `´]`)
	words      = regexp.MustCompile(`[a-z0-9]+`)
	// Editions and dates: "2", "2026", "3eme". The date is compared apart.
	number = regexp.MustCompile(`^\d+(e|er|ere|eme|nd|th|st)?$`)
)

// Words that say nothing about which event it is, organizers included: they throw many parties.
var empty = set(`de du des la le les l d a au aux et en un une the of and x vs avec pour sur chez par no photo photos album session
	imt atlantique nantes campus foyer mde bde bda bds bdi bdd bureau club clubs partie`)

// What kind of event it is.
var kinds = map[string]string{
	"tonus": "party", "soiree": "party", "soirees": "party", "party": "party", "nuit": "party", "fete": "party", "boum": "party",
	"cabaret": "cabaret", "cabatonus": "cabaret", "brunch": "brunch", "brunchs": "brunch",
	"afterwork": "afternoon", "after": "afternoon", "aprem": "afternoon", "apres": "afternoon", "midi": "afternoon",
}

func set(list string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(list) {
		out[w] = true
	}
	return out
}

// name is a title once cleaned: what kind of event, and the words of its own.
type name struct {
	kind string
	own  []string
}

func clean(title string) name {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	plain, _, err := transform.String(t, strings.ToLower(title))
	if err != nil {
		plain = strings.ToLower(title)
	}
	plain = strings.NewReplacer("œ", "oe", "æ", "ae").Replace(plain)
	plain = apostrophe.ReplaceAllString(elision.ReplaceAllString(plain, "$1"), "")
	var n name
	for _, w := range words.FindAllString(plain, -1) {
		if number.MatchString(w) || empty[w] {
			continue
		}
		kind := kinds[w]
		if kind == "" && len(w) >= 5 && len(w) <= 6 && distance(w, "tonus") == 1 { // "Tonup", "Tounus".
			kind = "party"
		}
		switch {
		case kind == "":
			if !slices.Contains(n.own, w) {
				n.own = append(n.own, w)
			}
		case n.kind == "" || n.kind == "party": // "Soirée cabaret" is a cabaret.
			n.kind = kind
		}
	}
	return n
}

func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			above := row[j]
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			row[j] = min(above+1, row[j-1]+1, diagonal+cost)
			diagonal = above
		}
	}
	return row[len(b)]
}

// alike is true for the same word, up to an ending or a typo.
func alike(a, b string) bool {
	if a == b {
		return true
	}
	short, long := min(len(a), len(b)), max(len(a), len(b))
	if short >= 4 && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a)) {
		return true
	}
	return short >= 5 && float64(distance(a, b)) <= 0.2*float64(long)
}

// similarity of the own words, from 0 to 1: the share of the shorter title's found in the other.
func similarity(a, b []string) float64 {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(a) == 0 {
		return 0
	}
	// "Dead or Alive" and "DeadOrAlive".
	x, y := strings.Join(a, ""), strings.Join(b, "")
	if min(len(x), len(y)) >= 6 && (strings.Contains(x, y) || strings.Contains(y, x)) {
		return 1
	}
	common := 0
	for _, w := range a {
		if slices.ContainsFunc(b, func(o string) bool { return alike(w, o) }) {
			common++
		}
	}
	return float64(common) / float64(len(a))
}

func (p Party) end() time.Time {
	if p.End.After(p.Start) {
		return p.End
	}
	return p.Start.Add(6 * time.Hour)
}

// day is the day of a party as people say it: one that starts at 1 in the morning belongs to the day before.
func day(t time.Time) time.Time {
	l := t.In(utils.ParisLocation).Add(-5 * time.Hour)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// timing tells how well the dates agree, from 0 to 1. When the pictures were taken says more than the day the album
// is filed under, which is sometimes a few days off.
func timing(p Party, a Shots) float64 {
	apart := math.Inf(1)
	if !a.Day.IsZero() {
		filed := time.Date(a.Day.Year(), a.Day.Month(), a.Day.Day(), 0, 0, 0, 0, time.UTC)
		switch first, last := day(p.Start), day(p.end()); {
		case filed.Before(first):
			apart = first.Sub(filed).Hours() / 24
		case filed.After(last):
			apart = filed.Sub(last).Hours() / 24
		default:
			apart = 0
		}
	}
	score := 0.0
	if !a.First.IsZero() && !a.Last.Before(a.First) {
		// People arrive early and stay late.
		from, to := p.Start.Add(-time.Hour), p.end().Add(2*time.Hour)
		if a.First.Before(to) && a.Last.After(from) {
			span := min(a.Last.Sub(a.First), to.Sub(from))
			if span < 10*time.Minute {
				score = 1
			} else {
				score = min(1, float64(minTime(a.Last, to).Sub(maxTime(a.First, from)))/float64(span))
			}
		} else if apart == 0 {
			score = 0.35 // A camera with a wrong clock, or another event of that day.
		}
	} else if apart == 0 {
		score = 0.75
	} else if apart <= 1 {
		score = 0.4
	}
	if apart > 0 {
		score *= 0.95 // Between two parties in a row, the one of that day.
	}
	// Anything fits in an event of several days.
	if p.end().Sub(p.Start) > 36*time.Hour {
		score = min(score, 0.5)
	}
	return score
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// night is true when the last pictures were taken late.
func (a Shots) night() bool {
	h := a.Last.In(utils.ParisLocation).Hour()
	return !a.Last.IsZero() && (h >= 22 || h < 6)
}

func festive(kind string) bool { return kind == "party" || kind == "cabaret" }

// Score tells how surely the album is the event's, from 0 to 1. Dates come first: without them, nothing. Then either
// the names share words of their own, or the event has no name of its own ("Tonus BDE", "Cabaret") and the album is
// the one of a party at that very time.
func Score(p Party, a Shots) float64 {
	when := timing(p, a)
	if when == 0 {
		return 0
	}
	event, album := clean(p.Name), clean(a.Title)
	same := event.kind != "" && event.kind == album.kind
	compatible := festive(event.kind) && (festive(album.kind) || album.kind == "" && a.night())
	if common := similarity(event.own, album.own); common > 0.3 {
		score := 0.55*common + 0.45*when
		switch {
		case same:
			score += 0.1
		case event.kind != "" && album.kind != "" && !compatible:
			score -= 0.25
		}
		return max(0, min(1, score))
	}
	switch {
	case len(event.own) > 0 && len(album.own) > 0: // Two different names.
		return 0.4 * when
	case len(event.own) > 0 && same:
		return 0.7 * when
	case len(event.own) > 0:
		return 0.4 * when
	case same:
		return min(1, 0.8*when+0.2)
	case compatible:
		return min(1, 0.8*when+0.1)
	}
	return 0.4 * when
}

func Percent(p Party, a Shots) int { return int(math.Round(100 * Score(p, a))) }

// Match is the album found for an event.
type Match struct {
	Album   int
	Percent int
}

// Links pairs events and albums, the surest first: an album belongs to one event only, so the brunch does not take
// the album of the evening.
func Links(events []Party, albums []Shots) map[int]Match {
	type pair struct {
		event, album int
		score        float64
	}
	var pairs []pair
	for _, e := range events {
		for _, a := range albums {
			if s := Score(e, a); s >= sure {
				pairs = append(pairs, pair{e.ID, a.ID, s})
			}
		}
	}
	slices.SortFunc(pairs, func(x, y pair) int {
		return cmp.Or(cmp.Compare(y.score, x.score), cmp.Compare(x.event, y.event), cmp.Compare(x.album, y.album))
	})
	out, taken := map[int]Match{}, map[int]bool{}
	for _, x := range pairs {
		if _, done := out[x.event]; done || taken[x.album] {
			continue
		}
		out[x.event], taken[x.album] = Match{x.album, int(math.Round(100 * x.score))}, true
	}
	return out
}
