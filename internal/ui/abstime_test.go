package ui

import (
	"testing"
	"time"
)

// A selected twt's full time is in the reader's zone alone, whatever
// offset the feed wrote: a server stamping in UTC says nothing about
// where the author was.
func TestAbsTimeLocalOnly(t *testing.T) {
	for _, zone := range []*time.Location{time.UTC, time.FixedZone("", 5*3600+1800), time.FixedZone("", -5*3600)} {
		at := time.Date(2026, 12, 16, 0, 30, 0, 0, zone)
		want := at.Local().Format("Mon Jan 2 2006 15:04")
		if got := absTime(at); got != want {
			t.Errorf("absTime(%s) = %q, want %q", at.Format(time.RFC3339), got, want)
		}
	}
}
