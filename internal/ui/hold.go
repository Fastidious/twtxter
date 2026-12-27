package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/core"
)

// Delayed publishing ([publish] delay): new twts and replies are saved
// right away but published only after delay_for, so they can still be
// edited or deleted first (see core.HoldChange). The status bar counts
// down; P publishes at once. Quitting publishes at once too, and quits only
// once that worked (ctrl+c while it waits quits anyway). Hiding (ctrl+z)
// leaves the countdown to the twtxter in the background.

type holdTickMsg struct{}

// publish runs the publish hook for a change saved to your feed, unless
// the change waits for a hold.
func (a *App) publish(ch core.Change) tea.Cmd {
	h, held := a.svc.HoldChange(ch, time.Now())
	if !held {
		return a.runHook(ch)
	}
	a.cache = map[string]string{} // cards mark held twts
	what := capitalize(ch.Summary)
	if h.Due(time.Now()) {
		// Nothing held is left (the held twt was deleted): publish now.
		rel, _ := a.svc.Release()
		rel.Summary = ch.Summary
		return a.runHook(rel)
	}
	msg := what + " · publishing in " + fmtLeft(h.Left(time.Now()))
	if ch.Action == "post" {
		k := a.keys
		msg += fmt.Sprintf(". Until then you can edit (%s) or delete (%s) it; %s publishes now.", k.First(ActEdit), k.First(ActDelete), k.First(ActRetryHook))
	}
	return tea.Batch(a.toast(toastInfo, msg), a.holdTick())
}

// holdTick ticks every second while a publish is held, for the countdown
// in the status bar and to publish it on time.
func (a *App) holdTick() tea.Cmd {
	if a.holdTicking {
		return nil
	}
	if _, ok := a.svc.Holding(); !ok {
		return nil
	}
	a.holdTicking = true
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return holdTickMsg{} })
}

func (a *App) onHoldTick() tea.Cmd {
	a.holdTicking = false
	h, ok := a.svc.Holding()
	if !ok {
		a.cache = map[string]string{} // a pod publishes on time by itself
		return a.syncSoon()
	}
	if !h.Due(time.Now()) {
		return a.holdTick()
	}
	return a.releaseHold()
}

// releaseHold publishes what is held now.
func (a *App) releaseHold() tea.Cmd {
	if a.onPod() {
		svc := a.svc
		return a.runChange(func(ctx context.Context) (core.Change, error) {
			return core.Change{Action: "release", Summary: "published"}, svc.ReleasePod(ctx)
		})
	}
	ch, ok := a.svc.Release()
	if !ok {
		return nil
	}
	a.cache = map[string]string{}
	ch.Summary = republish
	return a.runHook(ch)
}

// quit quits, publishing a held publish first, and letting a publish
// under way finish: twtxter quits once your feed is published, and stays
// open if that fails.
func (a *App) quit() tea.Cmd {
	if a.quitting && a.onPod() {
		return a.toast(toastInfo, "Still sending to "+a.svc.Pod.Host()+": twtxter quits once that's done (ctrl+c quits now)")
	}
	if a.onPod() {
		return a.quitPod()
	}
	if a.quitting {
		verb := "quits"
		if a.next != nil {
			verb = "switches"
		}
		return a.toast(toastInfo, "Still publishing your feed: twtxter "+verb+" once it's published (ctrl+c quits now)")
	}
	if _, ok := a.svc.Holding(); ok {
		a.quitting = true
		return tea.Batch(a.toast(toastInfo, "Publishing your feed before "+a.leaving()+"…"), a.releaseHold())
	}
	if a.hooksRunning > 0 {
		a.quitting = true
		return a.toast(toastInfo, "Publishing your feed before "+a.leaving()+"…")
	}
	return a.quitNow()
}

// leaving is what quitting is for.
func (a *App) leaving() string {
	switch {
	case a.next == nil:
		return "quitting"
	case a.next.Remove != nil:
		return "removing it"
	}
	return "switching"
}

func (a *App) quitNow() tea.Cmd {
	_ = a.svc.Store.Set("session_end", time.Now().Format(time.RFC3339))
	_ = a.svc.Store.Set(keyHiddenDraft, a.draft)
	return tea.Quit
}

// quitAfterHook finishes a quit that waited for publishing: it quits once
// every publish is done, unless one failed.
func (a *App) quitAfterHook(r core.HookResult) tea.Cmd {
	if !a.quitting {
		return nil
	}
	if r.Err != nil {
		return a.stay()
	}
	if a.hooksRunning > 0 {
		return nil
	}
	if _, ok := a.svc.Holding(); ok {
		return nil // changed meanwhile: that publishes next
	}
	a.quitting = false
	return a.quitNow()
}

// holdStatus is the countdown in the status bar, "" when nothing is held.
func (a *App) holdStatus() string {
	h, ok := a.svc.Holding()
	if !ok {
		return ""
	}
	return a.st.accent.Render("◷") + a.st.muted.Render(" publishing in "+fmtLeft(h.Left(time.Now()))+" ("+a.keys.Keys(ActRetryHook)+" now)")
}

// heldTwtNote marks a twt of yours that isn't published yet, in cards and
// threads; "" for every other twt.
func (a *App) heldTwtNote(hash string) string {
	if !a.svc.Held(hash) {
		return ""
	}
	return " " + a.st.accent.Render("· ◷ not published yet")
}

// fmtLeft writes a countdown: "2m 05s", "41s".
func fmtLeft(d time.Duration) string {
	s := int((d + time.Second - 1) / time.Second) // round up: never "0s" early
	if s >= 60 {
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
	return fmt.Sprintf("%ds", s)
}

func capitalize(s string) string {
	if s == "" {
		return "Saved"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// publishHeld is the background twtxter's part (see runBackground): it
// publishes a held publish once it's due, printing how that went. When
// the interface opens and stops it mid-publish, the hold stays for the
// interface to publish.
func (a *App) publishHeld(ctx context.Context) {
	if a.onPod() {
		return // the pod does
	}
	h, ok := a.svc.Holding()
	if !ok || !h.Due(time.Now()) {
		return
	}
	r := a.svc.RunHook(ctx, h.Change)
	if ctx.Err() != nil {
		return
	}
	if r.Err != nil {
		a.svc.Release() // like any failed publish: P retries
		a.printOut("\r\n" + a.st.err.Render("[twtxter] Publishing your feed failed: "+r.Err.Error()+". Run twtxter and press "+a.keys.First(ActRetryHook)+" to retry.") + "\r\n")
		return
	}
	a.printOut("\r\n" + a.st.faint.Render("[twtxter] Published your feed") + "\r\n")
}
