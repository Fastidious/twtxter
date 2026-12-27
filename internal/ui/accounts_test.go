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
	for _, want := range []string{"1 ada@" + host + " ✓", "2 eve@" + host, "3 me@me.example", "Add a pod account…"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in the picker:\n%s", want, s)
		}
	}
	if strings.Contains(s, "Set up a local feed") {
		t.Error("it offers a second local feed")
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
	if _, ok := a.Switched(); ok || !strings.Contains(s, "is on other.example") || !strings.Contains(s, "Set up a local feed…") {
		t.Errorf("found on a pod:\n%s", s)
	}
	h.key("2")
	if _, ok := a.Switched(); ok || !strings.Contains(h.screen(), "can't be opened") {
		t.Error("it can still be chosen")
	}
	// The cursor passes it by.
	for range o.rows {
		if h.key("down"); o.cursor == 1 {
			t.Error("the cursor stops on it")
		}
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
	if s := f.screen(); f.m.step != stepOnPod || !strings.Contains(s, "is on "+host) || !strings.Contains(s, "enter connect to "+host) {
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
	if s := f.screen(); f.m.step != stepOnPod || !strings.Contains(s, "is the file of a feed on a pod") {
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

// A local feed set up next to other accounts takes the place of the one
// that's on a pod, and leaves the rest of the config alone.
func TestSetupReplacesLocalFeed(t *testing.T) {
	f := newSetupFixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := config.Me{Nick: "ada", URL: "https://ada.example/twtxt.txt", FeedFile: "~/twtxt/twtxt.txt"}
	if err := config.WriteNew(f.paths.ConfigFile, old, "upload the old one"); err != nil {
		t.Fatal(err)
	}
	if err := config.AddPod(f.paths.ConfigFile, config.Pod{URL: "https://pod.example", Nick: "ada"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "twtxt"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.m.begin(SetupOptions{Local: true, Replaces: &old})
	if s := f.screen(); f.m.step != stepWhere || !strings.Contains(s, "Set up a local feed") || !strings.Contains(s, "takes the place of https://ada.example/twtxt.txt") {
		t.Errorf("step %d: %s", f.m.step, s)
	}
	if got := f.m.where.fields[1].value(); got != "~/twtxt-2/twtxt.txt" {
		t.Errorf("suggested file: %s", got)
	}
	f.file = f.m.where.fields[1].value()
	f.where(newFeedServer(t, 404, "").feedURL())
	press(f.m, "enter")
	f.m.you.fields[0].input.SetValue("me")
	if !press(f.m, "ctrl+s") {
		t.Fatalf("not done: %s", f.screen())
	}
	cfg, _, err := config.Load(f.paths.ConfigFile)
	if err != nil || f.m.account() != config.LocalName || cfg.Me.Nick != "me" || cfg.Publish.Hook != "" || cfg.Pod.Nick != "ada" {
		t.Errorf("config: %+v %+v hook %q %v", cfg.Me, cfg.Pod, cfg.Publish.Hook, err)
	}
	// esc leaves it: the program goes back to the other account.
	f = newSetupFixture(t)
	f.m.begin(SetupOptions{Local: true})
	if !press(f.m, "esc") || f.m.result != nil {
		t.Error("esc doesn't leave")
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
	if s := h.screen(); !strings.Contains(s, "me@me.example ✓") || !strings.Contains(s, "Add a pod account…") || strings.Contains(s, "Set up a local feed") {
		t.Errorf("accounts:\n%s", s)
	}
}
