package ui

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
)

// delayedHarness has a publish hook that logs each publish, and
// [publish] delay on.
func delayedHarness(t *testing.T, hook string) (*harness, string) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	log := filepath.Join(filepath.Dir(h.app.cfg.Me.FeedFile), "published.log")
	if hook == "" {
		hook = `echo "$TWTXTER_ACTION" >> "$TWTXTER_FEED_DIR/published.log"`
	}
	h.app.cfg.Publish.Hook = hook
	h.app.cfg.Publish.Delay = true
	h.app.cfg.Publish.DelayFor = config.Duration{Duration: 3 * time.Minute}
	return h, log
}

// post saves a twt as the composer does and hands the change to the app.
func (h *harness) post(text string) core.Change {
	h.t.Helper()
	ch, err := h.svc.Post(context.Background(), text)
	if err != nil {
		h.t.Fatal(err)
	}
	h.app.onChange(changeMsg{ch, nil})
	ix, err := h.svc.BuildIndex()
	if err != nil {
		h.t.Fatal(err)
	}
	h.app.Update(indexMsg{ix: ix})
	return ch
}

// publishNow runs the publish a release started (hooksRunning counts it),
// delivering its result as the runtime would.
func (h *harness) publishNow(ch core.Change) core.HookResult {
	h.t.Helper()
	r := h.svc.RunHook(context.Background(), ch)
	h.app.onHook(r)
	return r
}

func statusLine(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	return lines[len(lines)-1]
}

func lastToast(a *App) string {
	if len(a.toasts) == 0 {
		return ""
	}
	return a.toasts[len(a.toasts)-1].text
}

func TestDelayedPublish(t *testing.T) {
	h, log := delayedHarness(t, "")
	ch := h.post("helo world")

	if _, err := os.Stat(log); err == nil {
		t.Fatal("published right away")
	}
	if !strings.HasPrefix(lastToast(h.app), "Posted · publishing in 3m 00s") {
		t.Errorf("toast = %q", lastToast(h.app))
	}
	if !h.app.holdTicking {
		t.Error("no countdown")
	}
	h.key("7", "down") // your feed: the new twt is first, after the profile
	h.app.toasts = nil
	s := h.screen()
	if !strings.Contains(statusLine(s), "◷ publishing in 3m 00s (P now)") && !strings.Contains(statusLine(s), "publishing in 2m 59s") {
		t.Errorf("no countdown in the status bar:\n%s", s)
	}
	if !strings.Contains(s, "· ◷ not published yet") || !strings.Contains(s, "◷ now") {
		t.Errorf("the held twt isn't marked:\n%s", s)
	}

	// The countdown ticks on, then publishes.
	if cmd := h.app.onHoldTick(); cmd == nil || h.app.hooksRunning != 0 {
		t.Fatal("published early, or stopped counting down")
	}
	hold, _ := h.svc.Holding()
	h.svc.Release()
	h.svc.HoldChange(core.Change{Action: "post", Hash: ch.Hash, Files: hold.Change.Files}, time.Now().Add(-time.Hour))
	h.app.holdTicking = false
	if h.app.onHoldTick() == nil || h.app.hooksRunning != 1 {
		t.Fatal("not published when due")
	}
	if _, ok := h.svc.Holding(); ok {
		t.Error("still holding while publishing")
	}
	if r := h.publishNow(hold.Change); r.Err != nil {
		t.Fatal(r.Err)
	}
	if b, _ := os.ReadFile(log); string(b) != "post\n" {
		t.Errorf("published %q", b)
	}
	h.app.toasts = nil
	if s := h.screen(); strings.Contains(s, "◷") {
		t.Errorf("still marked as held:\n%s", s)
	}
}

// P publishes at once; a later change publishes right away again.
func TestPublishHeldNow(t *testing.T) {
	h, log := delayedHarness(t, "")
	h.post("hello")
	hold, _ := h.svc.Holding()
	if h.app.do(ActRetryHook) == nil || h.app.hooksRunning != 1 {
		t.Fatal("P didn't publish")
	}
	h.publishNow(hold.Change)
	if b, _ := os.ReadFile(log); string(b) != "post\n" {
		t.Errorf("published %q", b)
	}
	if h.svc.Unpublished() {
		t.Error("still unpublished")
	}
}

// Deleting the held twt leaves nothing to wait for.
func TestDeleteHeldTwtPublishes(t *testing.T) {
	h, _ := delayedHarness(t, "")
	ch := h.post("oops")
	del, err := h.svc.Delete(context.Background(), ch.Hash)
	if err != nil {
		t.Fatal(err)
	}
	h.app.onChange(changeMsg{del, nil})
	if _, ok := h.svc.Holding(); ok || h.app.hooksRunning != 1 {
		t.Errorf("deleting the held twt didn't publish (running %d)", h.app.hooksRunning)
	}
}

// Quitting publishes first, and quits only once that worked.
func TestQuitPublishesHeld(t *testing.T) {
	h, log := delayedHarness(t, "")
	h.post("hello")
	hold, _ := h.svc.Holding()
	h.app.do(ActQuit)
	if !h.app.quitting || h.app.hooksRunning != 1 {
		t.Fatal("quit didn't publish first")
	}
	h.app.do(ActQuit) // impatient
	if !h.app.quitting || !strings.Contains(lastToast(h.app), "quits once it's published (ctrl+c quits now)") {
		t.Errorf("second q: quitting %v, toast %q", h.app.quitting, lastToast(h.app))
	}
	r := h.publishNow(hold.Change)
	cmd := h.app.quitAfterHook(r)
	if cmd == nil {
		t.Fatal("didn't quit after publishing")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("didn't quit after publishing")
	}
	if b, _ := os.ReadFile(log); string(b) != "post\n" {
		t.Errorf("published %q", b)
	}
}

func TestQuitStaysWhenPublishFails(t *testing.T) {
	h, _ := delayedHarness(t, "echo nope; exit 1")
	h.post("hello")
	hold, _ := h.svc.Holding()
	h.app.do(ActQuit)
	r := h.publishNow(hold.Change)
	if h.app.quitAfterHook(r) != nil || h.app.quitting {
		t.Fatal("quit although publishing failed")
	}
	if !strings.Contains(lastToast(h.app), "publishing your feed failed") {
		t.Errorf("toast = %q", lastToast(h.app))
	}
	// Asked again, it quits: the failure was shown.
	if _, ok := h.app.do(ActQuit)().(tea.QuitMsg); !ok {
		t.Error("second quit didn't quit")
	}
}

// Hidden in the background, twtxter publishes on time.
func TestBackgroundPublishesHeld(t *testing.T) {
	h, log := delayedHarness(t, "")
	ch := h.post("hello")
	var out bytes.Buffer
	h.app.out = &out
	h.app.publishHeld(context.Background())
	if _, err := os.Stat(log); err == nil {
		t.Fatal("published before it was due")
	}
	h.svc.Release()
	h.svc.HoldChange(ch, time.Now().Add(-time.Hour))
	h.app.publishHeld(context.Background())
	if b, _ := os.ReadFile(log); string(b) != "post\n" {
		t.Errorf("published %q", b)
	}
	if _, ok := h.svc.Holding(); ok {
		t.Error("still holding")
	}
	if !strings.Contains(out.String(), "Published your feed") {
		t.Errorf("printed %q", out.String())
	}
}

func TestPublishingSettingsDelay(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(cfgPath, h.app.cfg.Me, "true"); err != nil {
		t.Fatal(err)
	}
	h.app.cfg.Path = cfgPath
	h.app.cfg.Publish.Hook = "true"
	h.app.openPublishSettings()
	o := h.app.overlays[len(h.app.overlays)-1].(*publishOverlay)
	if !strings.Contains(o.View(h.app), "● Off") {
		t.Errorf("delay not shown off:\n%s", o.View(h.app))
	}
	h.key("tab", "tab", "right", "tab")
	o.fm.fields[3].input.SetValue("40m")
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if len(h.app.overlays) != 0 {
		t.Fatalf("form didn't close on save: err=%q", o.fm.err)
	}
	cfg, warnings, err := config.Load(cfgPath)
	if err != nil || len(warnings) > 0 || !cfg.Publish.Delay || cfg.Publish.DelayFor.Duration != 40*time.Minute {
		t.Fatalf("config: %+v %v %v", cfg.Publish, warnings, err)
	}
	if !h.app.cfg.Publish.Delay {
		t.Error("not applied")
	}

	// Out of range: the form says so and stays open.
	h.app.openPublishSettings()
	o = h.app.overlays[len(h.app.overlays)-1].(*publishOverlay)
	o.fm.fields[3].input.SetValue("2h")
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if len(h.app.overlays) != 1 || !strings.Contains(o.fm.err, "between 10s and 1h") {
		t.Errorf("2h accepted: err %q", o.fm.err)
	}
}

// A publish under way finishes before twtxter quits, also without a delay;
// ctrl+c quits without waiting.
func TestQuitWaitsForPublish(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.app.cfg.Publish.Hook = "true"
	h.app.runHook(core.Change{Action: "follow", Summary: "followed lyse"})
	h.app.do(ActQuit)
	if !h.app.quitting {
		t.Fatal("quit while publishing")
	}
	r := h.publishNow(core.Change{Action: "follow", Summary: "followed lyse"})
	if cmd := h.app.quitAfterHook(r); cmd == nil {
		t.Fatal("didn't quit once published")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("didn't quit once published")
	}

	h.app.runHook(core.Change{Action: "follow"})
	h.app.do(ActQuit)
	cmd := h.app.onKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("ctrl+c didn't quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("ctrl+c didn't quit")
	}
}
