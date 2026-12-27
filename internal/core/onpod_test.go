package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/pod/podtest"
	"git.mills.io/fastidious/twtxter/internal/store"
)

func TestPodCheck(t *testing.T) {
	ctx := context.Background()
	p := podtest.New("ada")
	defer p.Close()
	// ada.example serves ada's feed: the pod's file, or one of its own.
	var own atomic.Value
	own.Store("")
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b := own.Load().(string); b != "" {
			fmt.Fprint(w, b)
			return
		}
		res, err := http.Get(p.URL + "/~ada/twtxt.txt")
		if err != nil {
			t.Error(err)
			return
		}
		defer res.Body.Close()
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	defer site.Close()
	domain := site.URL + "/twtxt.txt"
	onPod := p.URL + "/~ada/twtxt.txt"
	feed := "# nick = ada\n# url = " + domain + "\n# url = " + onPod + "\n2026-12-01T10:00:00Z\thello\n"
	p.Serve("ada", feed)

	dir := t.TempDir()
	check := NewPodCheck(dir, nil, fetch.New(5*time.Second, 1<<20), "test")
	host := pod.Host(p.URL)
	for _, u := range []string{domain, onPod} {
		e := check.Find(ctx, u)
		if e == nil || e.Host != host || e.Account != "" || !strings.Contains(e.Error(), "is on "+host) || !strings.Contains(e.Error(), "connect to that pod") {
			t.Errorf("%s: %v", u, e)
		}
	}
	// The second address asked about counts too.
	if e := check.Find(ctx, "https://me.example.invalid/twtxt.txt", domain); e == nil {
		t.Error("only the first address was looked at")
	}

	// It left the pod, which still has the account, and still names it.
	own.Store(feed + "2026-12-02T10:00:00Z\tmoved\n")
	if e := check.Find(ctx, domain); e != nil {
		t.Errorf("a feed that moved away: %v", e)
	}
	own.Store(feed)
	p.Serve("ada", "")
	if e := check.Find(ctx, domain); e != nil {
		t.Errorf("a feed the pod no longer has: %v", e)
	}
	// Someone's feed on a shared server: the same path, but not a pod.
	tilde := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/~ann/twtxt.txt" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, "# nick = ann\n2026-12-01T10:00:00Z\thi\n")
	}))
	defer tilde.Close()
	if e := check.Find(ctx, tilde.URL+"/~ann/twtxt.txt"); e != nil {
		t.Errorf("a feed on a shared server: %v", e)
	}
	// Nobody answers: it can't tell.
	p.Serve("ada", feed)
	own.Store("")
	site.Close()
	if e := check.Find(ctx, domain); e != nil {
		t.Errorf("offline: %v", e)
	}

	// An account connected here says so without asking.
	account := config.Account{Pod: config.Pod{URL: p.URL, Nick: "ada"}}
	st, err := store.Open(pod.HomeOf(dir, p.URL, "ada").DB())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyPod(ctx, store.PodPage{Feeds: []pod.Feed{{ID: 1, URL: onPod, HashURL: domain, Nick: "ada", Sub: "own"}}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	p.Close()
	check = NewPodCheck(dir, []config.Account{account, {Me: config.Me{Nick: "me"}}}, nil, "test")
	for _, u := range []string{domain, onPod} {
		if e := check.Connected(u); e == nil || e.Account != account.Name() || !strings.Contains(e.Error(), "open "+account.Name()) {
			t.Errorf("connected, %s: %v", u, e)
		}
	}
	if e := check.Connected("https://me.example/twtxt.txt", ""); e != nil {
		t.Errorf("another feed: %v", e)
	}
	// Looking at a data folder doesn't make one.
	NewPodCheck(filepath.Join(dir, "none"), []config.Account{account}, nil, "test")
	if _, err := os.Stat(filepath.Join(dir, "none")); err == nil {
		t.Error("the check made a database")
	}
}

func TestLocalURLs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "twtxt.txt")
	me := config.Me{URL: "https://new.example/twtxt.txt", FeedFile: file}
	if got := LocalURLs(me); len(got) != 1 {
		t.Errorf("without a file: %v", got)
	}
	if err := os.WriteFile(file, []byte("# url = https://old.example/twtxt.txt\n# url = https://pod.example/~me/twtxt.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(LocalURLs(me), " "); got != "https://new.example/twtxt.txt https://old.example/twtxt.txt" {
		t.Errorf("with one: %s", got)
	}
}

// Another local feed takes the place of the one before: what that one had
// waiting isn't published as this one.
func TestStartFresh(t *testing.T) {
	e := newFixture(t)
	ctx := context.Background()
	if _, err := e.svc.SyncOwn(ctx); err != nil {
		t.Fatal(err)
	}
	e.svc.Cfg.Publish.Delay, e.svc.Cfg.Publish.DelayFor = true, config.Duration{Duration: time.Minute}
	if _, ok := e.svc.HoldChange(Change{Action: "post", Hash: "abc"}, time.Now()); !ok {
		t.Fatal("nothing waits")
	}
	e.svc.setUnpublished(true)
	// Set up again, it's the same feed: nothing is lost.
	if err := e.svc.StartFresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.svc.Holding(); !ok || !e.svc.Unpublished() {
		t.Error("it forgot its own")
	}
	e.svc.Cfg.Me.URL = "https://new.example/twtxt.txt"
	if err := e.svc.StartFresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.svc.Holding(); ok || e.svc.Unpublished() {
		t.Error("it still waits")
	}
	if own, err := e.svc.Store.Feeds(store.KindOwn); len(own) != 1 || own[0].URL != e.svc.Cfg.Me.URL || err != nil {
		t.Errorf("your feeds: %+v %v", own, err)
	}
}
