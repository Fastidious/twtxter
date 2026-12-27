package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/pod/podtest"
	"git.mills.io/fastidious/twtxter/internal/ui"
)

func TestReleaseVersion(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"v0.1.1", "0.1.1", true},
		{"v1.2.3-rc.1", "1.2.3-rc.1", true},
		{"v0.1.1-0.20261202010023-0f99e0f7e878", "", false},
		{"v0.1.1-0.20261202010023-0f99e0f7e878+dirty", "", false},
		{"v0.1.0+dirty", "", false},
		{"(devel)", "", false},
		{"", "", false},
	} {
		if got, ok := releaseVersion(tc.in); got != tc.want || ok != tc.ok {
			t.Errorf("releaseVersion(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// Which account opens: the one asked for, else the last one used that's
// still there, but never a local feed that's on a pod.
func TestChooseAccount(t *testing.T) {
	dir := t.TempDir()
	p := &program{paths: config.Paths{ConfigFile: filepath.Join(dir, "config.toml"), DataDir: filepath.Join(dir, "data")}}
	onPod := podtest.New("ada")
	defer onPod.Close()
	var body atomic.Value
	var hits atomic.Int64
	body.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/twtxt.txt" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body.Load())
	}))
	defer srv.Close()
	u := srv.URL + "/twtxt.txt"
	feed := "# nick = ada\n# url = " + u + "\n# url = " + onPod.URL + "/~ada/twtxt.txt\n2026-12-01T10:00:00Z\thello\n"
	body.Store(feed)
	me := config.Me{Nick: "ada", URL: u, FeedFile: filepath.Join(dir, "twtxt.txt")}
	if err := os.WriteFile(me.FeedFile, []byte(feed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteNew(p.paths.ConfigFile, me, ""); err != nil {
		t.Fatal(err)
	}
	choose := func(sw ui.Switch) (string, string, bool, error) {
		t.Helper()
		cfg, _, err := config.Load(p.paths.ConfigFile)
		if err != nil {
			t.Fatal(err)
		}
		list, _ := cfg.Accounts()
		acc, refused, ok, err := p.choose(cfg, list, sw)
		if !ok {
			return "", strings.Join(refused, "|"), ok, err
		}
		return acc.Name(), strings.Join(refused, "|"), ok, err
	}
	remember := func(name string) {
		t.Helper()
		if err := config.Remember(p.paths.DataDir, p.paths.ConfigFile, name); err != nil {
			t.Fatal(err)
		}
	}

	// Published by its owner only: it opens.
	if name, refused, ok, err := choose(ui.Switch{}); name != config.LocalName || refused != "" || !ok || err != nil {
		t.Fatalf("a local feed: %q %q %v %v", name, refused, ok, err)
	}
	// The same one, on a pod nobody connected to: there's none to open.
	onPod.Serve("ada", feed)
	host := pod.Host(onPod.URL)
	if name, refused, ok, err := choose(ui.Switch{}); ok || !strings.Contains(refused, "is on "+host) || err != nil {
		t.Errorf("on a pod: %q %q %v %v", name, refused, ok, err)
	}
	var e *core.PodFeedError
	if _, _, ok, err := choose(ui.Switch{Account: "local"}); ok || !errors.As(err, &e) {
		t.Errorf("asked for: %v %v", ok, err)
	}
	// Opened last, it opens without a look, and so when just looked at.
	remember(config.LocalName)
	hits.Store(0)
	if name, _, _, err := choose(ui.Switch{}); name != config.LocalName || hits.Load() != 0 || err != nil {
		t.Errorf("used last: %q, %d requests, %v", name, hits.Load(), err)
	}
	remember("someone@else.example")
	if name, _, _, err := choose(ui.Switch{Account: "local", Checked: true}); name != config.LocalName || hits.Load() != 0 || err != nil {
		t.Errorf("looked at: %q, %d requests, %v", name, hits.Load(), err)
	}

	// Another local feed opens instead, if there's one.
	other, err := config.AddLocal(p.paths.ConfigFile, config.Me{Nick: "bea", URL: srv.URL + "/bea.txt", FeedFile: filepath.Join(dir, "bea", "twtxt.txt")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if name, refused, ok, err := choose(ui.Switch{}); name != other.Name() || !strings.Contains(refused, "is on "+host) || !ok || err != nil {
		t.Errorf("another local feed: %q %q %v %v", name, refused, ok, err)
	}
	if err := config.RemoveLocal(p.paths.ConfigFile, other); err != nil {
		t.Fatal(err)
	}

	// With pod accounts, one of those opens instead, and it says why.
	for _, n := range []string{"ada", "eve"} {
		if err := config.AddPod(p.paths.ConfigFile, config.Pod{URL: "https://pod.example", Nick: n}); err != nil {
			t.Fatal(err)
		}
	}
	if name, refused, ok, err := choose(ui.Switch{}); name != "ada@pod.example" || !strings.Contains(refused, "is on "+host) || !ok || err != nil {
		t.Errorf("instead of the local feed: %q %q %v %v", name, refused, ok, err)
	}
	remember("eve@pod.example")
	if name, _, _, _ := choose(ui.Switch{}); name != "eve@pod.example" {
		t.Errorf("used last: %q", name)
	}
	if name, _, _, _ := choose(ui.Switch{Skip: "eve@pod.example"}); name != "ada@pod.example" {
		t.Errorf("but not that one: %q", name)
	}
	if name, _, _, err := choose(ui.Switch{Account: "ada@pod.example"}); name != "ada@pod.example" || err != nil {
		t.Errorf("asked for: %q %v", name, err)
	}
	if _, _, ok, err := choose(ui.Switch{Account: "bob"}); ok || err == nil || !strings.Contains(err.Error(), "eve@pod.example") {
		t.Errorf("no such account: %v %v", ok, err)
	}
	// One whose file is gone is forgotten.
	files, _ := filepath.Glob(filepath.Join(config.AccountsDir(p.paths.ConfigFile), "*.toml"))
	if len(files) != 1 {
		t.Fatalf("account files: %v", files)
	}
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	if name, _, _, err := choose(ui.Switch{}); name != "ada@pod.example" || err != nil {
		t.Errorf("its file is gone: %q %v", name, err)
	}
}
