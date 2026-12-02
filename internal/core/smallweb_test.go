package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/fetch"
	"git.mills.io/fastidious/twtxter/internal/fetch/fetchtest"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// Feeds on Gemini and Gopher are followed, synced and threaded like any
// other, and a Gemini capsule whose certificate changes is paused until the
// user trusts the new one.
func TestGeminiAndGopherFeeds(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()

	var capsule atomic.Value
	capsule.Store("# nick = cap\n2025-02-01T10:00:00Z\tHello from Geminispace\n")
	gem := fetchtest.NewGemini(t, func(path string) (int, string, string) {
		if path == "/twtxt.txt" {
			return 20, "text/plain", capsule.Load().(string)
		}
		return 51, "Not found", ""
	})
	capURL := gem.URL + "/twtxt.txt"
	capHash, _ := twtxt.Hash(capURL, mustTS(t, "2025-02-01T10:00:00Z"), "Hello from Geminispace")
	hole := fetchtest.NewGopher(t, func(sel string) string {
		return "# nick = hole\n2025-02-01T11:00:00Z\t(#" + capHash + ") Hi from Gopherspace\r\n.\r\n"
	})
	holeURL := hole.URL + "/0/twtxt.txt"

	for nick, u := range map[string]string{"cap": capURL, "hole": holeURL} {
		if _, err := fx.svc.Follow(ctx, nick, u); err != nil {
			t.Fatalf("follow %s: %v", u, err)
		}
	}
	if _, err := fx.svc.Follow(ctx, "x", "ftp://example.com/twtxt.txt"); err == nil {
		t.Errorf("ftp follow accepted")
	}
	for _, ev := range fx.sync(false) {
		if ev.Err != nil {
			t.Errorf("sync: %v", ev.Err)
		}
	}
	th := fx.index().Thread(capHash)
	if th.Root == nil || th.Size != 2 || len(th.Root.Children) != 1 {
		t.Fatalf("thread across Gemini and Gopher = %+v", th)
	}
	f, _ := fx.svc.Store.FeedByURL(capURL)
	etag := f.ETag
	if etag == "" {
		t.Fatalf("no body tag stored")
	}

	// The capsule gets a new certificate (a new key) long before the
	// pinned one expires: its feed is refused and flagged.
	gem.SetCert(t, time.Now().Add(365*24*time.Hour))
	capsule.Store(capsule.Load().(string) + "2025-02-02T10:00:00Z\tNew twt\n")
	_ = fx.svc.Store.ScheduleNow()
	var refused bool
	for _, ev := range fx.sync(false) {
		refused = refused || (ev.Err != nil && strings.Contains(ev.Err.Error(), "certificate"))
	}
	f, _ = fx.svc.Store.FeedByURL(capURL)
	server := strings.TrimPrefix(gem.URL, "gemini://")
	if !refused || f.CertChange != server || len(fx.index().FeedTwts(f.ID)) != 1 {
		t.Fatalf("changed certificate: refused=%v CertChange=%q", refused, f.CertChange)
	}
	pc, err := fx.svc.Store.PendingPin(server)
	if err != nil || pc.Pending == "" || pc.Pending == pc.Trusted {
		t.Fatalf("pending pin = %+v, %v", pc, err)
	}

	// The pin survives a restart: a new Service on the same store refuses too.
	again := New(fx.svc.Cfg, fx.svc.Store, "test")
	if res := again.Fetcher.Fetch(ctx, fetch.Request{URL: capURL}); !isCertChange(res.Err) {
		t.Errorf("pin not persisted: %v", res.Err)
	}

	// The user trusts it: the feed is due at once and syncs.
	if err := fx.svc.Store.AcceptPin(server, pc.Pending); err != nil {
		t.Fatal(err)
	}
	for _, ev := range fx.sync(false) {
		if ev.Err != nil {
			t.Errorf("sync after trusting: %v", ev.Err)
		}
	}
	f, _ = fx.svc.Store.FeedByURL(capURL)
	if f.CertChange != "" || f.Error != "" || len(fx.index().FeedTwts(f.ID)) != 2 || f.ETag == etag {
		t.Errorf("after trusting: %+v", f)
	}
	if f.Kind != store.KindFollow {
		t.Errorf("kind = %v", f.Kind)
	}
}

func isCertChange(err error) bool {
	var cc *fetch.CertChangedError
	return errors.As(err, &cc)
}
