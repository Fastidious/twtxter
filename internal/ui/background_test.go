package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/background"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

func ctrlZ() tea.KeyPressMsg { return tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl} }

// allowHide lets twtxter hide although tests don't run in a terminal.
func allowHide(t *testing.T, err error) {
	orig := canHide
	canHide = func() error { return err }
	t.Cleanup(func() { canHide = orig })
}

func toastTexts(a *App) string {
	var b strings.Builder
	for _, t := range a.toasts {
		b.WriteString(t.text + "\n")
	}
	return b.String()
}

func TestHide(t *testing.T) {
	allowHide(t, nil)
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(120, 40)
	var got []background.Terminal
	h.app.hide = func(t background.Terminal) error {
		got = append(got, t)
		return nil
	}
	h.app.draft = "half a thought"
	_, cmd := h.app.Update(ctrlZ())
	if len(got) != 1 || got[0].Term != "test" || !got[0].Dark {
		t.Fatalf("started in the background with %+v", got)
	}
	if !h.app.Hidden() {
		t.Error("not hidden")
	}
	quits := false
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(tea.QuitMsg); ok {
			quits = true
		}
	}
	if !quits {
		t.Error("the interface didn't quit")
	}
	if d := h.svc.Store.Get(keyHiddenDraft); d != "half a thought" {
		t.Errorf("draft kept as %q", d)
	}
}

func TestHideRefused(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(120, 40)
	started := 0
	h.app.hide = func(background.Terminal) error { started++; return nil }

	allowHide(t, background.ErrNoShell)
	h.app.Update(ctrlZ())
	if started != 0 || h.app.Hidden() || !strings.Contains(toastTexts(h.app), "no shell to go back to") {
		t.Errorf("without a shell: started %d, hidden %v, toasts %q", started, h.app.Hidden(), toastTexts(h.app))
	}

	allowHide(t, nil)
	h.app.hide = func(background.Terminal) error { return errors.New("it didn't start") }
	h.app.Update(ctrlZ())
	if h.app.Hidden() || !strings.Contains(toastTexts(h.app), "it didn't start") {
		t.Errorf("failed start: hidden %v, toasts %q", h.app.Hidden(), toastTexts(h.app))
	}
}

func TestRestoreHidden(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	st := h.svc.Store
	st.Set(keyHiddenDraft, "half a thought")
	st.Set(keyAwayNew, "3")
	st.Set(keyAwayMentions, "1")
	h.app.Init()
	if h.app.draft != "half a thought" {
		t.Errorf("draft = %q", h.app.draft)
	}
	if want := "While you were away: 3 new twts · 1 mention"; !strings.Contains(toastTexts(h.app), want) {
		t.Errorf("toasts %q, want %q", toastTexts(h.app), want)
	}
	for _, k := range []string{keyHiddenDraft, keyAwayNew, keyAwayMentions} {
		if v := st.Get(k); v != "" {
			t.Errorf("%s left as %q", k, v)
		}
	}
}

// backgroundRun runs the background loop once over what the fixture
// feeds now hold, returning what it printed.
func backgroundRun(t *testing.T, h *harness) string {
	t.Helper()
	a := h.app
	var out bytes.Buffer
	a.out = &out
	if a.bgMark == 0 {
		for _, tw := range a.ix.All {
			a.bgMark = max(a.bgMark, tw.ID)
		}
	}
	h.svc.Store.ScheduleNow()
	runs := 0
	gone := func() bool { runs++; return runs > 1 }
	if err := a.runBackground(context.Background(), gone, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestBackgroundNotices(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	now := time.Now()
	h.fx.AddTwt("lyse", now.Add(-time.Minute), "Fresh twt from lyse")
	h.fx.AddTwt("movq", now, "@<me "+h.fx.MeURL+"> are you there?")
	// Your own twts aren't news.
	f, err := os.OpenFile(h.app.cfg.Me.FeedFile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(twtxt.FormatTwtLine(now.UTC().Truncate(time.Second), "Talking to myself") + "\n")
	f.Close()

	out := backgroundRun(t, h)
	lines := strings.Split(strings.Trim(out, "\r\n\a"), "\r\n")
	if len(lines) != 2 {
		t.Fatalf("printed %q, want two lines", out)
	}
	if !strings.HasPrefix(lines[0], "[twtxter] ") || !strings.HasSuffix(lines[0], " lyse: Fresh twt from lyse") {
		t.Errorf("line 1 = %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], " movq mentioned you: @me are you there?") {
		t.Errorf("line 2 = %q", lines[1])
	}
	if strings.Contains(out, "myself") {
		t.Error("printed your own twt")
	}
	if !strings.HasSuffix(out, "\a") { // the test terminal's notification
		t.Errorf("no notification after %q", out)
	}
	st := h.svc.Store
	if n, m := st.Get(keyAwayNew), st.Get(keyAwayMentions); n != "1" || m != "1" {
		t.Errorf("away counts %s new, %s mentions", n, m)
	}

	// Nothing new: nothing printed, nothing printed twice.
	if out := backgroundRun(t, h); out != "" {
		t.Errorf("printed again: %q", out)
	}
}

func TestBackgroundBurst(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	now := time.Now()
	for i := range 9 {
		h.fx.AddTwt("lyse", now.Add(time.Duration(i-10)*time.Minute), fmt.Sprintf("Burst twt %d", i+1))
	}
	out := backgroundRun(t, h)
	lines := strings.Split(strings.Trim(out, "\r\n"), "\r\n")
	if len(lines) != maxNotices+1 {
		t.Fatalf("printed %d lines: %q", len(lines), out)
	}
	// The newest, oldest first.
	for i, l := range lines[:maxNotices] {
		if want := fmt.Sprintf("Burst twt %d", i+5); !strings.HasSuffix(l, want) {
			t.Errorf("line %d = %q, want it to end with %q", i+1, l, want)
		}
	}
	if want := "[twtxter] …and 4 more new twts"; lines[maxNotices] != want {
		t.Errorf("last line = %q, want %q", lines[maxNotices], want)
	}
}
