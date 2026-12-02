package twtxt

import (
	"testing"
	"time"
)

func mustTS(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := ParseTimestamp(s)
	if err != nil {
		t.Fatalf("ParseTimestamp(%q): %v", s, err)
	}
	return ts
}

// Test vectors from https://twtxt.dev/exts/twt-hash-v2.html.
func TestHashVectors(t *testing.T) {
	tests := []struct {
		url, ts, text string
		v1, v2        string
		want          int // authoritative version
	}{
		{"https://example.com/twtxt.txt", "2026-07-01T00:00:00Z", "Hello World!", "j5uwzcq", "myzxbwxktuvs", 2},
		{"https://example.com/twtxt.txt", "2025-04-29T12:00:00Z", "Hello World!", "om5qesa", "ejnvat3u5tnr", 1},
		{"https://twtxt.net/twtxt.txt", "2024-12-31T23:59:59Z", "Happy New Year!", "jcezvlq", "rgg4k7lv5gzr", 1},
		{"https://example.com/hugo", "2026-12-28T14:00:00+01:00", "(#1234567890ab) Sounds good!", "qjqa4nq", "v4yu3xmr65z7", 2},
	}
	for _, tt := range tests {
		ts := mustTS(t, tt.ts)
		if got := HashWithVersion(1, tt.url, ts, tt.text); got != tt.v1 {
			t.Errorf("v1(%q, %s) = %s, want %s", tt.text, tt.ts, got, tt.v1)
		}
		if got := HashWithVersion(2, tt.url, ts, tt.text); got != tt.v2 {
			t.Errorf("v2(%q, %s) = %s, want %s", tt.text, tt.ts, got, tt.v2)
		}
		h, v := Hash(tt.url, ts, tt.text)
		if v != tt.want {
			t.Errorf("version(%s) = %d, want %d", tt.ts, v, tt.want)
		}
		want := tt.v1
		if tt.want == 2 {
			want = tt.v2
		}
		if h != want {
			t.Errorf("Hash(%s) = %s, want %s", tt.ts, h, want)
		}
	}
}

// Example from the twtxt.dev home page.
func TestHashHomePageExample(t *testing.T) {
	h, _ := Hash("https://example.com/twtxt.txt", mustTS(t, "2026-09-29T13:30:00Z"), "Hello World!")
	if h != "bpxsp5jtlfic" {
		t.Fatalf("got %s, want bpxsp5jtlfic", h)
	}
}

func TestHashTimestampNormalization(t *testing.T) {
	url := "https://example.com/twtxt.txt"
	base := HashWithVersion(1, url, mustTS(t, "2020-12-13T08:45:23+01:00"), "x")
	for _, s := range []string{
		"2020-12-13T08:45:23.789+01:00", // fractions are truncated, not rounded
		"2020-12-13T08:45:23.999999999+01:00",
		"2020-12-13T08:45:23+0100",
	} {
		if got := HashWithVersion(1, url, mustTS(t, s), "x"); got != base {
			t.Errorf("%s hashed differently: %s vs %s", s, got, base)
		}
	}
	// Converting to UTC is illegal and must change the hash.
	if got := HashWithVersion(1, url, mustTS(t, "2020-12-13T07:45:23Z"), "x"); got == base {
		t.Errorf("UTC conversion produced the same hash")
	}
	z := HashWithVersion(1, url, mustTS(t, "2020-12-13T08:45:00Z"), "x")
	for _, s := range []string{"2020-12-13T08:45Z", "2020-12-13T08:45:00+00:00", "2020-12-13T08:45:00-00:00", "2020-12-13T08:45:00", "2020-12-13T08:45"} {
		if got := HashWithVersion(1, url, mustTS(t, s), "x"); got != z {
			t.Errorf("%s hashed as %s, want %s", s, got, z)
		}
	}
}

func TestParseTimestamp(t *testing.T) {
	good := map[string]string{
		"2024-09-29T13:30:00Z":        "2024-09-29T13:30:00Z",
		"2024-09-29T13:30Z":           "2024-09-29T13:30:00Z",
		"2024-09-29t13:30:00z":        "2024-09-29T13:30:00Z",
		"2024-09-29 13:30:00+02:00":   "2024-09-29T13:30:00+02:00",
		"2024-09-29T13:30:00.5-05:30": "2024-09-29T13:30:00-05:30",
		"2024-09-29T13:30:00+05":      "2024-09-29T13:30:00+05:00",
		"2024-09-29T3:30:00+05":       "2024-09-29T03:30:00+05:00",
	}
	for in, want := range good {
		ts, err := ParseTimestamp(in)
		if err != nil {
			t.Errorf("ParseTimestamp(%q): %v", in, err)
			continue
		}
		if got := NormalizeTimestamp(ts); got != want {
			t.Errorf("ParseTimestamp(%q) = %s, want %s", in, got, want)
		}
	}
	for _, in := range []string{"", "hello", "2024-09-29", "2024-13-01T00:00Z", "2024-02-30T00:00Z", "2024-09-29T13:30:00X", "2024-09-29T13:30:00+25:00", "2024-09-29T13:30:00Zjunk"} {
		if _, err := ParseTimestamp(in); err == nil {
			t.Errorf("ParseTimestamp(%q) succeeded, want error", in)
		}
	}
}
