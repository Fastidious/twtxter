package emoji

import (
	"strings"
	"testing"
)

func chars(ms []Match) string {
	var b strings.Builder
	for _, m := range ms {
		b.WriteString(m.Char)
	}
	return b.String()
}

func TestSearch(t *testing.T) {
	if n := len(All()); n < 1800 {
		t.Fatalf("%d emoji loaded, want gemoji's ~1870", n)
	}
	for _, tc := range []struct{ q, want string }{
		// Shortcodes first, then other faces whose names start "grinning".
		{"gri", "😀😁😬😃😄😆😅😺😸"},
		{"GRI", "😀😁😬😃😄😆😅😺😸"},
		{"loud", "🔊📢😭"},    // :loud_sound:, :loudspeaker:, then the loudly crying face
		{"cry", "😢😿🔮😭"},    // its shortcode is :sob:
		{"loudly_cr", "😭"}, // words of a name are joined as in shortcodes
		{"flag_sp", "🇪🇸"},  // "flag: Spain", :es:
		{"tears", "🥹😂😹"},   // :face_holding_back_tears:, then by name :joy: and :joy_cat:
		{"tada", "🎉"},
		{"+1", "👍"},
		{"rex", "🦖"}, // t-rex, by its second word
	} {
		if got := chars(Search(tc.q)); got != tc.want {
			t.Errorf("Search(%q) = %s, want %s", tc.q, got, tc.want)
		}
	}
	if ms := Search("gri"); ms[0].Code != "grinning" || ms[0].Name != "grinning face" {
		t.Errorf("Search(gri)[0] = %+v, want :grinning:, grinning face", ms[0])
	}

	// An exact shortcode comes first, then shortcodes starting with the
	// query, then those with a word starting with it.
	heart := Search("heart")
	if heart[0].Code != "heart" {
		t.Errorf("Search(heart) starts with :%s:, want :heart:", heart[0].Code)
	}
	firstWord := -1
	for i, m := range heart {
		starts := strings.HasPrefix(m.Code, "heart")
		if !starts && firstWord < 0 {
			firstWord = i
		}
		if starts && firstWord >= 0 {
			t.Errorf(":%s: comes after :%s:, a match by a later word", m.Code, heart[firstWord].Code)
		}
	}
	if firstWord < 0 || !strings.Contains(chars(heart[firstWord:]), "💔") {
		t.Errorf("Search(heart) lacks :broken_heart: among its word matches: %s", chars(heart))
	}
	// A match by name shows the emoji's first shortcode.
	if sob := Search("loud"); sob[2].Code != "sob" || sob[2].Name != "loudly crying face" {
		t.Errorf("Search(loud)[2] = %+v, want :sob:, loudly crying face", sob[2])
	}
	// Each emoji is listed once, with its best shortcode: 🚗 is :car: and
	// :red_car:.
	car := Search("car")
	if n := strings.Count(chars(car), "🚗"); n != 1 || car[0].Char != "🚗" || car[0].Code != "car" {
		t.Errorf("Search(car) lists 🚗 %d times, first %+v; want once, first, as :car:", n, car[0])
	}
	if Search("") != nil || Search("zzzzqx") != nil {
		t.Errorf("an empty or unknown query found emoji")
	}
}

func TestLookup(t *testing.T) {
	for code, want := range map[string]string{"tada": "🎉", "TADA": "🎉", "+1": "👍", "car": "🚗", "red_car": "🚗", "t-rex": "🦖"} {
		if e, ok := Lookup(code); !ok || e.Char != want {
			t.Errorf("Lookup(%q) = %q, %v; want %s", code, e.Char, ok, want)
		}
	}
	for _, code := range []string{"", "tad", "nope", ":tada:"} {
		if e, ok := Lookup(code); ok {
			t.Errorf("Lookup(%q) = %s, want nothing", code, e.Char)
		}
	}
}
