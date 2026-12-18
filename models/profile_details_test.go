package models

import (
	"strings"
	"testing"
)

func TestNormalizeSocial(t *testing.T) {
	ok := []struct{ network, in, want string }{
		{"instagram", "@bde.imt", "bde.imt"},
		{"instagram", "https://www.instagram.com/bde.imt/?hl=fr", "bde.imt"},
		{"github", "github.com/plugimt", "plugimt"},
		{"linkedin", "https://linkedin.com/in/jane-doe/", "jane-doe"},
		{"discord", "@Jane.Doe", "jane.doe"},
		{"website", "transat.dev", "https://transat.dev"},
		{"spotify", "", ""},
	}
	for _, c := range ok {
		if got, err := NormalizeSocial(c.network, c.in); err != nil || got != c.want {
			t.Errorf("NormalizeSocial(%s, %q) = %q, %v; want %q", c.network, c.in, got, err, c.want)
		}
	}
	for _, c := range [][2]string{{"instagram", "not a handle!"}, {"discord", "x"}, {"website", "javascript:alert(1)"}, {"website", "https://localhost"}} {
		if _, err := NormalizeSocial(c[0], c[1]); err == nil {
			t.Errorf("NormalizeSocial(%s, %q) should fail", c[0], c[1])
		}
	}
}

func TestProfileDetailsNormalize(t *testing.T) {
	pronouns, hometown, color := "  elle  ", "Brest\n", "#ff8800"
	socials := map[string]string{"instagram": "@a.b", "github": ""}
	prompts := []ProfilePrompt{{ID: "ru_dish", Answer: " Les frites "}, {ID: "ru_dish", Answer: "doublon"}, {ID: "song", Answer: ""}}
	r := ProfileUpdateRequest{Pronouns: &pronouns, Hometown: &hometown, AccentColor: &color, Socials: &socials, Prompts: &prompts}
	if err := r.Normalize(); err != nil {
		t.Fatal(err)
	}
	if *r.Pronouns != "elle" || *r.Hometown != "Brest" || *r.AccentColor != "#FF8800" {
		t.Errorf("texts: %q %q %q", *r.Pronouns, *r.Hometown, *r.AccentColor)
	}
	if len(*r.Socials) != 1 || (*r.Socials)["instagram"] != "a.b" {
		t.Errorf("socials: %v", *r.Socials)
	}
	if len(*r.Prompts) != 1 || (*r.Prompts)[0].Answer != "Les frites" {
		t.Errorf("prompts: %v", *r.Prompts)
	}

	bad := []ProfileUpdateRequest{
		{AccentColor: ptr("orange")},
		{Socials: &map[string]string{"myspace": "x"}},
		{Prompts: &[]ProfilePrompt{{ID: "unknown", Answer: "x"}}},
		{Prompts: &[]ProfilePrompt{{ID: "song", Answer: "a"}, {ID: "ru_dish", Answer: "b"}, {ID: "hot_take", Answer: "c"}, {ID: "superpower", Answer: "d"}}},
		{Pronouns: ptr("0123456789012345678901234567890")},
	}
	for i, b := range bad {
		if err := b.Normalize(); err == nil {
			t.Errorf("bad request %d accepted", i)
		}
	}
}

func TestNormalizeClubTitle(t *testing.T) {
	if got, err := NormalizeClubTitle("  Vice   présidente\tBDA "); err != nil || got != "Vice présidente BDA" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := NormalizeClubTitle(strings.Repeat("é", 61)); err == nil {
		t.Error("61 characters accepted")
	}
}

func ptr(s string) *string { return &s }
