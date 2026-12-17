package search

import (
	"reflect"
	"testing"
	"time"
)

func TestParseDates(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, ny)
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, ny) }
	var zero time.Time
	cases := []struct {
		in           string
		dayFirst     bool
		since, until time.Time
		dates        string
		words        string
	}{
		{"7 December 2025", false, day(2025, 12, 7), day(2025, 12, 8), "on December 7, 2025", ""},
		{"7 December 2025", true, day(2025, 12, 7), day(2025, 12, 8), "on 7 December 2025", ""},
		{"December 7 2025", true, day(2025, 12, 7), day(2025, 12, 8), "on 7 December 2025", ""},
		{"Dec 7, 2025", true, day(2025, 12, 7), day(2025, 12, 8), "on 7 December 2025", ""},
		{"7th of Dec. 2025", true, day(2025, 12, 7), day(2025, 12, 8), "on 7 December 2025", ""},
		{"2025-12-07", true, day(2025, 12, 7), day(2025, 12, 8), "on 7 December 2025", ""},
		{"7-Dec-2025", true, day(2025, 12, 7), day(2025, 12, 8), "on 7 December 2025", ""},
		{"03-04-2025", false, day(2025, 3, 4), day(2025, 3, 5), "on March 4, 2025", ""},
		{"03-04-2025", true, day(2025, 4, 3), day(2025, 4, 4), "on 3 April 2025", ""},
		{"03/04/2025", true, day(2025, 4, 3), day(2025, 4, 4), "on 3 April 2025", ""},
		{"03.04.2025", true, day(2025, 4, 3), day(2025, 4, 4), "on 3 April 2025", ""},
		{"25-12-2025", false, day(2025, 12, 25), day(2025, 12, 26), "on December 25, 2025", ""},
		{"12-25-2025", true, day(2025, 12, 25), day(2025, 12, 26), "on 25 December 2025", ""},
		{"2024", true, day(2024, 1, 1), day(2025, 1, 1), "in 2024", ""},
		{"Nov 2024", true, day(2024, 11, 1), day(2024, 12, 1), "in November 2024", ""},
		{"november, 2024", true, day(2024, 11, 1), day(2024, 12, 1), "in November 2024", ""},
		{"2024-11", true, day(2024, 11, 1), day(2024, 12, 1), "in November 2024", ""},
		{"11/2024", true, day(2024, 11, 1), day(2024, 12, 1), "in November 2024", ""},
		{"Dec-2024", true, day(2024, 12, 1), day(2025, 1, 1), "in December 2024", ""},
		// Without a year: the latest such day by now.
		{"7 Dec", true, day(2026, 12, 7), day(2026, 12, 8), "on 7 December 2026", ""},
		{"Dec 25", true, day(2025, 12, 25), day(2025, 12, 26), "on 25 December 2025", ""},
		{"16 Dec", true, day(2026, 12, 16), day(2026, 12, 17), "on 16 December 2026", ""},
		{"29 Feb", true, day(2024, 2, 29), day(2024, 3, 1), "on 29 February 2024", ""},
		// Ranges.
		{"since Nov 2024", true, day(2024, 11, 1), zero, "since November 2024", ""},
		{"after 7 Dec 2025", true, day(2025, 12, 8), zero, "after 7 December 2025", ""},
		{"before 2025", true, zero, day(2025, 1, 1), "before 2025", ""},
		{"until March 2025", true, zero, day(2025, 4, 1), "until March 2025", ""},
		{"till March 2025", true, zero, day(2025, 4, 1), "until March 2025", ""},
		{"since Nov 2024 before 2025", true, day(2024, 11, 1), day(2025, 1, 1), "since November 2024 and before 2025", ""},
		{"Nov 2024 to Jan 2025", true, day(2024, 11, 1), day(2025, 2, 1), "from November 2024 to January 2025", ""},
		{"from 2023 to 2024", true, day(2023, 1, 1), day(2025, 1, 1), "from 2023 to 2024", ""},
		{"2023 - 2024", true, day(2023, 1, 1), day(2025, 1, 1), "from 2023 to 2024", ""},
		{"between 2024 and 2023", true, day(2023, 1, 1), day(2025, 1, 1), "from 2023 to 2024", ""},
		// With words, and words that aren't dates.
		{"coffee in Nov 2024", true, day(2024, 11, 1), day(2024, 12, 1), "in November 2024", "coffee"},
		{"coffee on 7 Dec 2025 at home", true, day(2025, 12, 7), day(2025, 12, 8), "on 7 December 2025", "coffee at home"},
		{`"2024" report`, true, zero, zero, "", `"2024" report`},
		{`"Nov 2024"`, true, zero, zero, "", `"Nov 2024"`},
		{"before coffee", true, zero, zero, "", "before coffee"},
		{"may the force", true, zero, zero, "", "may the force"},
		{"March", true, zero, zero, "", "March"},
		{"in the morning", true, zero, zero, "", "in the morning"},
		{"31 April 2025", true, day(2025, 4, 1), day(2025, 5, 1), "in April 2025", "31"},
		{"1969 9999 12345", true, zero, zero, "", "1969 9999 12345"},
		{"v2024.11", true, zero, zero, "", "v2024.11"},
		{"2024.11", true, zero, zero, "", "2024.11"},
	}
	for _, c := range cases {
		q := Parse(c.in, Options{Loc: ny, DayFirst: c.dayFirst, Now: now})
		if !q.Since.Equal(c.since) || !q.Until.Equal(c.until) || q.Dates != c.dates || q.Words != c.words {
			t.Errorf("Parse(%q, dayFirst %v) = since %v, until %v, dates %q, words %q; want %v, %v, %q, %q",
				c.in, c.dayFirst, q.Since, q.Until, q.Dates, q.Words, c.since, c.until, c.dates, c.words)
		}
	}
}

func TestParseZone(t *testing.T) {
	q := Parse("7 Dec 2025", Options{DayFirst: true, Now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if want := time.Date(2025, 12, 7, 0, 0, 0, 0, time.UTC); !q.Since.Equal(want) {
		t.Errorf("no Loc: since %v, want %v (UTC)", q.Since, want)
	}
	tokyo := time.FixedZone("JST", 9*3600)
	q = Parse("7 Dec 2025", Options{Loc: tokyo, Now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if want := time.Date(2025, 12, 6, 15, 0, 0, 0, time.UTC); !q.Since.Equal(want) {
		t.Errorf("in Tokyo: since %v, want %v", q.Since, want)
	}
}

func TestParseTagsAndFrom(t *testing.T) {
	cases := []struct {
		in          string
		words, from string
		tags        []string
		match       string
	}{
		{"#go", "", "", []string{"go"}, "#go"},
		{"#Go #go #rust,", "", "", []string{"go", "rust"}, "#Go #go #rust,"},
		{"#go-lang- tips", "tips", "", []string{"go-lang"}, "#go-lang- tips"},
		{"# alone", "# alone", "", nil, "# alone"},
		{`"#go"`, `"#go"`, "", nil, `"#go"`},
		{"from:lyse coffee", "coffee", "lyse", nil, "from:lyse coffee"},
		{"coffee From:lyse 2024", "coffee", "lyse", nil, "coffee From:lyse"},
		{"from: x", "from: x", "", nil, "from: x"},
		{"#go/rust", "/rust", "", []string{"go"}, "#go/rust"},
	}
	for _, c := range cases {
		q := Parse(c.in, Options{})
		if q.Words != c.words || q.From != c.from || !reflect.DeepEqual(q.Tags, c.tags) || q.Match != c.match {
			t.Errorf("Parse(%q) = words %q, from %q, tags %q, match %q; want %q, %q, %q, %q",
				c.in, q.Words, q.From, q.Tags, q.Match, c.words, c.from, c.tags, c.match)
		}
	}
	if !Parse("  ", Options{}).Empty() || Parse("2024", Options{}).Empty() || Parse("#go", Options{}).Empty() {
		t.Error("Empty is wrong")
	}
}

func TestTagsOf(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"no tags", nil},
		{"#Go and #go, then #rust.", []string{"go", "rust"}},
		{"(#abcdefg) a reply about #go", []string{"go"}},
		{"code `#notatag` and #<legacy https://example.com/search?tag=legacy>", []string{"legacy"}},
		{"a link https://example.com/#frag", nil},
		{"> quoted #go\u2028my answer", []string{"go"}},
	}
	for _, c := range cases {
		if got := TagsOf(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("TagsOf(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDayFirst(t *testing.T) {
	for locale, want := range map[string]bool{
		"en_GB.UTF-8": true, "en_US.UTF-8": false, "en-US": false, "en-GB": true, "en": false,
		"de-DE": true, "de": true, "fr_CA.UTF-8": true, "en_CA": false, "C": false, "C.UTF-8": false,
		"POSIX": false, "": false, "zh-Hans-CN": false, "ja_JP.UTF-8": false, "es-419": true, "en-PH": false,
		"sr_RS@latin": true,
	} {
		if got := DayFirst(locale); got != want {
			t.Errorf("DayFirst(%q) = %v, want %v", locale, got, want)
		}
	}
}
