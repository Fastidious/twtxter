package core

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// A followed feed's first fetch brings its history, not news: only recent
// replies to you and mentions of you start unread. What it posts later is
// news as usual.
func TestFollowBacklogStartsRead(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	mine, err := fx.svc.Post(ctx, "what is everyone reading?")
	if err != nil {
		t.Fatal(err)
	}
	me := fx.svc.Cfg.Me.URL
	ago := func(d time.Duration) string { return twtxt.FormatTimestamp(time.Now().Add(-d).UTC()) }
	const day = 24 * time.Hour
	joe := fx.url("/joe.txt")
	backlog := "# nick = joe\n\n" +
		ago(30*day) + "\tan old twt\n" +
		ago(30*day) + "\t@<me " + me + "> an old mention\n" +
		ago(day) + "\tyesterday's twt\n" +
		ago(day) + "\t@<me " + me + "> a recent mention\n" +
		ago(2*time.Hour) + "\t(#" + mine.Hash + ") a recent reply\n"
	fx.serve("/joe.txt", backlog)
	if _, err := fx.svc.Follow(ctx, "joe", joe); err != nil {
		t.Fatal(err)
	}
	f, err := fx.svc.Store.FeedByURL(joe)
	if err != nil {
		t.Fatal(err)
	}

	// The twts still count as new, so the timeline fills in as it syncs.
	news := 0
	for _, ev := range fx.sync(false) {
		if ev.Feed != nil && ev.Feed.ID == f.ID {
			news += len(ev.New)
		}
	}
	if news != 5 {
		t.Errorf("first fetch reported %d new twts, want 5", news)
	}
	// unread lists the unread twts by how their text ends.
	unread := func(endings ...string) []string {
		var got []string
		for _, tw := range fx.index().FeedTwts(f.ID) {
			if tw.Read {
				continue
			}
			for _, e := range endings {
				if strings.HasSuffix(tw.Text, e) {
					got = append(got, e)
				}
			}
		}
		slices.Sort(got)
		return got
	}
	all := []string{"an old twt", "an old mention", "yesterday's twt", "a recent mention", "a recent reply", "the latest twt"}
	if got := unread(all...); !slices.Equal(got, []string{"a recent mention", "a recent reply"}) {
		t.Errorf("unread after the first fetch: %q", got)
	}

	fx.serve("/joe.txt", backlog+ago(0)+"\tthe latest twt\n")
	fx.sync(true)
	if got := unread(all...); !slices.Equal(got, []string{"a recent mention", "a recent reply", "the latest twt"}) {
		t.Errorf("unread after a later fetch: %q", got)
	}
}
