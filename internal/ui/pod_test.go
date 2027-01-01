package ui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/pod/podtest"
	"git.mills.io/fastidious/twtxter/internal/store"
)

type podHarness struct {
	*harness
	pod      *podtest.Pod
	bob, eve int64
}

// newPodHarness opens ada's account: she follows bob, and eve is on the
// pod too. Nothing is copied until sync.
func newPodHarness(t *testing.T, opts ...func(*config.Config)) *podHarness {
	t.Helper()
	p := podtest.New("ada")
	t.Cleanup(p.Close)
	h := &podHarness{pod: p}
	h.bob = p.AddFeed(pod.Feed{Nick: "bob", URL: "https://bob.example/twtxt.txt", Sub: "follow"})
	h.eve = p.AddFeed(pod.Feed{Nick: "eve", Local: true})
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Me = config.Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: filepath.Join(dir, "twtxt.txt")}
	cfg.Path = filepath.Join(dir, "config.toml")
	if err := config.WriteNew(cfg.Path, cfg.Me, "true"); err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		o(cfg)
	}
	cfg.Pod = config.Pod{URL: p.URL, Nick: "ada"}
	if err := config.SetPod(cfg.Path, cfg.Pod); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := core.NewOnPod(cfg, st, pod.New(p.URL, podtest.Token, "test"), "test")
	paths := config.Paths{ConfigFile: cfg.Path, ThemesDir: dir, DictDir: dir, DataDir: dir, CacheDir: dir}
	app := New(Options{Service: svc, Config: cfg, Paths: paths, Caps: media.Caps{CellW: 8, CellH: 16, Term: "test"}, Version: "test"})
	t.Cleanup(app.Close)
	h.harness = &harness{t: t, app: app, svc: svc}
	app.imageLoads = func(tea.Cmd) {}
	h.size(160, 48)
	h.reindex()
	return h
}

func (h *podHarness) reindex() {
	h.t.Helper()
	ix, err := h.svc.BuildIndex()
	if err != nil {
		h.t.Fatal(err)
	}
	h.app.Update(indexMsg{ix: ix})
}

// sync syncs as the interface does, then shows the result.
func (h *podHarness) sync() {
	h.t.Helper()
	h.app.startSync(false)
	for h.app.syncing {
		h.app.Update(waitSync(h.app.syncCh)())
	}
	h.reindex()
}

// sent delivers how what was just sent went.
func (h *podHarness) sent(cmd tea.Cmd) {
	h.t.Helper()
	for _, m := range runCmd(cmd) {
		if s, ok := m.(sentMsg); ok {
			h.app.Update(s)
			h.reindex()
			return
		}
	}
	h.t.Fatal("nothing was sent")
}

func (h *podHarness) toastText() string {
	var out []string
	for _, t := range h.app.toasts {
		out = append(out, t.text)
	}
	return strings.Join(out, "\n")
}

func minutesAgo(n int) time.Time {
	return time.Now().Add(-time.Duration(n) * time.Minute).Truncate(time.Second)
}

func sideLabels(a *App) string {
	var out []string
	for _, it := range a.side.items {
		if !it.header && it.v.kind != vFeed {
			out = append(out, it.label)
		}
	}
	return strings.Join(out, " ")
}

func TestPodView(t *testing.T) {
	h := newPodHarness(t)
	if s := h.screen(); !strings.Contains(s, "Copying your account") {
		t.Errorf("before the first copy:\n%s", s)
	}
	h.pod.AddTwt(1, minutesAgo(50), "ada starts")
	root := h.pod.AddTwt(h.eve, minutesAgo(40), "eve writes")
	h.pod.AddTwt(h.eve, minutesAgo(30), "(#"+root+") eve goes on")
	h.pod.AddTwt(h.bob, minutesAgo(20), "bob writes")
	h.pod.SetUnread(root, true)
	h.sync()

	if got := sideLabels(h.app); got != "Timeline Mentions Threads Pod Bookmarks Discover Feeds Your feed" {
		t.Errorf("sidebar: %s", got)
	}
	if n := h.app.side.count(vPod); n != 1 {
		t.Errorf("%d unread on the Pod entry, want 1", n)
	}
	if s := h.screen(); strings.Contains(s, "eve writes") {
		t.Error("someone you don't follow is in the Timeline")
	}
	h.key("8")
	s := h.screen()
	if h.app.view.kind != vPod || !strings.Contains(s, "eve writes") || !strings.Contains(s, "ada starts") || strings.Contains(s, "bob writes") {
		t.Errorf("the Pod view:\n%s", s)
	}
	n := len(h.app.list.items)
	h.key("g")
	if h.app.view.kind != vPod || len(h.app.list.items) != n-1 || !strings.Contains(h.screen(), "Pod · conversations") {
		t.Errorf("g: view %v, %d rows of %d", h.app.view.kind, len(h.app.list.items), n)
	}
	h.key("g")
	h.svc.MarkRead(false, root)
	h.reindex()
	if label, _ := h.app.viewScope(); label != "the Pod view" {
		t.Errorf("A marks %s", label)
	}
	h.key("A", "enter")
	if n := h.app.listUnread(); n != 0 {
		t.Errorf("%d unread after A", n)
	}
	for _, act := range []Action{ActPublishCfg, ActSyncCfg, ActRetryHook, ActConnect} {
		if h.app.applies(act) {
			t.Errorf("%s is offered on a pod", act)
		}
	}
	for _, e := range h.app.paletteEntries() {
		if strings.Contains(e.label, "ublish") || strings.Contains(e.label, "Sync settings") {
			t.Errorf("the commands have %q", e.label)
		}
	}
}

// The Pod view opens as a list of what the people on the pod write, also
// with a grouped Timeline: a grouped row shows who started a conversation,
// often someone who isn't on the pod. Grouping one leaves the other alone.
func TestPodViewOpensAsAList(t *testing.T) {
	h := newPodHarness(t, func(c *config.Config) { c.UI.Timeline = "grouped" })
	root := h.pod.AddTwt(h.bob, minutesAgo(40), "bob starts")
	h.pod.AddTwt(1, minutesAgo(30), "(#"+root+") ada answers")
	h.sync()
	check := func(when, want string, pod, timeline bool) {
		t.Helper()
		if got, _ := h.app.listTitle(100); got != want {
			t.Errorf("%s: the list is %q, want %q", when, got, want)
		}
		if h.app.podGrouped != pod || h.app.grouped != timeline {
			t.Errorf("%s: Pod grouped %v, Timeline grouped %v", when, h.app.podGrouped, h.app.grouped)
		}
	}
	offers := func(label string) {
		t.Helper()
		for _, e := range h.app.paletteEntries() {
			if e.label == label {
				return
			}
		}
		t.Errorf("the commands don't have %q", label)
	}

	check("at first", "Timeline · conversations", false, true)
	h.key("8")
	check("8", "Pod", false, true)
	offers("Group the Pod view by conversation")
	if len(h.app.list.items) != 1 {
		t.Fatalf("%d rows, want ada's twt alone", len(h.app.list.items))
	}
	if it, ok := h.app.list.items[0].(twtItem); !ok || !strings.Contains(it.t.Text, "ada answers") {
		t.Errorf("the row is %#v", h.app.list.items[0])
	}
	h.key("g")
	check("g in the Pod view", "Pod · conversations", true, true)
	offers("Show the Pod view chronologically")

	// Back from a profile, it's as you left it; opened again, it's a list.
	h.key("p")
	if h.app.view.kind != vFeed {
		t.Fatalf("p: view %v", h.app.view.kind)
	}
	h.key("esc")
	check("back", "Pod · conversations", true, true)
	h.key("1")
	check("1", "Timeline · conversations", true, true)
	h.key("g")
	check("g in the Timeline", "Timeline", true, false)
	h.key("8")
	check("8 again", "Pod", false, false)
}

// With a local feed there's no sign of a Pod view but a way to get one.
func TestNoPodViewWithALocalFeed(t *testing.T) {
	h := newHarness(t, media.ProtoNone)
	h.size(160, 48)
	if got := sideLabels(h.app); got != "Timeline Mentions Threads Bookmarks Discover Feeds Your feed" {
		t.Errorf("sidebar: %s", got)
	}
	h.key("8")
	if h.app.view.kind != vTimeline || len(h.app.toasts) == 0 {
		t.Error("8 opened the Pod view, or said nothing")
	}
	h.key("?")
	if strings.Contains(h.screen(), "everyone on the pod") {
		t.Error("the help lists the Pod view")
	}
	h.key("esc")
	var labels []string
	for _, e := range h.app.paletteEntries() {
		labels = append(labels, e.label)
	}
	all := strings.Join(labels, "|")
	if !strings.Contains(all, "Connect to a pod…") || strings.Contains(all, "Disconnect") || strings.Contains(all, "|Pod|") {
		t.Errorf("commands: %s", all)
	}
}

// The feeds' alert is on the Feeds entry, wherever that is.
func TestFeedsAlertWithAPod(t *testing.T) {
	h := newPodHarness(t)
	h.sync()
	h.app.ix.FeedByURL["https://bob.example/twtxt.txt"].NickChange = "robert"
	h.app.side.build(h.app.ix, h.app.view)
	for _, it := range h.app.side.items {
		if it.v.kind != vFeed && it.alert != (it.v.kind == vFeeds) {
			t.Errorf("%s: alert %v", it.label, it.alert)
		}
	}
}

func TestPodPostComesBackWhenItFails(t *testing.T) {
	h := newPodHarness(t)
	b1 := h.pod.AddTwt(h.bob, minutesAgo(20), "bob writes")
	h.sync()
	write := func(text string) tea.Cmd {
		c := h.app.overlays[len(h.app.overlays)-1].(*composer)
		c.ta.SetValue(text)
		_, cmd := h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		return cmd
	}

	h.pod.Fail(func(*http.Request) int { return 503 })
	h.key("n")
	h.sent(write("hello"))
	if len(h.app.overlays) != 1 || !strings.Contains(h.screen(), "hello") || !strings.Contains(h.toastText(), "still here") {
		t.Fatalf("the twt is gone:\n%s", h.screen())
	}
	h.key("esc")
	if h.app.draft != "hello" {
		t.Errorf("draft %q", h.app.draft)
	}
	h.app.draft = ""

	// A reply too, which as a draft keeps what it answers.
	for h.app.selectedTwt() == nil || h.app.selectedTwt().Hash != b1 {
		h.key("down")
	}
	h.key("R")
	h.sent(write("hi bob"))
	h.key("esc")
	if !strings.HasPrefix(h.app.draft, "(#"+b1+") ") || !strings.HasSuffix(h.app.draft, " hi bob") {
		t.Fatalf("draft %q", h.app.draft)
	}
	want := h.app.draft
	h.pod.Fail(nil)
	h.key("n")
	_, cmd := h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	h.sent(cmd)
	if got := h.pod.Texts(1); len(got) != 1 || got[0] != want {
		t.Errorf("on the pod: %q, want %q", got, want)
	}
	if h.app.draft != "" || len(h.app.overlays) != 0 || !strings.Contains(h.toastText(), "Posted") {
		t.Errorf("after posting: draft %q, %d overlays, %s", h.app.draft, len(h.app.overlays), h.toastText())
	}
}

// There's one draft: a twt that failed replaces another only if you say so.
func TestPodFailedReplyAndAnotherDraft(t *testing.T) {
	h := newPodHarness(t)
	h.pod.AddTwt(h.bob, minutesAgo(20), "bob writes")
	h.sync()
	h.app.draft = "half a thought"
	h.pod.Fail(func(*http.Request) int { return 503 })
	h.key("r")
	c := h.app.overlays[0].(*composer)
	c.ta.SetValue("hi bob")
	_, cmd := h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	h.sent(cmd)
	if h.app.draft != "half a thought" {
		t.Fatalf("a reply that failed left the draft as %q", h.app.draft)
	}
	h.key("esc")
	if !strings.Contains(h.screen(), "Replace your other draft?") {
		t.Fatalf("it doesn't ask:\n%s", h.screen())
	}
	h.key("esc")
	if len(h.app.overlays) != 1 || c.ta.Value() != "hi bob" || h.app.draft != "half a thought" {
		t.Fatalf("going back: %d overlays, %q, draft %q", len(h.app.overlays), c.ta.Value(), h.app.draft)
	}
	h.key("esc", "y")
	if len(h.app.overlays) != 0 || !strings.HasSuffix(h.app.draft, " hi bob") {
		t.Errorf("replacing: %d overlays, draft %q", len(h.app.overlays), h.app.draft)
	}

	// Emptied, it's given up, and the draft stays. Sent again, the same.
	for _, again := range []bool{false, true} {
		h.app.draft = "half a thought"
		h.key("r")
		c = h.app.overlays[0].(*composer)
		c.ta.SetValue("hi again")
		_, cmd = h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		h.sent(cmd)
		if again {
			h.pod.Fail(nil)
			_, cmd = h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			h.sent(cmd)
		} else {
			c.ta.SetValue("")
			h.key("esc")
		}
		if len(h.app.overlays) != 0 || h.app.draft != "half a thought" {
			t.Errorf("again %v: %d overlays, draft %q", again, len(h.app.overlays), h.app.draft)
		}
	}
	if got := h.pod.Texts(1); len(got) != 1 || !strings.HasSuffix(got[0], " hi again") {
		t.Errorf("on the pod: %q", got)
	}
}

// A conversation whose start isn't in the copy is asked for, and the pod
// may not have it either.
func TestPodMissingStart(t *testing.T) {
	h := newPodHarness(t)
	h.pod.AddTwt(h.bob, minutesAgo(20), "(#zzzzzzzzzzzz) @<gone https://gone.example/twtxt.txt> yes")
	h.sync()
	const looking = "looking for the start"
	root := h.app.thread.root
	if root != "zzzzzzzzzzzz" {
		t.Fatalf("shown: %s", root)
	}
	_, cmd := h.app.Update(conversationMsg{root: root})
	if !strings.Contains(h.screen(), looking) {
		t.Errorf("it doesn't say it's looking:\n%s", h.screen())
	}
	for _, m := range runCmd(cmd) {
		h.app.Update(m)
	}
	if s := h.screen(); strings.Contains(s, looking) || !strings.Contains(s, "isn't in any feed you know") {
		t.Errorf("it still looks:\n%s", s)
	}
	if h.app.fetchRest() != nil {
		t.Error("it asks again")
	}
}

func TestPodStatusBar(t *testing.T) {
	h := newPodHarness(t)
	h.sync()
	if s := h.app.renderStatus(); !strings.Contains(ansi.Strip(s), "● ada@"+h.svc.Pod.Host()) {
		t.Errorf("online: %s", ansi.Strip(s))
	}
	h.pod.Fail(func(*http.Request) int { return 503 })
	h.sync()
	if s := ansi.Strip(h.app.renderStatus()); !strings.Contains(s, "offline, showing what's saved") {
		t.Errorf("offline: %s", s)
	}
	if len(h.app.toasts) != 0 {
		t.Errorf("being offline interrupts: %s", h.toastText())
	}
	h.pod.Fail(nil)
	h.pod.Revoke()
	h.sync()
	h.sync()
	if s := ansi.Strip(h.app.renderStatus()); !strings.Contains(s, "connect again") {
		t.Errorf("disconnected: %s", s)
	}
	if n := strings.Count(h.toastText(), "disconnected this app"); n != 1 {
		t.Errorf("told %d times", n)
	}
	if !h.app.applies(ActConnect) {
		t.Error("no way to connect again")
	}
}

// The mentions an account has when it's first copied aren't news.
func TestPodFirstCopyNotifiesNothing(t *testing.T) {
	h := newPodHarness(t)
	me := h.pod.URL + "/~ada/twtxt.txt"
	h.pod.AddTwt(h.bob, minutesAgo(20), "@<ada "+me+"> old news")
	h.sync()
	if len(h.app.ix.Mentions()) != 1 || len(h.app.toasts) != 0 {
		t.Errorf("%d mentions, toasts: %s", len(h.app.ix.Mentions()), h.toastText())
	}
	h.pod.AddTwt(h.bob, minutesAgo(1), "@<ada "+me+"> new")
	h.sync()
	if !strings.Contains(h.toastText(), "@bob mentioned you") {
		t.Errorf("toasts: %s", h.toastText())
	}
}

func TestPodHoldCountsDown(t *testing.T) {
	h := newPodHarness(t)
	h.sync()
	h.pod.HoldUntil(time.Now().Add(3 * time.Minute))
	ch, err := h.svc.Post(context.Background(), "wait")
	if err != nil {
		t.Fatal(err)
	}
	h.app.podChanged(ch)
	h.reindex()
	if s := ansi.Strip(h.app.renderStatus()); !strings.Contains(s, "publishing in 2m") && !strings.Contains(s, "publishing in 3m") {
		t.Errorf("status: %s", s)
	}
	if !strings.Contains(h.toastText(), "publishing in") || !h.app.applies(ActRetryHook) {
		t.Errorf("toast: %s", h.toastText())
	}
	// Quitting doesn't wait for it: the pod publishes by itself.
	h.app.quit()
	if _, ok := h.svc.Holding(); !ok {
		t.Error("quitting published it")
	}
}

func TestPodProfile(t *testing.T) {
	h := newPodHarness(t)
	h.sync()
	h.key("M")
	s := h.screen()
	if !strings.Contains(s, "Your profile") || strings.Contains(s, "Feed URL") || !strings.Contains(s, "Settings on") {
		t.Fatalf("the editor:\n%s", s)
	}
	o := h.app.overlays[0].(*formOverlay)
	o.fm.fields[0].area.SetValue("a person")
	o.fm.fields[1].area.SetValue("My site https://ada.example")
	_, cmd := h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	h.sent(cmd)
	if p := h.pod.SavedProfile(); p.Description != "a person" || len(p.Links) != 1 {
		t.Errorf("saved %+v", p)
	}
}

// "Client" is in the profile of an account whose pod has the setting, once
// the pod has said how it's set, and is left alone otherwise.
func TestPodProfileClient(t *testing.T) {
	h := newPodHarness(t)
	h.sync()
	ctrlS := tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	open := func() (*form, tea.Cmd) {
		t.Helper()
		cmd := h.app.do(ActMetadata)
		return h.app.overlays[0].(*formOverlay).fm, cmd
	}
	save := func() {
		t.Helper()
		_, cmd := h.app.Update(ctrlS)
		h.sent(cmd)
	}

	// An older pod has no such setting.
	fm, answer := open()
	h.app.Update(answer())
	if len(fm.fields) != 2 {
		t.Fatalf("%d fields on a pod without the setting", len(fm.fields))
	}
	save()
	if p := h.pod.SavedProfile(); p.StampClient != nil {
		t.Errorf("saved %+v", p)
	}

	h.pod.StampsClient(true)
	for _, want := range []bool{false, true} {
		fm, answer = open()
		h.app.Update(answer())
		if s := h.screen(); !strings.Contains(s, "Client") || (fm.fields[2].value() == clientOn) == want {
			t.Fatalf("want Client, at %v:\n%s", !want, s)
		}
		h.key("up", "right") // the last field, switched
		save()
		if p := h.pod.SavedProfile(); p.StampClient == nil || *p.StampClient != want {
			t.Errorf("saved %+v, want %v", p, want)
		}
	}

	// Saved before the pod answered: the rest is saved, and this stays.
	h.pod.StampsClient(false)
	fm, _ = open()
	fm.fields[0].area.SetValue("quick")
	save()
	if p := h.pod.SavedProfile(); p.Description != "quick" || p.StampClient == nil || *p.StampClient {
		t.Errorf("saved %+v", p)
	}
}

func TestConnectFromTheInterface(t *testing.T) {
	p := podtest.New("ada")
	defer p.Close()
	h := newHarness(t, media.ProtoNone)
	http.DefaultTransport = &http.Transport{} // not the fixtures' (restored by the harness)
	a := h.app
	a.cfg.Path = a.paths.ConfigFile
	if err := config.WriteNew(a.cfg.Path, a.cfg.Me, "true"); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{160, 48}, {60, 30}} {
		h.size(size[0], size[1])
		a.overlays = nil
		a.do(ActConnect)
		o := a.overlays[0].(*connectOverlay)
		c := o.c
		c.ask(p.URL) // its command asks the pod: do that here
		code, err := c.client.Connect(context.Background(), appName())
		a.Update(connectCodeMsg{c, c.gen, code, err})
		s := h.screen()
		if !strings.Contains(s, "WXYZ-2345") || !strings.Contains(s, "Approve") {
			t.Errorf("at %d wide:\n%s", size[0], s)
		}
		for _, l := range strings.Split(s, "\n") {
			if w := ansi.StringWidth(l); w > size[0] {
				t.Errorf("at %d wide a line takes %d: %q", size[0], w, l)
				break
			}
		}
		// An answer to an earlier attempt changes nothing.
		a.Update(connectPollMsg{c, c.gen - 1, pod.Connected{Token: "x", Nick: "eve"}, nil})
		a.Update(connectPollMsg{c, c.gen, pod.Connected{Pending: true}, nil})
		if _, ok := a.Switched(); ok || len(a.overlays) != 1 {
			t.Fatal("connected before it was approved")
		}
	}
	c := a.overlays[0].(*connectOverlay).c
	p.Approve()
	got, err := c.client.Poll(context.Background(), c.code.DeviceCode)
	a.Update(connectPollMsg{c, c.gen, got, err})
	if sw, ok := a.Switched(); !ok || sw.Account != "ada@"+pod.Host(p.URL) || strings.Join(sw.Notes, "") != "Connected to "+pod.Host(p.URL)+" as ada" {
		t.Errorf("switched %v: %+v", ok, sw)
	}
	cfg, warnings, err := config.Load(a.cfg.Path)
	if err != nil || len(warnings) > 0 || !cfg.OnPod() || cfg.Pod.Nick != "ada" || cfg.Me.Nick != "me" {
		t.Errorf("config: %+v %+v %v %v", cfg.Pod, cfg.Me, warnings, err)
	}
	if tok, _ := pod.HomeOf(a.paths.DataDir, p.URL, "ada").Token(); tok != podtest.Token {
		t.Errorf("token %q", tok)
	}
	if b, _ := os.ReadFile(a.cfg.Path); strings.Contains(string(b), podtest.Token) {
		t.Error("the token is in the config")
	}
}

func TestConnectDeniedOrUnreachable(t *testing.T) {
	p := podtest.New("ada")
	h := newPodHarness(t)
	c := newConnector(h.app.st, h.app.paths, "test", 74, "", "")
	c.ask(p.URL)
	code, _ := c.client.Connect(context.Background(), "x")
	c.update(connectCodeMsg{c, c.gen, code, nil})
	c.update(connectPollMsg{c, c.gen, pod.Connected{}, &pod.Error{Status: 403, Code: pod.CodeDenied}})
	if s := ansi.Strip(c.view(0)); c.step != connectFailed || !strings.Contains(s, "denied") {
		t.Errorf("denied:\n%s", s)
	}
	p.Close()
	c.ask(p.URL)
	_, err := c.client.Connect(context.Background(), "x")
	c.update(connectCodeMsg{c, c.gen, pod.Code{}, err})
	if s := ansi.Strip(c.view(0)); c.step != connectAddress || !strings.Contains(s, "✗ Can't reach "+pod.Host(p.URL)+": connection refused") {
		t.Errorf("unreachable:\n%s", s)
	}
}

func TestDisconnect(t *testing.T) {
	h := newPodHarness(t)
	b1 := h.pod.AddTwt(h.bob, minutesAgo(20), "bob writes")
	h.sync()
	home := pod.HomeOf(h.app.paths.DataDir, h.app.cfg.Pod.URL, "ada")
	if err := home.SaveToken(podtest.Token); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.MarkRead(true, b1); err != nil {
		t.Fatal(err)
	}
	h.app.do(ActDisconnect)
	if s := h.screen(); !strings.Contains(s, "goes back to your feed") {
		t.Errorf("it doesn't say what happens:\n%s", s)
	}
	_, cmd := h.app.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	for _, c := range cmd().(tea.BatchMsg) {
		done := make(chan tea.Msg, 1)
		go func() { done <- c() }()
		select {
		case m := <-done:
			if b, ok := m.(tea.BatchMsg); ok {
				m = b[len(b)-1]()
			}
			if d, ok := m.(disconnectedMsg); ok {
				h.app.Update(d)
			}
		case <-time.After(2 * time.Second): // a toast's clock
		}
	}
	if sw, ok := h.app.Switched(); !ok || sw.Account != "" || len(sw.Notes) != 1 || !strings.HasPrefix(sw.Notes[0], "Disconnected from") || strings.Contains(sw.Notes[0], "but") {
		t.Errorf("switched %v: %+v", ok, sw)
	}
	if h.pod.Unread(b1) {
		t.Error("what waited wasn't sent first")
	}
	if tok, _ := home.Token(); tok != "" {
		t.Error("the token is still here")
	}
	if cfg, _, _ := config.Load(h.app.cfg.Path); cfg.OnPod() || !cfg.HasLocal() {
		t.Errorf("config: %+v %+v", cfg.Pod, cfg.Me)
	}
	if _, _, err := syncErr(h.svc); !pod.Disconnected(err) {
		t.Errorf("the pod still knows the token: %v", err)
	}
}

func syncErr(svc *core.Service) (int, bool, error) {
	ch := make(chan core.SyncEvent, 64)
	go svc.Sync(context.Background(), false, ch)
	var err error
	for ev := range ch {
		if ev.Err != nil {
			err = ev.Err
		}
	}
	return 0, false, err
}

// Setup starts by asking where the feed is, and a pod is one answer.
func TestSetupOnAPod(t *testing.T) {
	p := podtest.New("ada")
	defer p.Close()
	f := newSetupFixture(t)
	f.m.step, f.m.choose = stepStart, true
	f.m.paths.DataDir = filepath.Join(filepath.Dir(f.paths.ConfigFile), "data")
	if s := f.screen(); !strings.Contains(s, "On a pod") || !strings.Contains(s, "In a file on this computer") {
		t.Fatalf("start: %s", s)
	}
	press(f.m, "1")
	if f.m.step != stepWhere {
		t.Fatalf("1 leads to step %v", f.m.step)
	}
	press(f.m, "esc")
	press(f.m, "2")
	if f.m.step != stepConnect {
		t.Fatalf("2 leads to step %v", f.m.step)
	}
	c := f.m.conn
	c.ask(p.URL)
	code, err := c.client.Connect(context.Background(), "x")
	f.m.Update(connectCodeMsg{c, c.gen, code, err})
	f.m.Update(tea.BackgroundColorMsg{}) // restyling keeps the code on screen
	if s := f.screen(); !strings.Contains(s, "WXYZ-2345") {
		t.Errorf("waiting: %s", s)
	}
	p.Approve()
	got, err := c.client.Poll(context.Background(), c.code.DeviceCode)
	f.m.Update(connectPollMsg{c, c.gen, got, err})
	if f.m.result == nil || !f.m.result.OnPod() || f.m.result.HasLocal() {
		t.Fatalf("result: %+v", f.m.result)
	}

	// Later, back without a pod: setting up a file keeps the config.
	if err := config.ClearPod(f.paths.ConfigFile); err != nil {
		t.Fatal(err)
	}
	if err := config.SetTheme(f.paths.ConfigFile, "nord"); err != nil {
		t.Fatal(err)
	}
	m := newSetup(f.paths, "test", nil, nil)
	m.url, m.file, m.src = "https://me.example/twtxt.txt", f.file, srcNew
	if _, msg := m.submitYou([]string{"me", "true"}); msg != "" {
		t.Fatal(msg)
	}
	if cfg := m.result; cfg == nil || !cfg.HasLocal() || cfg.UI.Theme != "nord" || cfg.Publish.Hook != "true" {
		t.Errorf("config after setup: %+v", cfg)
	}
}

// An edit changes a twt's hash: the list and the thread pane go along.
func TestEditedTwtStaysShown(t *testing.T) {
	ctx := context.Background()
	const gone = "isn't in any feed you know"
	// pick selects the twt hash in the list.
	pick := func(h *podHarness, hash string) {
		t := h.t
		t.Helper()
		for i, it := range h.app.list.items {
			switch it := it.(type) {
			case twtItem:
				if it.t.Hash != hash {
					continue
				}
			case convItem:
				if it.c.Root != hash {
					continue
				}
			default:
				continue
			}
			h.app.list.cursor = i
			h.app.syncThread()
			return
		}
		t.Fatalf("%s isn't in the list", hash)
	}
	shows := func(h *podHarness, hash string) {
		t := h.t
		t.Helper()
		if tw := h.app.thread.selectedTwt(); tw == nil || tw.Hash != hash || h.app.thread.focus != hash {
			t.Errorf("the thread pane is at %+v (focus %s), want %s", tw, h.app.thread.focus, hash)
		}
		if strings.Contains(h.screen(), gone) {
			t.Errorf("the old twt is still looked for:\n%s", h.screen())
		}
	}
	listAt := func(h *podHarness, hash string) {
		t := h.t
		t.Helper()
		switch it := h.app.list.selected().(type) {
		case twtItem:
			if it.t.Hash == hash {
				return
			}
		case convItem:
			if it.c.Root == hash {
				return
			}
		}
		t.Errorf("the list is at %q, want %s", h.app.list.selectedKey(), hash)
	}
	edit := func(h *podHarness, hash, text string) string {
		t := h.t
		t.Helper()
		ch, err := h.svc.Edit(ctx, hash, text, true)
		if err != nil {
			t.Fatal(err)
		}
		h.app.podChanged(ch)
		h.reindex()
		return ch.Hash
	}

	for _, focus := range []pane{paneList, paneThread} {
		for _, grouped := range []bool{false, true} {
			t.Run(fmt.Sprintf("focus %d grouped %v", focus, grouped), func(t *testing.T) {
				h := newPodHarness(t)
				h.app.grouped = grouped
				h.pod.AddTwt(h.bob, minutesAgo(5), "bob writes")
				x := h.pod.AddTwt(1, minutesAgo(20), "helo")
				h.sync()
				pick(h, x)
				h.app.focus = focus
				now := edit(h, x, "hello")
				shows(h, now)
				listAt(h, now)
				if h.app.focus != focus {
					t.Errorf("the focus moved to %d", h.app.focus)
				}
			})
		}
	}

	t.Run("reply", func(t *testing.T) {
		h := newPodHarness(t)
		root := h.pod.AddTwt(h.bob, minutesAgo(30), "bob writes")
		x := h.pod.AddTwt(1, minutesAgo(20), "(#"+root+") helo")
		h.pod.AddTwt(h.bob, minutesAgo(10), "(#"+root+") bye")
		h.sync()
		pick(h, x)
		now := edit(h, x, "(#"+root+") hello")
		shows(h, now)
		listAt(h, now)
		if h.app.thread.root != root || len(h.app.thread.rows) != 3 {
			t.Errorf("conversation %s with %d rows, want %s with 3", h.app.thread.root, len(h.app.thread.rows), root)
		}
	})

	t.Run("yours with replies", func(t *testing.T) {
		h := newPodHarness(t)
		x := h.pod.AddTwt(1, minutesAgo(20), "helo")
		h.pod.AddTwt(h.bob, minutesAgo(10), "(#"+x+") hi")
		h.sync()
		pick(h, x)
		now := edit(h, x, "hello")
		shows(h, now)
		listAt(h, now)
	})

	t.Run("search", func(t *testing.T) {
		h := newPodHarness(t)
		h.pod.AddTwt(h.bob, minutesAgo(5), "a zebra")
		x := h.pod.AddTwt(1, minutesAgo(20), "zebra crosing")
		h.sync()
		h.app.Update(h.app.runSearch("zebra", false)())
		pick(h, x)
		now := edit(h, x, "zebra crossing")
		listAt(h, now)
		h.app.Update(h.app.runSearch("zebra", true)())
		shows(h, now)
		listAt(h, now)
	})

	// A bookmark stays on the old twt, and so does the list.
	t.Run("bookmarks", func(t *testing.T) {
		h := newPodHarness(t)
		other := h.pod.AddTwt(h.bob, minutesAgo(5), "bob writes")
		x := h.pod.AddTwt(1, minutesAgo(20), "helo")
		h.sync()
		for _, hash := range []string{other, x} {
			if err := h.svc.SetBookmark(hash, true); err != nil {
				t.Fatal(err)
			}
		}
		h.reindex()
		h.app.setView(view{kind: vBookmarks}, false)
		pick(h, x)
		shows(h, edit(h, x, "hello"))
		listAt(h, x)
	})

	// Someone else's edit, with and without replies to what it was.
	for _, replied := range []bool{false, true} {
		t.Run(fmt.Sprintf("theirs, replied %v", replied), func(t *testing.T) {
			h := newPodHarness(t)
			at := minutesAgo(20)
			h.pod.AddTwt(h.bob, minutesAgo(5), "something else")
			x := h.pod.AddTwt(h.bob, at, "helo")
			if replied {
				h.pod.AddTwt(1, minutesAgo(10), "(#"+x+") hi")
			}
			h.sync()
			pick(h, x)
			h.pod.RemoveTwt(x)
			now := h.pod.AddTwt(h.bob, at, "hello")
			h.sync()
			if replied {
				shows(h, x) // still the conversation you were reading
			} else {
				shows(h, now)
			}
			listAt(h, now)
		})
	}

	t.Run("deleted", func(t *testing.T) {
		h := newPodHarness(t)
		other := h.pod.AddTwt(h.bob, minutesAgo(5), "bob writes")
		x := h.pod.AddTwt(1, minutesAgo(20), "helo")
		h.sync()
		pick(h, x)
		h.app.focus = paneThread
		ch, err := h.svc.Delete(ctx, x)
		if err != nil {
			t.Fatal(err)
		}
		h.app.podChanged(ch)
		h.reindex()
		shows(h, other)
		listAt(h, other)
		if h.app.focus != paneList {
			t.Error("the thread pane kept the focus, at another twt")
		}
	})
}
