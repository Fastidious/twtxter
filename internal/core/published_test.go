package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/fetch"
	"git.mills.io/fastidious/twtxter/internal/fetch/fetchtest"
)

const publishedFeed = "# nick = alice\n# follow = bob https://bob.example/twtxt.txt\n\n2026-01-01T00:00:00Z\thello\n2026-01-02T00:00:00Z\tworld\n"

// Only a clean "not found" (or an empty file) is Missing: anything that
// might hide a published feed is Unreachable.
func TestFetchPublished(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed.txt":
			fmt.Fprint(w, publishedFeed)
		case "/empty.txt":
		case "/page.html":
			fmt.Fprint(w, "<!doctype html>\n<html><body>Sign in</body></html>\n")
		case "/gone.txt":
			w.WriteHeader(http.StatusGone)
		case "/forbidden.txt":
			w.WriteHeader(http.StatusForbidden)
		case "/broken.txt":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	gem := fetchtest.NewGemini(t, func(path string) (int, string, string) {
		switch path {
		case "/twtxt.txt":
			return 20, "text/plain", publishedFeed
		case "/gone.txt":
			return 52, "Gone", ""
		case "/busy.txt":
			return 41, "Server unavailable", ""
		}
		return 51, "Not found", ""
	})
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	f := fetch.New(5*time.Second, 1<<20)
	for _, tc := range []struct {
		url  string
		want PublishedState
	}{
		{srv.URL + "/feed.txt", Found},
		{srv.URL + "/missing.txt", Missing},
		{srv.URL + "/gone.txt", Missing},
		{srv.URL + "/empty.txt", Missing},
		{srv.URL + "/page.html", Unreachable},
		{srv.URL + "/forbidden.txt", Unreachable},
		{srv.URL + "/broken.txt", Unreachable},
		{closed.URL + "/twtxt.txt", Unreachable},
		{gem.URL + "/twtxt.txt", Found},
		{gem.URL + "/missing.txt", Missing},
		{gem.URL + "/gone.txt", Missing},
		{gem.URL + "/busy.txt", Unreachable},
	} {
		p := FetchPublished(context.Background(), f, tc.url, "test")
		if p.State != tc.want {
			t.Errorf("%s: state %d (%v), want %d", tc.url, p.State, p.Err, tc.want)
			continue
		}
		if p.State == Found {
			if string(p.Body) != publishedFeed || Entries(p.Feed) != 3 {
				t.Errorf("%s: body %q, %d entries", tc.url, p.Body, Entries(p.Feed))
			}
		} else if p.Err == nil {
			t.Errorf("%s: no reason given", tc.url)
		}
	}
}

// publish runs a hook that leaves a marker, and reports whether it ran.
func (fx *fixture) publish(ch Change) (HookResult, bool) {
	fx.t.Helper()
	marker := filepath.Join(fx.dir, "published")
	os.Remove(marker)
	res := fx.svc.RunHookWith(context.Background(), `touch "$TWTXTER_FEED_DIR/published"`, 5*time.Second, ch)
	_, err := os.Stat(marker)
	return res, err == nil
}

func (fx *fixture) writeFeed(twts int) {
	fx.t.Helper()
	var b strings.Builder
	b.WriteString("# nick = me\n\n")
	for i := range twts {
		fmt.Fprintf(&b, "2026-01-01T00:%02d:00Z\ttwt %d\n", i, i)
	}
	if err := os.WriteFile(fx.svc.Cfg.Me.FeedFile, []byte(b.String()), 0o644); err != nil {
		fx.t.Fatal(err)
	}
}

// A publish that would replace the published feed with a much smaller one
// is held back, unless confirmed.
func TestSafetyCheck(t *testing.T) {
	fx := newFixture(t)
	fx.svc.setPublishedEntries(100)
	fx.writeFeed(3)

	res, ran := fx.publish(Change{Action: "post"})
	var shrink *ShrinkError
	if !errors.As(res.Err, &shrink) || shrink.Was != 100 || shrink.Now != 3 || ran {
		t.Fatalf("shrinking publish: err %v, hook ran %v", res.Err, ran)
	}
	if n, _ := fx.svc.publishedEntries(); n != 100 {
		t.Errorf("record changed to %d by a held-back publish", n)
	}

	res, ran = fx.publish(Change{Action: "post", Confirmed: true})
	if res.Err != nil || !ran {
		t.Fatalf("confirmed publish: err %v, hook ran %v", res.Err, ran)
	}
	if n, _ := fx.svc.publishedEntries(); n != 3 {
		t.Errorf("record = %d after publishing 3 entries", n)
	}

	// Small drops are ordinary deletes and unfollows.
	fx.svc.setPublishedEntries(7)
	if res, ran := fx.publish(Change{Action: "delete"}); res.Err != nil || !ran {
		t.Errorf("dropping 4 of 7 entries was held back: %v", res.Err)
	}
}

// With no record of a publish (a new machine), the published feed is
// fetched once to compare with; if it can't be, publishing goes ahead.
func TestSafetyCheckFetchesPublishedOnce(t *testing.T) {
	fx := newFixture(t)
	var big strings.Builder
	for i := range 20 {
		fmt.Fprintf(&big, "2025-01-01T00:%02d:00Z\told %d\n", i, i)
	}
	fx.serve("/me.txt", big.String())
	fx.svc.Cfg.Me.URL = fx.url("/me.txt")
	fx.writeFeed(1)

	res, ran := fx.publish(Change{Action: "post"})
	var shrink *ShrinkError
	if !errors.As(res.Err, &shrink) || shrink.Was != 20 || ran {
		t.Fatalf("publish over a 20-twt feed: err %v, hook ran %v", res.Err, ran)
	}
	// The count is kept: no second fetch.
	fx.serve("/me.txt", "")
	if res, _ := fx.publish(Change{Action: "post"}); !errors.As(res.Err, &shrink) {
		t.Errorf("second publish not held back: %v", res.Err)
	}

	// Nothing published, or no way to tell: go ahead.
	fx.svc.Cfg.Me.URL = fx.url("/nothing.txt")
	if res, ran := fx.publish(Change{Action: "post"}); res.Err != nil || !ran {
		t.Fatalf("first publish of a new feed: err %v, hook ran %v", res.Err, ran)
	}
	if n, ok := fx.svc.publishedEntries(); !ok || n != 1 {
		t.Errorf("record = %d, %v after the first publish", n, ok)
	}
}

// Archiving old twts isn't losing them.
func TestSafetyCheckCountsArchives(t *testing.T) {
	fx := newFixture(t) // archive.max_twts = 10, keep = 3
	fx.svc.Cfg.Me.URL = fx.url("/twtxt.txt")
	fx.svc.setPublishedEntries(0)
	ctx := context.Background()
	for i := range 11 {
		if _, err := fx.svc.Post(ctx, fmt.Sprintf("twt %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if res, _ := fx.publish(Change{Action: "post"}); res.Err != nil {
		t.Fatal(res.Err)
	}
	name, path := fx.svc.PendingArchive()
	fx.serve("/"+name, read(t, path))
	ch, err := fx.svc.FinishArchive(ctx)
	if err != nil || ch.Action != "archive" {
		t.Fatalf("finish archive: %+v %v", ch, err)
	}
	res, ran := fx.publish(ch)
	if res.Err != nil || !ran {
		t.Fatalf("publish after archiving: err %v, hook ran %v", res.Err, ran)
	}
	if n, _ := fx.svc.publishedEntries(); n != 11 {
		t.Errorf("record = %d, want 11 (3 in the feed, 8 in its archive)", n)
	}
}

// Only setup creates the feed file: a change never starts one from nothing.
func TestChangeNeedsFeedFile(t *testing.T) {
	fx := newFixture(t)
	os.Remove(fx.svc.Cfg.Me.FeedFile)
	if _, err := fx.svc.Post(context.Background(), "hello"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("post without a feed file: %v", err)
	}
	if _, err := os.Stat(fx.svc.Cfg.Me.FeedFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("feed file created: %v", err)
	}
}
