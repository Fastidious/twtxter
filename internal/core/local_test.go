package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

func TestParsePasswd(t *testing.T) {
	got := parsePasswd([]byte(`root:x:0:0:root:/root:/bin/bash
www-data:x:33:33:www-data:/var/www:/usr/sbin/nologin
nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin
ann:x:1001:1001:Ann,,,:/home/ann:/bin/bash
Bad:x:1002:1002::/home/Bad:/bin/sh
../x:x:1003:1003::/tmp:/bin/sh
bob:x:1004:1004::/srv/home/bob:/bin/sh
ann:x:1005:1005::/home/ann2:/bin/sh
short:x:1006
nohome:x:1007:1007:::/bin/sh
`))
	var names []string
	for _, a := range got {
		names = append(names, fmt.Sprintf("%s=%d:%s", a.Name, a.UID, a.Home))
	}
	if s := strings.Join(names, " "); s != "ann=1001:/home/ann bob=1004:/srv/home/bob" {
		t.Errorf("accounts = %s", s)
	}
}

// localServer is a fixture on a server with a system file: ann and bob
// have feeds, carl's is empty, dan has none.
type localServer struct {
	*fixture
	homes string
	sys   *config.System
}

func newLocalServer(t *testing.T) *localServer {
	fx := newFixture(t)
	ls := &localServer{fixture: fx, homes: t.TempDir()}
	ls.sys = &config.System{Path: "/etc/twtxter.conf", Me: config.Me{
		Nick:     "%user",
		FeedFile: "%home/public_html/twtxt.txt",
		URL:      fx.url("/~%user/%twtxt"),
	}}
	fx.svc.Cfg.System = ls.sys
	var passwd strings.Builder
	for i, name := range []string{"ann", "bob", "carl", "dan"} {
		fmt.Fprintf(&passwd, "%s:x:%d:%d::%s:/bin/sh\n", name, 1001+i, 1001+i, filepath.Join(ls.homes, name))
		if err := os.MkdirAll(filepath.Join(ls.homes, name, "public_html"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := readPasswd
	readPasswd = func(context.Context) ([]byte, error) { return []byte(passwd.String()), nil }
	t.Cleanup(func() { readPasswd = old })
	recent := twtxt.FormatTimestamp(time.Now().Add(-time.Hour).UTC())
	older := twtxt.FormatTimestamp(time.Now().Add(-2 * time.Hour).UTC())
	ls.feed("ann", "# nick = annie\n"+recent+"\thi from ann\n")
	ls.feed("bob", older+"\thi from bob\n")
	ls.feed("carl", "")
	return ls
}

// feed writes an account's feed file and serves it.
func (ls *localServer) feed(user, body string) {
	if err := os.WriteFile(filepath.Join(ls.homes, user, "public_html", "twtxt.txt"), []byte(body), 0o644); err != nil {
		ls.t.Fatal(err)
	}
	ls.serve("/~"+user+"/twtxt.txt", body)
}

func TestLocalFeeds(t *testing.T) {
	ls := newLocalServer(t)
	ls.svc.Cfg.Discovery.MaxPeekFeeds = 0 // this server's feeds don't count
	ls.sync(false)

	ix := ls.index()
	if !ix.Local || ix.LocalHost != strings.TrimPrefix(ls.srv.URL, "http://") {
		t.Errorf("local=%v host=%q", ix.Local, ix.LocalHost)
	}
	var got []string
	for _, tw := range ix.Community() {
		got = append(got, tw.Text)
	}
	if s := strings.Join(got, "|"); s != "hi from ann|hi from bob" {
		t.Errorf("community = %s", s)
	}
	if len(ix.Timeline()) != 0 {
		t.Errorf("timeline has %d twts of feeds you don't follow", len(ix.Timeline()))
	}
	sugg := ix.Suggestions()
	if len(sugg) != 2 || sugg[0].Nick != "annie" || sugg[1].Nick != "bob" || !sugg[0].Local || !sugg[1].Local {
		for _, s := range sugg {
			t.Logf("%+v", *s)
		}
		t.Fatalf("suggestions wrong")
	}
	// Fetched on the sync interval, not the peek interval.
	ann := sugg[0].Feed
	if wait := time.Until(ann.NextFetch); wait > ls.svc.Cfg.Sync.Interval.Duration || wait < ls.svc.Cfg.Sync.Interval.Duration-time.Minute {
		t.Errorf("ann's next fetch in %v", wait)
	}

	// Following ann takes her out of Discover, not out of the Local view.
	if _, err := ls.svc.Follow(context.Background(), "ann", ann.URL); err != nil {
		t.Fatal(err)
	}
	ix = ls.index()
	if sugg := ix.Suggestions(); len(sugg) != 1 || sugg[0].Nick != "bob" {
		t.Errorf("suggestions after following ann: %d", len(sugg))
	}
	if len(ix.Community()) != 2 || len(ix.Timeline()) != 1 {
		t.Errorf("community %d, timeline %d", len(ix.Community()), len(ix.Timeline()))
	}

	// bob's feed is gone: so is his peek feed.
	os.Remove(filepath.Join(ls.homes, "bob", "public_html", "twtxt.txt"))
	if err := ls.svc.syncLocal(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if f, _ := ls.svc.Store.FeedByURL(ls.url("/~bob/twtxt.txt")); f != nil {
		t.Errorf("bob's feed is still there: %+v", f)
	}
	if f, _ := ls.svc.Store.FeedByURL(ann.URL); f == nil || f.Kind != store.KindFollow {
		t.Errorf("ann's feed: %+v", f)
	}
}

// discovery.local off, or no system file: nothing local.
func TestLocalOff(t *testing.T) {
	for _, off := range []func(*localServer){
		func(ls *localServer) { ls.svc.Cfg.Discovery.Local = false },
		func(ls *localServer) { ls.svc.Cfg.System = nil },
		func(ls *localServer) { ls.svc.Cfg.System = &config.System{Path: "/etc/twtxter.conf"} },
	} {
		ls := newLocalServer(t)
		off(ls)
		ls.sync(false)
		ix := ls.index()
		if ix.Local || len(ix.Community()) != 0 || len(ix.Suggestions()) != 0 {
			t.Errorf("local=%v community=%d suggestions=%d", ix.Local, len(ix.Community()), len(ix.Suggestions()))
		}
	}
}

// With discovery.peek off, this server's feeds are still fetched.
func TestLocalWithoutPeeks(t *testing.T) {
	ls := newLocalServer(t)
	ls.svc.Cfg.Discovery.Peek = false
	ls.sync(false)
	if n := len(ls.index().Community()); n != 2 {
		t.Errorf("community has %d twts", n)
	}
}

// A feed you don't follow is local only by the URL it's fetched from, not
// by one it names itself by.
func TestLocalOf(t *testing.T) {
	urls := map[string]serverFeed{"https://example.com/~ann/twtxt.txt": {URL: "https://example.com/~ann/twtxt.txt", User: "ann"}}
	claims := twtxt.Metadata{Fields: []twtxt.Field{{Key: "url", Value: "https://example.com/~ann/twtxt.txt"}}}
	for _, tc := range []struct {
		f    store.Feed
		want bool
	}{
		{store.Feed{URL: "https://EXAMPLE.com/~ann/twtxt.txt", Kind: store.KindPeek}, true},
		{store.Feed{URL: "https://evil.example/twtxt.txt", Kind: store.KindPeek, Meta: claims}, false},
		{store.Feed{URL: "http://example.com/~ann/twtxt.txt", Kind: store.KindFollow, Meta: claims}, true},
		{store.Feed{URL: "https://example.com/~bob/twtxt.txt", Kind: store.KindFollow}, false},
	} {
		if lf, ok := localOf(urls, &tc.f); ok != tc.want || ok && lf.User != "ann" {
			t.Errorf("%s (%s): %v %+v", tc.f.URL, tc.f.Kind, ok, lf)
		}
	}
}

func TestLocalHost(t *testing.T) {
	for tmpl, want := range map[string]string{
		"https://example.com/~%user/%twtxt":              "example.com",
		"https://%user.example.org/twtxt.txt":            "example.org",
		"gemini://user@tilde.team:1965/~%user/twtxt.txt": "tilde.team:1965",
	} {
		s := &Service{Cfg: config.Default()}
		s.Cfg.System = &config.System{Me: config.Me{FeedFile: "/x", URL: tmpl}}
		if got := s.LocalHost(); got != want {
			t.Errorf("%s: %q, want %q", tmpl, got, want)
		}
	}
}
