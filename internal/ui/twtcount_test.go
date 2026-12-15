package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/media"
)

// A profile counts its twts in words that agree: "1 twt", "2 twts".
func TestProfileCardTwtCount(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	one := false
	for _, f := range h.app.ix.Feeds {
		card := ansi.Strip(h.app.profileCard(f, 160, false))
		if len(h.app.ix.FeedTwts(f.ID)) == 1 {
			one = true
			if !strings.Contains(card, "1 twt ·") && !strings.Contains(card, "1 twt\n") {
				t.Errorf("%s has one twt:\n%s", f.URL, card)
			}
		}
		if strings.Contains(card, " 1 twts") {
			t.Errorf("%s:\n%s", f.URL, card)
		}
	}
	if !one {
		t.Fatal("no feed with one twt to check")
	}
}
