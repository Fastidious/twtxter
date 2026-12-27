package ui

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/pod/podtest"
	"git.mills.io/fastidious/twtxter/internal/store"
)

// openAlone opens an account as the program does.
func openAlone(paths config.Paths, acc config.Account) (*core.Service, error) {
	cfg, _, err := config.Load(paths.ConfigFile)
	if err != nil {
		return nil, err
	}
	cfg.Use(acc)
	if acc.Local() {
		st, err := store.Open(acc.LocalDB(paths.DataDir))
		if err != nil {
			return nil, err
		}
		return core.New(cfg, st, "test"), nil
	}
	home := pod.HomeOf(paths.DataDir, acc.Pod.URL, acc.Pod.Nick)
	token, err := home.Token()
	if err != nil {
		return nil, err
	}
	st, err := store.Open(home.DB())
	if err != nil {
		return nil, err
	}
	return core.NewOnPod(cfg, st, pod.New(acc.Pod.URL, token, "test"), "test"), nil
}

// addPod connects another account, on a pod of its own, who follows bob.
func addPod(t *testing.T, paths config.Paths, nick string) (p *podtest.Pod, bob int64) {
	t.Helper()
	p = podtest.New(nick)
	t.Cleanup(func() { p.CloseClientConnections(); p.Close() })
	bob = p.AddFeed(pod.Feed{Nick: "bob", URL: "https://bob.example/twtxt.txt", Sub: "follow"})
	if err := config.AddPod(paths.ConfigFile, config.Pod{URL: p.URL, Nick: nick}); err != nil {
		t.Fatal(err)
	}
	if err := pod.HomeOf(paths.DataDir, p.URL, nick).SaveToken(podtest.Token); err != nil {
		t.Fatal(err)
	}
	return p, bob
}

// hear takes the other accounts' news as it comes, until ok.
func (h *harness) hear(what string, ok func() bool) {
	h.t.Helper()
	late := time.After(10 * time.Second)
	for !ok() {
		got := make(chan otherMsg, 1)
		go func() {
			if m, ok := h.app.waitOther()().(otherMsg); ok {
				got <- m
			}
		}()
		select {
		case m := <-got:
			h.app.Update(m)
		case <-late:
			h.t.Fatalf("never heard of %s\n%s", what, h.screen())
		}
	}
}

func soonOthers(t *testing.T) {
	orig := othersWait
	othersWait = 0
	t.Cleanup(func() { othersWait = orig })
}

// The accounts that aren't open sync too: the status bar, the picker and
// the palette say what's new there, and mentions notify.
func TestOtherAccounts(t *testing.T) {
	soonOthers(t)
	h := newPodHarness(t)
	a := h.app
	eve, bob := addPod(t, a.paths, "eve")
	host := pod.Host(eve.URL)
	eve.AddTwt(bob, minutesAgo(20), "one")
	eve.AddTwt(bob, minutesAgo(10), "two")
	// A local feed whose file isn't there, and a pod account nobody is
	// connected to.
	if err := config.AddPod(a.cfg.Path, config.Pod{URL: "https://gone.example", Nick: "zoe"}); err != nil {
		t.Fatal(err)
	}
	if a.elsewhere() != "" {
		t.Error("it says something before it knows")
	}
	var mu sync.Mutex
	var services []*core.Service
	a.openOther = func(acc config.Account) (*core.Service, error) {
		svc, err := openAlone(a.paths, acc)
		if err != nil {
			t.Errorf("%s: %v", acc.Label(), err)
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		services = append(services, svc)
		return svc, nil
	}
	a.ix = nil // as when it opens
	h.reindex()
	if len(a.others) != 2 || a.otherNamed("zoe@gone.example") != nil {
		t.Fatalf("watching %d accounts", len(a.others))
	}
	acc := a.otherNamed("eve@" + host).acc
	h.hear("eve's twts", func() bool { n, _ := a.toRead(acc); return n == 2 })
	h.hear("the missing file", func() bool { return a.otherNamed("local").at.Missing })
	if s := statusLine(h.screen()); !strings.Contains(s, "2 unread elsewhere (a)") {
		t.Errorf("status bar: %s", s)
	}
	if len(a.toasts) != 0 {
		t.Errorf("toasts for what was there: %s", h.toastText())
	}

	eve.AddTwt(bob, minutesAgo(1), "@<eve "+eve.URL+"/~eve/twtxt.txt> hello")
	h.hear("the mention", func() bool { _, m := a.toRead(acc); return m == 1 })
	if want := "eve@" + host + ": @bob mentioned you"; h.toastText() != want {
		t.Errorf("toasts %q, want %q", h.toastText(), want)
	}
	a.toasts = nil
	if s := statusLine(h.screen()); !strings.Contains(s, "3 unread, 1 mention elsewhere (a)") {
		t.Errorf("status bar: %s", s)
	}
	h.key("a")
	s := h.dump("accounts-unread")
	for _, want := range []string{"2 eve@" + host + "  3 unread, 1 mention", ": the file is missing"} {
		if !strings.Contains(strings.Join(strings.Fields(s), " "), strings.Join(strings.Fields(want), " ")) {
			t.Errorf("no %q in the picker:\n%s", want, s)
		}
	}
	h.key("esc")
	if !slices.ContainsFunc(a.paletteEntries(), func(e paletteEntry) bool { return e.label == "Switch to eve@"+host+" (3 unread, 1 mention)" }) {
		t.Error("the palette doesn't say it")
	}
	// The mention isn't told twice, and the open account's own count is
	// apart.
	if n, m := a.toRead(a.account()); n != 0 || m != 0 {
		t.Errorf("the open account has %d, %d", n, m)
	}

	// Its pod disconnects it: the count stays, and the picker says so.
	eve.Revoke()
	h.hear("eve being disconnected", func() bool { return a.otherNamed("eve@" + host).at.Lost })
	h.key("a")
	if s := h.screen(); !strings.Contains(s, "disconnected: open it to connect again") {
		t.Errorf("picker:\n%s", s)
	}
	h.key("esc")

	// Closing waits for them.
	others := a.others
	a.Close()
	for _, o := range others {
		select {
		case <-o.done:
		default:
			t.Errorf("%s is still open", o.acc.Label())
		}
	}
	for _, svc := range services {
		if _, err := svc.Store.Feeds(); err == nil {
			t.Error("its database is still open")
		}
	}
}

// What doesn't fit in the status bar is the number of feeds, not what's
// new elsewhere.
func TestElsewhereFits(t *testing.T) {
	h := newPodHarness(t)
	h.sync()
	h.app.others = []*other{{at: core.Watched{Unread: 14}, stop: func() {}, done: make(chan struct{})}}
	close(h.app.others[0].done)
	for w, feeds := range map[int]bool{160: true, 120: false} {
		h.size(w, 40)
		s := statusLine(h.screen())
		if !strings.Contains(s, "14 unread elsewhere (a)") || strings.Contains(s, "1 feeds") != feeds {
			t.Errorf("at %d wide: %s", w, s)
		}
		if got := ansi.StringWidth(s); got > w {
			t.Errorf("at %d wide it takes %d", w, got)
		}
	}
}

func TestStopWatching(t *testing.T) {
	soonOthers(t)
	h := newPodHarness(t)
	a := h.app
	eve, _ := addPod(t, a.paths, "eve")
	name := "eve@" + pod.Host(eve.URL)
	a.openOther = func(acc config.Account) (*core.Service, error) {
		if acc.Local() {
			return nil, errors.New("no")
		}
		return openAlone(a.paths, acc)
	}
	a.watchOthers()
	o := a.otherNamed(name)
	h.hear("eve", func() bool { return !o.at.Copying })
	if a.watchOthers() != nil || len(a.others) != 2 {
		t.Errorf("asking again: %d accounts", len(a.others))
	}
	// Removed: what it still had to say isn't heard.
	h.key("a", "down", "d")
	c := a.overlays[len(a.overlays)-1].(*confirmOverlay)
	a.overlays = nil
	c.run()
	if a.otherNamed(name) != nil {
		t.Error("still watched")
	}
	select {
	case <-o.done:
	case <-time.After(5 * time.Second):
		t.Fatal("it isn't closed")
	}
	at := core.Watched{Unread: 9, Fresh: []*store.Twt{{Nick: "bob"}}}
	a.Update(otherMsg{o, at})
	if a.elsewhere() != "" || strings.Contains(h.toastText(), "mentioned") {
		t.Errorf("%q, toasts: %s", ansi.Strip(a.elsewhere()), h.toastText())
	}
}

// New sync settings reach the other local feeds.
func TestSyncSettingsReachOthers(t *testing.T) {
	soonOthers(t)
	h := newHarness(t, media.ProtoNone)
	h.size(160, 48)
	a := h.app
	a.cfg.Path = a.paths.ConfigFile
	if err := config.WriteNew(a.cfg.Path, a.cfg.Me, ""); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(a.paths.DataDir, "blog", "twtxt.txt")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("# nick = blog\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.AddLocal(a.cfg.Path, config.Me{Nick: "blog", URL: "https://blog.example/twtxt.txt", FeedFile: file}, ""); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var every []time.Duration
	a.openOther = func(acc config.Account) (*core.Service, error) {
		svc, err := openAlone(a.paths, acc)
		if err != nil {
			t.Errorf("%s: %v", acc.Label(), err)
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		every = append(every, svc.Cfg.Sync.Interval.Duration)
		return svc, err
	}
	t.Cleanup(a.Close)
	a.watchOthers()
	first := a.others[0]
	h.hear("the blog", func() bool { return true })
	a.openSyncSettings()
	o := a.overlays[0].(*formOverlay)
	o.fm.fields[0].input.SetValue("2h")
	if _, msg := o.fm.submit([]string{"2h", hintsOn, "3h"}); msg != "" {
		t.Fatal(msg)
	}
	if len(a.others) != 1 || a.others[0] == first {
		t.Fatalf("it wasn't started over: %d", len(a.others))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := slices.Clone(every)
		mu.Unlock()
		if len(got) == 2 {
			if got[1] != 2*time.Hour {
				t.Errorf("intervals: %v", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("opened with %v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// In the background, one terminal shows every account: a twt in two
// timelines once, and mentions with whose they are.
func TestBackgroundSeveralAccounts(t *testing.T) {
	ada, eve := newPodHarness(t), newPodHarness(t)
	shared := newBgShared(2)
	var out bytes.Buffer
	run := func(h *podHarness, publishes bool) string {
		t.Helper()
		out.Reset()
		a := h.app
		a.bg, a.bgPublishes, a.out = shared, publishes, &out
		runs := 0
		if err := a.runBackground(context.Background(), func() bool { runs++; return runs > 1 }, time.Millisecond); err != nil {
			t.Fatal(err)
		}
		return ansi.Strip(out.String())
	}
	ada.sync()
	eve.sync()
	at := minutesAgo(1)
	ada.pod.AddTwt(ada.bob, at, "to everyone")
	eve.pod.AddTwt(eve.bob, at, "to everyone")
	me := "ada@" + eve.svc.Pod.Host()
	eve.pod.AddTwt(eve.bob, minutesAgo(0), "@<ada "+eve.pod.URL+"/~ada/twtxt.txt> hello")
	if s := run(ada, true); strings.Count(s, "bob: to everyone") != 1 {
		t.Errorf("the first prints %q", s)
	}
	s := run(eve, false)
	if strings.Contains(s, "to everyone") || !strings.Contains(s, " bob mentioned "+me+": ") || strings.Contains(s, "more new") {
		t.Errorf("the second prints %q", s)
	}
	st := eve.svc.Store
	if n, m := st.Get(keyAwayNew), st.Get(keyAwayMentions); n != "1" || m != "1" {
		t.Errorf("it counts %s new, %s mentions", n, m)
	}
	eve.pod.Revoke()
	if s := run(eve, false); !strings.Contains(s, "disconnected this app ("+me+"). Run twtxter") {
		t.Errorf("disconnected: %q", s)
	}
}

// Only the account that was open publishes from the background.
func TestBackgroundPublishesTheOpenOne(t *testing.T) {
	for _, open := range []bool{false, true} {
		h, log := delayedHarness(t, "")
		ch := h.post("held")
		if _, held := h.svc.Holding(); !held {
			t.Fatalf("not held: %+v", ch)
		}
		h.app.cfg.Publish.DelayFor = config.Duration{}
		h.svc.HoldChange(ch, time.Now().Add(-time.Hour))
		h.app.bgPublishes = open
		backgroundRun(t, h)
		if _, err := os.Stat(log); (err == nil) != open {
			t.Errorf("open %v: published %v", open, err == nil)
		}
	}
}

// Left out: the one open, a local feed that's on a pod, and an account
// that isn't connected.
func TestWhichOthers(t *testing.T) {
	h := newPodHarness(t)
	paths := h.app.paths
	eve, _ := addPod(t, paths, "eve")
	if err := config.AddPod(paths.ConfigFile, config.Pod{URL: "https://gone.example", Nick: "zoe"}); err != nil {
		t.Fatal(err)
	}
	add := func(nick, body string) {
		t.Helper()
		file := filepath.Join(paths.DataDir, nick, "twtxt.txt")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := config.AddLocal(paths.ConfigFile, config.Me{Nick: nick, URL: "https://" + nick + ".example/twtxt.txt", FeedFile: file}, ""); err != nil {
			t.Fatal(err)
		}
	}
	add("blog", "# nick = blog\n")
	add("copy", "# nick = copy\n# url = "+eve.URL+"/~eve/twtxt.txt\n")
	cfg, _, err := config.Load(paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	list := must(cfg.Accounts())
	var got []string
	for _, acc := range OtherAccounts(paths.DataDir, list, "ada@"+h.svc.Pod.Host(), "test") {
		got = append(got, acc.Label())
	}
	if want := "eve@" + pod.Host(eve.URL) + " me@me.example blog@blog.example"; len(list) != 6 || strings.Join(got, " ") != want {
		t.Errorf("of %d: %v, want %s", len(list), got, want)
	}
}
