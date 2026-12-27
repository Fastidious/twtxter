package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/pod/podtest"
)

// quits reports whether running cmd quits the interface.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch m := cmd().(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		for _, c := range m {
			if quits(c) {
				return true
			}
		}
	}
	return false
}

func picker(t *testing.T, a *App) *accountsOverlay {
	t.Helper()
	if len(a.overlays) == 0 {
		t.Fatal("nothing is open")
	}
	o, ok := a.overlays[len(a.overlays)-1].(*accountsOverlay)
	if !ok {
		t.Fatalf("%T is open", a.overlays[len(a.overlays)-1])
	}
	return o
}

// Two accounts on one pod: the status bar and the composer tell them
// apart, and switching keeps the draft.
func TestSwitchPodAccounts(t *testing.T) {
	h := newPodHarness(t)
	a := h.app
	host := h.svc.Pod.Host()
	before, _ := os.ReadFile(a.cfg.Path)
	if err := config.AddPod(a.cfg.Path, config.Pod{URL: h.pod.URL, Nick: "eve"}); err != nil {
		t.Fatal(err)
	}
	h.sync()
	if s := ansi.Strip(a.renderStatus()); !strings.Contains(s, "● ada@"+host) {
		t.Errorf("status bar: %s", s)
	}
	h.key("n")
	if s := h.screen(); !strings.Contains(s, "New twt · ada@"+host) {
		t.Errorf("the composer doesn't say who writes:\n%s", s)
	}
	h.key("esc")

	h.key("a")
	o := picker(t, a)
	s := h.dump("accounts")
	for _, want := range []string{"1 ada@" + host + " ✓", "2 eve@" + host, "3 me@me.example", "Add a pod account…", "Set up a local feed…"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in the picker:\n%s", want, s)
		}
	}
	// Choosing the one open changes nothing.
	if closed, cmd := o.choose(a, 0); !closed || cmd != nil {
		t.Error("the open account was opened again")
	}
	if _, ok := a.Switched(); ok {
		t.Error("it switched to itself")
	}
	a.draft = "half a thought"
	h.key("2")
	sw, ok := a.Switched()
	if !ok || sw.Account != "eve@"+host || !a.quitting || len(a.overlays) != 0 {
		t.Fatalf("switched %v: %+v", ok, sw)
	}
	if d := h.svc.Store.Get(keyHiddenDraft); d != "half a thought" {
		t.Errorf("draft kept: %q", d)
	}
	if after, _ := os.ReadFile(a.cfg.Path); string(after) != string(before) {
		t.Error("switching changed config.toml")
	}
	// Quitting then is for good.
	a.do(ActQuit)
	if _, ok := a.Switched(); ok || !a.quitting {
		t.Error("q still switches")
	}
	a.next = &sw
	a.onKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if _, ok := a.Switched(); ok {
		t.Error("ctrl+c still switches")
	}
}

func TestPickerFitsNarrowTerminals(t *testing.T) {
	h := newPodHarness(t)
	for _, n := range []string{"someone-with-a-rather-long-nick-on-this-pod", "eve"} {
		if err := config.AddPod(h.app.cfg.Path, config.Pod{URL: "https://a-pod-with-a-long-name.example", Nick: n}); err != nil {
			t.Fatal(err)
		}
	}
	h.sync()
	for _, w := range []int{160, 80, 50} {
		h.size(w, 30)
		h.app.overlays = nil
		h.key("a")
		for _, l := range strings.Split(picker(t, h.app).View(h.app), "\n") {
			if got := ansi.StringWidth(l); got > w {
				t.Errorf("at %d wide a line takes %d: %q", w, got, ansi.Strip(l))
				break
			}
		}
		h.app.overlays = nil
		h.key("n")
		for _, l := range strings.Split(h.screen(), "\n") {
			if got := ansi.StringWidth(l); got > w {
				t.Errorf("the composer at %d wide: a line takes %d", w, got)
				break
			}
		}
		h.key("esc")
	}
}

// Leaving a local feed publishes what's held first. If that fails it stays,
// and quitting later is just quitting.
func TestSwitchPublishesFirst(t *testing.T) {
	h, _ := delayedHarness(t, "")
	a := h.app
	a.cfg.Path = a.paths.ConfigFile
	if err := config.WriteNew(a.cfg.Path, a.cfg.Me, "true"); err != nil {
		t.Fatal(err)
	}
	if err := config.AddPod(a.cfg.Path, config.Pod{URL: "https://pod.example", Nick: "ada"}); err != nil {
		t.Fatal(err)
	}
	h.post("hello")
	hold, _ := h.svc.Holding()
	for _, fails := range []bool{true, false} {
		a.toasts = nil
		h.svc.HoldChange(hold.Change, hold.Until)
		a.goToAccount("ada@pod.example")
		if sw, ok := a.Switched(); !ok || sw.Account != "ada@pod.example" || !a.quitting || a.hooksRunning != 1 {
			t.Fatalf("switching: %v %+v, %d publishing", ok, sw, a.hooksRunning)
		}
		if !strings.Contains(lastToast(a), "before switching") {
			t.Errorf("toast: %q", lastToast(a))
		}
		a.hooksRunning = 0
		r := core.HookResult{}
		if fails {
			r.Err = errors.New("no route to host")
		}
		cmd := a.quitAfterHook(r)
		_, ok := a.Switched()
		if ok == fails || a.quitting {
			t.Errorf("publishing failed %v: switched %v, quitting %v", fails, ok, a.quitting)
		}
		if fails && !strings.Contains(lastToast(a), "Still on me@me.example") {
			t.Errorf("toast: %q", lastToast(a))
		}
		if !fails && !quits(cmd) {
			t.Error("it didn't quit once published")
		}
	}
}

// The local feed isn't opened when it's on a pod: known at once from an
// account here, else found by looking.
func TestLocalFeedOnAPod(t *testing.T) {
	h := newPodHarness(t)
	a := h.app
	host := h.svc.Pod.Host()
	h.sync()
	h.key("a")
	o := picker(t, a)
	if o.rows[1].why != "" {
		t.Fatalf("me.example isn't on a pod: %s", o.rows[1].why)
	}
	// Looking it up finds it on a pod nobody connected to.
	_, cmd := o.choose(a, 1)
	if !o.checking || cmd == nil {
		t.Fatal("it doesn't look")
	}
	if s := h.screen(); !strings.Contains(s, "Looking for it at me.example") {
		t.Errorf("looking:\n%s", s)
	}
	a.Update(localCheckedMsg{o, &core.PodFeedError{URL: "https://me.example/twtxt.txt", Host: "other.example"}})
	s := h.dump("accounts-onpod")
	if _, ok := a.Switched(); ok || !strings.Contains(s, "is on other.example") {
		t.Errorf("found on a pod:\n%s", s)
	}
	h.key("2")
	if _, ok := a.Switched(); ok || !strings.Contains(h.screen(), "can't be opened") {
		t.Error("it can still be chosen")
	}
	h.key("esc")

	// Not on one: it opens, and nothing looks again.
	h.key("a")
	o = picker(t, a)
	o.choose(a, 1)
	a.Update(localCheckedMsg{o, nil})
	if sw, ok := a.Switched(); !ok || sw.Account != config.LocalName || !sw.Checked {
		t.Errorf("switched %v: %+v", ok, sw)
	}

	// The account here has it.
	a.next, a.quitting = nil, false
	if err := config.SetMeURL(a.cfg.Path, h.pod.URL+"/~ada/twtxt.txt"); err != nil {
		t.Fatal(err)
	}
	h.key("a")
	o = picker(t, a)
	if why := o.rows[1].why; !strings.Contains(why, "open ada@"+host) {
		t.Errorf("why: %q", why)
	}
	o.choose(a, len(o.rows)-1)
	if sw, ok := a.Switched(); !ok || !sw.Setup {
		t.Errorf("setting up a local feed: %v %+v", ok, sw)
	}
	// Disconnecting doesn't promise to go back to it.
	a.next, a.quitting, a.overlays = nil, false, nil
	a.do(ActDisconnect)
	if s := h.screen(); strings.Contains(s, "goes back to your feed") || !strings.Contains(s, "You can then connect") {
		t.Errorf("disconnecting:\n%s", s)
	}
}

// Adding an account keeps the ones here, and says so when the browser
// approved one of those.
func TestAddPodAccount(t *testing.T) {
	h := newPodHarness(t)
	a := h.app
	h.sync()
	other := podtest.New("bea")
	defer other.Close()
	connect := func(p *podtest.Pod) *connector {
		t.Helper()
		a.overlays, a.next, a.quitting = nil, nil, false
		a.do(ActAddAccount)
		c := a.overlays[0].(*connectOverlay).c
		if !c.add || c.step != connectAddress {
			t.Fatalf("it connects again: %+v", c)
		}
		c.ask(p.URL)
		code, err := c.client.Connect(context.Background(), "x")
		a.Update(connectCodeMsg{c, c.gen, code, err})
		if s := h.screen(); !strings.Contains(s, "signed in as the account to add") {
			t.Errorf("what to do:\n%s", s)
		}
		p.Approve()
		got, err := c.client.Poll(context.Background(), c.code.DeviceCode)
		a.Update(connectPollMsg{c, c.gen, got, err})
		return c
	}
	connect(other)
	name := "bea@" + pod.Host(other.URL)
	if sw, ok := a.Switched(); !ok || sw.Account != name {
		t.Fatalf("switched %v: %+v", ok, sw)
	}
	cfg, _, _ := config.Load(a.cfg.Path)
	list, w := cfg.Accounts()
	if len(list) != 3 || !list[0].Is(a.who()) || !list[1].Is(name) || !list[2].Local() || len(w) > 0 {
		t.Errorf("accounts: %+v %v", list, w)
	}
	// Signed in as ada there, who is here: the token it had is given up,
	// but only once this account is closed, which still uses it.
	home := pod.HomeOf(a.paths.DataDir, a.cfg.Pod.URL, a.cfg.Pod.Nick)
	if err := home.SaveToken("the-one-before"); err != nil {
		t.Fatal(err)
	}
	h.pod.Calls()
	connect(h.pod)
	sw, _ := a.Switched()
	if sw.Account != a.who() || !strings.Contains(sw.Notes[0], "was here already") || sw.After == nil {
		t.Fatalf("one that's here: %+v", sw)
	}
	if tok, err := home.Token(); tok != podtest.Token || err != nil {
		t.Errorf("token: %q %v", tok, err)
	}
	if calls := strings.Join(h.pod.Calls(), ","); strings.Contains(calls, "DELETE /api/apps/current") {
		t.Errorf("given up already: %s", calls)
	}
	sw.After()
	if calls := strings.Join(h.pod.Calls(), ","); !strings.Contains(calls, "DELETE /api/apps/current") {
		t.Errorf("not given up: %s", calls)
	}

	// Disconnecting ada leaves bea.
	a.overlays, a.next, a.quitting = nil, nil, false
	if err := config.Remember(a.paths.DataDir, a.cfg.Path, name); err != nil {
		t.Fatal(err)
	}
	a.do(ActDisconnect)
	if s := h.screen(); !strings.Contains(s, "It opens "+name+" instead") {
		t.Errorf("disconnecting:\n%s", s)
	}
}

// Setup won't make a local feed of one on a pod, whether by its URL or by
// the file it's in, and says where to go.
func TestSetupRefusesFeedOnAPod(t *testing.T) {
	p := podtest.New("ada")
	defer p.Close()
	host := pod.Host(p.URL)
	feed := "# nick = ada\n# url = %s\n# url = " + p.URL + "/~ada/twtxt.txt\n2026-12-01T10:00:00Z\thello\n"
	srv := newFeedServer(t, 200, "")
	body := fmt.Sprintf(feed, srv.feedURL())
	srv.body.Store(body)
	p.Serve("ada", body)

	f := newSetupFixture(t)
	f.where(srv.feedURL())
	if s := f.screen(); f.m.step != stepRefused || !strings.Contains(s, "is on "+host) || !strings.Contains(s, "enter connect to "+host) {
		t.Fatalf("step %d: %s", f.m.step, s)
	}
	press(f.m, "enter")
	if f.m.step != stepConnect || f.m.conn.form.fields[0].value() != host {
		t.Errorf("enter leads to step %v", f.m.step)
	}
	if _, err := os.Stat(f.file); err == nil {
		t.Error("it made a feed file")
	}

	// Another URL, but the file is that feed's.
	f = newSetupFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.file, []byte(fmt.Sprintf(feed, srv.feedURL())), 0o644); err != nil {
		t.Fatal(err)
	}
	mine := newFeedServer(t, 404, "")
	f.where(mine.feedURL())
	free := filepath.Dir(f.file) + "-2/twtxt.txt"
	if s := f.screen(); f.m.step != stepRefused || !strings.Contains(s, "is the file of a feed on a pod") {
		t.Fatalf("step %d: %s", f.m.step, s)
	}
	press(f.m, "esc")
	if got := f.m.where.fields[1].value(); f.m.step != stepWhere || got != shortPath(free) {
		t.Fatalf("step %d suggests %s", f.m.step, got)
	}
	press(f.m, "ctrl+s")
	if f.m.step != stepProblem {
		t.Errorf("with a new file: step %d: %s", f.m.step, f.screen())
	}
}

// A local feed set up next to another one gets a file of its own, with its
// own publish command, and can't share an address, file or folder with it.
func TestSetupAddsLocalFeed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	first := config.Me{Nick: "ada", URL: "https://ada.example/twtxt.txt", FeedFile: "~/twtxt/twtxt.txt"}
	open := func(body string) *setupFixture {
		t.Helper()
		f := newSetupFixture(t)
		if err := config.WriteNew(f.paths.ConfigFile, first, "upload the first"); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			if err := os.MkdirAll(filepath.Join(home, "twtxt"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, "twtxt", "twtxt.txt"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cfg, _, err := config.Load(f.paths.ConfigFile)
		if err != nil {
			t.Fatal(err)
		}
		list, _ := cfg.Accounts()
		f.m.begin(SetupOptions{Local: true, Accounts: list})
		return f
	}
	f := open("# nick = ada\n# url = https://ada.example/twtxt.txt\n")
	before, _ := os.ReadFile(f.paths.ConfigFile)
	if s := f.screen(); f.m.step != stepWhere || !strings.Contains(s, "Set up a local feed") {
		t.Errorf("step %d: %s", f.m.step, s)
	}
	if got := f.m.where.fields[1].value(); got != "~/twtxt-2/twtxt.txt" {
		t.Errorf("suggested file: %s", got)
	}
	nothing := newFeedServer(t, 404, "")
	copied := newFeedServer(t, 200, "# nick = ada\n# url = https://ada.example/twtxt.txt\n2026-12-01T10:00:00Z\thi\n")
	stray := filepath.Join(home, "stray", "twtxt.txt")
	if err := os.MkdirAll(filepath.Dir(stray), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, []byte("# url = https://ada.example/twtxt.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, url, file, want, suggests string }{
		{"address", "https://ADA.example/twtxt.txt", "~/new/twtxt.txt", "is the feed of ada@ada.example already", "~/new/twtxt.txt"},
		{"file", nothing.feedURL(), "~/twtxt/twtxt.txt", "is the feed file of ada@ada.example already", "~/twtxt-2/twtxt.txt"},
		{"folder", nothing.feedURL(), "~/twtxt/other.txt", "is the folder of ada@ada.example already", "~/twtxt-2/other.txt"},
		{"a copy of its file", nothing.feedURL(), "~/stray/twtxt.txt", "is a copy of another feed", "~/stray-2/twtxt.txt"},
		{"a copy online", copied.feedURL(), "~/new/twtxt.txt", "is a copy of another feed", "~/new/twtxt.txt"},
	} {
		f.file = tc.file
		f.where(tc.url)
		if s := strings.Join(strings.Fields(strings.ReplaceAll(f.screen(), "│", " ")), " "); f.m.step != stepRefused || !strings.Contains(s, tc.want) {
			t.Fatalf("the same %s: step %d: %s", tc.name, f.m.step, s)
		}
		press(f.m, "enter") // does nothing
		press(f.m, "esc")
		if got := f.m.where.fields[1].value(); f.m.step != stepWhere || got != tc.suggests {
			t.Errorf("the same %s: step %d suggests %s", tc.name, f.m.step, got)
		}
	}

	f.file = "~/twtxt-2/twtxt.txt"
	f.where(nothing.feedURL())
	press(f.m, "enter")
	f.m.you.fields[0].input.SetValue("me")
	f.m.you.fields[1].input.SetValue("upload the second")
	if !press(f.m, "ctrl+s") {
		t.Fatalf("not done: %s", f.screen())
	}
	if after, _ := os.ReadFile(f.paths.ConfigFile); string(after) != string(before) {
		t.Errorf("config.toml changed:\n%s", after)
	}
	added := f.m.added
	if added.File == "" || !strings.HasPrefix(added.Name(), "local:me@") || f.m.result.Me.Nick != "me" || f.m.result.Publish.Hook != "upload the second" {
		t.Errorf("added %+v: %+v hook %q", added, f.m.result.Me, f.m.result.Publish.Hook)
	}
	// esc leaves it: the program goes back to the other account.
	if f = open(""); !press(f.m, "esc") || f.m.result != nil {
		t.Error("esc doesn't leave")
	}
}

// What the forms change of a feed with a file of its own goes there.
func TestFeedSettingsGoToItsFile(t *testing.T) {
	h := newHarness(t, media.ProtoNone)
	h.size(120, 60)
	a := h.app
	a.cfg.Path = a.paths.ConfigFile
	if err := config.WriteNew(a.cfg.Path, config.Me{Nick: "ada", URL: "https://ada.example/twtxt.txt", FeedFile: "~/ada/twtxt.txt"}, "upload ada"); err != nil {
		t.Fatal(err)
	}
	acc, err := config.AddLocal(a.cfg.Path, a.cfg.Me, "")
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.Use(acc)
	before, _ := os.ReadFile(a.cfg.Path)
	a.do(ActPublishCfg)
	o := a.overlays[0].(*publishOverlay)
	if o.fm.fields[0].value() != "" || !strings.Contains(o.fm.intro, filepath.Base(acc.File)) {
		t.Errorf("the form: %q %s", o.fm.fields[0].value(), o.fm.intro)
	}
	o.fm.fields[0].input.SetValue("true")
	h.key("ctrl+s")
	a.overlays = nil
	a.do(ActMetadata)
	fm := a.overlays[0].(*formOverlay).fm
	fm.fields[1].input.SetValue("https://ada.example/twtxt.txt")
	h.key("ctrl+s")
	h.key("ctrl+s") // it re-hashes
	if !strings.Contains(fm.err, "ada@ada.example already") {
		t.Errorf("another feed's address: %q", fm.err)
	}
	fm.fields[1].input.SetValue("https://new.example/twtxt.txt")
	h.key("ctrl+s")
	h.key("ctrl+s")
	if after, _ := os.ReadFile(a.cfg.Path); string(after) != string(before) {
		t.Errorf("config.toml changed:\n%s", after)
	}
	cfg, _, _ := config.Load(a.cfg.Path)
	list, w := cfg.Accounts()
	if len(list) != 2 || len(w) > 0 {
		t.Fatalf("accounts: %+v %v", list, w)
	}
	cfg.Use(list[1])
	if cfg.Me.URL != "https://new.example/twtxt.txt" || cfg.Publish.Hook != "true" || list[1].Name() != acc.Name() {
		t.Errorf("saved: %+v %q as %s", cfg.Me, cfg.Publish.Hook, list[1].Name())
	}
}

// d removes an account: another one at once, the open one by leaving it.
func TestRemoveAccount(t *testing.T) {
	h := newPodHarness(t)
	a := h.app
	h.sync()
	eve := podtest.New("eve")
	defer eve.Close()
	path := a.cfg.Path
	if err := config.AddPod(path, config.Pod{URL: eve.URL, Nick: "eve"}); err != nil {
		t.Fatal(err)
	}
	home := pod.HomeOf(a.paths.DataDir, eve.URL, "eve")
	if err := home.SaveToken(podtest.Token); err != nil {
		t.Fatal(err)
	}
	h.key("a", "down", "d")
	if s := h.dump("remove-pod"); !strings.Contains(s, "Disconnect eve@") {
		t.Fatalf("asking:\n%s", s)
	}
	h.key("esc")
	if cfg, _, _ := config.Load(path); len(must(cfg.Accounts())) != 3 {
		t.Error("esc removed it")
	}
	acc := must(func() ([]config.Account, []string) { c, _, _ := config.Load(path); return c.Accounts() }())[1]
	a.removeAccount(acc)
	c := a.overlays[0].(*confirmOverlay)
	a.overlays = nil
	batch := c.run()().(tea.BatchMsg)
	a.Update(batch[len(batch)-1]())
	if tok, _ := home.Token(); tok != "" || !strings.Contains(strings.Join(eve.Calls(), ","), "DELETE /api/apps/current") {
		t.Errorf("token %q; the pod wasn't told", tok)
	}
	if !strings.HasPrefix(lastToast(a), "Disconnected from") {
		t.Errorf("toast: %q", lastToast(a))
	}
	if _, ok := a.Switched(); ok {
		t.Error("it left the open account")
	}

	// The local feed, in config.toml.
	h.key("a", "down", "d")
	if s := h.dump("remove-local"); !strings.Contains(s, "Remove me@me.example?") || !strings.Contains(s, "stays where it is") {
		t.Fatalf("asking:\n%s", s)
	}
	h.key("y")
	cfg, _, _ := config.Load(path)
	if cfg.HasLocal() || !cfg.OnPod() || a.several {
		t.Errorf("config: %+v %+v, several %v", cfg.Me, cfg.Pod, a.several)
	}
}

func must(list []config.Account, _ []string) []config.Account { return list }

func TestRemoveOpenLocalFeed(t *testing.T) {
	h, _ := delayedHarness(t, "")
	a := h.app
	a.cfg.Path = a.paths.ConfigFile
	if err := config.WriteNew(a.cfg.Path, a.cfg.Me, "true"); err != nil {
		t.Fatal(err)
	}
	if err := config.AddPod(a.cfg.Path, config.Pod{URL: "https://pod.example", Nick: "ada"}); err != nil {
		t.Fatal(err)
	}
	h.post("hello") // held
	h.key("a", "d")
	if s := h.screen(); !strings.Contains(s, "Remove me@me.example?") || !strings.Contains(s, "It opens ada@pod.example instead") {
		t.Fatalf("asking:\n%s", s)
	}
	h.key("y")
	sw, ok := a.Switched()
	if !ok || sw.Remove == nil || !sw.Remove.Local() || a.hooksRunning != 1 {
		t.Fatalf("leaving: %v %+v, %d publishing", ok, sw, a.hooksRunning)
	}
	if cfg, _, _ := config.Load(a.cfg.Path); !cfg.HasLocal() {
		t.Error("removed before its twt was published")
	}
	a.hooksRunning = 0
	a.quitAfterHook(core.HookResult{Err: errors.New("no route to host")})
	if _, ok := a.Switched(); ok || !strings.Contains(lastToast(a), "me@me.example wasn't removed") {
		t.Errorf("publishing failed: %v %q", ok, lastToast(a))
	}
}

// With one local account nothing new shows, but the way to add others.
func TestOneLocalAccount(t *testing.T) {
	h := newHarness(t, media.ProtoNone)
	h.size(160, 48)
	if s := h.screen(); strings.Contains(statusLine(s), "me@me.example") {
		t.Errorf("the status bar names the only account: %s", statusLine(s))
	}
	h.key("n")
	if s := h.screen(); strings.Contains(s, "New twt ·") {
		t.Error("so does the composer")
	}
	h.key("esc", "a")
	if s := h.screen(); !strings.Contains(s, "me@me.example ✓") || !strings.Contains(s, "Add a pod account…") {
		t.Errorf("accounts:\n%s", s)
	}
}

// In the palette, what adds an account comes last, after what is about
// those there are.
func TestPaletteAccountsOrder(t *testing.T) {
	order := func(a *App) string {
		var labels []string
		for _, e := range a.paletteEntries() {
			if e.section == "Accounts" {
				labels = append(labels, e.label)
			}
		}
		return strings.Join(labels, "|")
	}
	h := newPodHarness(t)
	who := h.app.who()
	if got, want := order(h.app), "Accounts…|Switch to me@me.example|Disconnect "+who+"…|Add a pod account…|Set up a local feed…"; got != want {
		t.Errorf("on a pod:\n%s, want\n%s", got, want)
	}
	l := newHarness(t, media.ProtoNone)
	l.app.several = true
	if got, want := order(l.app), "Accounts…|Remove me@me.example…|Connect to a pod…|Set up a local feed…"; got != want {
		t.Errorf("on a local feed:\n%s, want\n%s", got, want)
	}
}
