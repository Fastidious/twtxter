package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/store"
)

// An account on a pod (see core/podsync.go). The interface is the one of a
// local feed, with these differences: the pod says when there's something
// to sync, and it publishes, so nothing here does; what you send needs the
// pod, so a twt it didn't get comes back as you wrote it; and there's a
// Pod view, of everyone with an account there.

type (
	liveMsg         struct{} // something changed on the pod
	syncSoonMsg     struct{}
	conversationMsg struct {
		root  string
		asked bool // the pod answered: added says whether it had more of it
		added bool
		err   error
	}
	// sentMsg is how sending something to the pod went; from is what it
	// was written in.
	sentMsg struct {
		from overlay
		ch   core.Change
		err  error
	}
	disconnectedMsg struct {
		note string
		err  error
	}
)

func (a *App) onPod() bool { return a.svc.Pod != nil }

// podSays is an error as a sentence. One that starts with the pod's name
// keeps it as it's written: twtxter.com.
func podSays(err error, client *pod.Client) string {
	s := err.Error()
	if strings.HasPrefix(s, client.Host()) {
		return s
	}
	return capitalize(s)
}

// Close ends what the interface has running on its own.
func (a *App) Close() { a.stop() }

// applies reports whether an action makes sense for the account: a pod
// does some things by itself, and others only exist on one.
func (a *App) applies(act Action) bool {
	switch act {
	case ActView8:
		return a.onPod() || a.svc.LocalActive()
	case ActDisconnect:
		return a.onPod()
	case ActConnect:
		if !a.onPod() {
			return true
		}
		st, _ := a.svc.PodStatus()
		return st == core.PodLost
	case ActPublishCfg, ActSyncCfg:
		return !a.onPod()
	case ActRetryHook:
		_, holding := a.svc.Holding()
		return holding || !a.onPod()
	}
	return true
}

// whyNot explains an action that doesn't apply.
func (a *App) whyNot(act Action) tea.Cmd {
	if !a.onPod() {
		return a.toast(toastInfo, "That needs an account on a pod. Open the commands ("+a.keys.First(ActPalette)+") and choose “Connect to a pod”")
	}
	host := a.svc.Pod.Host()
	switch act {
	case ActConnect:
		return a.toast(toastInfo, "You're connected to "+host+" already. To use another account too, open the accounts ("+a.keys.First(ActAccounts)+") and choose “Add a pod account”")
	case ActSyncCfg:
		return a.toast(toastInfo, host+" fetches feeds for you, so there's nothing to set here")
	}
	return a.toast(toastInfo, host+" publishes your feed for you")
}

// Syncing.

// startLive listens to what happens on the pod, for as long as the
// interface is open.
func (a *App) startLive() tea.Cmd {
	if !a.onPod() {
		return nil
	}
	a.live = make(chan struct{}, 1)
	live := a.live
	go a.svc.Live(a.ctx, func() {
		select {
		case live <- struct{}{}:
		default: // told already
		}
	})
	return a.waitLive()
}

func (a *App) waitLive() tea.Cmd {
	live, ctx := a.live, a.ctx
	return func() tea.Msg {
		select {
		case <-live:
			return liveMsg{}
		case <-ctx.Done():
			return nil
		}
	}
}

// syncSoon syncs with the pod in a second: what happens until then goes
// together, such as the twts read while moving down a list.
func (a *App) syncSoon() tea.Cmd {
	if !a.onPod() || a.syncQueued {
		return nil
	}
	a.syncQueued = true
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return syncSoonMsg{} })
}

func (a *App) onSyncSoon() tea.Cmd {
	a.syncQueued = false
	if a.syncing {
		a.syncAgain = true
		return nil
	}
	return a.startSync(false)
}

// onPodSync is onSync for a pod. Losing the connection isn't an error to
// interrupt with: the status bar says so, and what's saved still works.
func (a *App) onPodSync(msg syncEventMsg) tea.Cmd {
	if !msg.ok {
		a.syncing, a.syncAsked = false, false
		a.lastSync = time.Now()
		if a.syncAgain {
			a.syncAgain = false
			return a.startSync(false)
		}
		return nil
	}
	ev := msg.ev
	cmds := []tea.Cmd{waitSync(a.syncCh)}
	if ev.Copied > 0 {
		a.copied = ev.Copied
	}
	if ev.Changed || len(ev.New) > 0 {
		cmds = append(cmds, a.reload())
	}
	if ev.Done && ev.Err != nil {
		switch st, _ := a.svc.PodStatus(); {
		case st == core.PodLost && !a.toldLost:
			a.toldLost = true
			cmds = append(cmds, a.toast(toastErr, a.svc.Pod.Host()+" disconnected this app. What's saved is still here. Open the commands ("+a.keys.First(ActPalette)+") and choose “Connect again”"))
		case a.syncAsked || st == core.PodOnline: // asked for, or not about the connection
			cmds = append(cmds, a.toast(toastErr, podSays(a.svc.PodError(ev.Err), a.svc.Pod)))
		}
	}
	return tea.Batch(cmds...)
}

// podStatus is whose account it is and how the connection is doing, in the
// status bar.
func (a *App) podStatus() string {
	st, who := a.st, a.st.muted.Render(" "+a.who())+a.st.faint.Render(" · ")
	switch s, _ := a.svc.PodStatus(); {
	case s == core.PodLost:
		return st.err.Render("✗") + who + st.err.Render("disconnected: connect again")
	case s == core.PodOffline:
		return st.warn.Render("⚠") + who + st.warn.Render("offline, showing what's saved")
	case a.ix.Copying:
		what := " copying your account"
		if a.copied > 0 {
			what += fmt.Sprintf(" · %d %s", a.copied, plural(a.copied, "twt", "twts"))
		}
		return st.accent.Render(a.spinner()) + who + st.muted.Render(strings.TrimSpace(what))
	case a.syncAsked:
		return st.accent.Render(a.spinner()) + who + st.muted.Render("syncing")
	}
	return st.success.Render("●") + st.muted.Render(" "+a.who())
}

// Reading.

// fetchRest asks the pod for the rest of the conversation shown, once it
// has been on screen for a moment: replies by people you don't follow
// aren't part of the copy until then.
func (a *App) fetchRest() tea.Cmd {
	root := a.thread.root
	if _, asked := a.asked[root]; asked || root == "" {
		return nil
	}
	return tea.Tick(400*time.Millisecond, func(time.Time) tea.Msg { return conversationMsg{root: root} })
}

func (a *App) onConversation(msg conversationMsg) tea.Cmd {
	_, asked := a.asked[msg.root]
	switch {
	case msg.err != nil:
		delete(a.asked, msg.root) // the next time it's opened
	case msg.asked:
		a.asked[msg.root] = true
		if msg.added {
			return a.reload()
		}
	case !asked && a.thread.root == msg.root:
		a.asked[msg.root] = false
		svc, ctx, root := a.svc, a.ctx, msg.root
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			added, err := svc.PodConversation(ctx, root)
			return conversationMsg{root: root, asked: true, added: added, err: err}
		}
	}
	return nil
}

// lookingFor reports whether the start of a conversation is still being
// looked for. A pod says when it doesn't have it either.
func (a *App) lookingFor(root string) bool {
	if !a.onPod() {
		return true
	}
	answered, asked := a.asked[root]
	return asked && !answered
}

// fetchFeed has the pod open the feed of someone you don't follow, the
// first time you look at it: the copy has only what they wrote in
// conversations you've seen.
func (a *App) fetchFeed(id int64) tea.Cmd {
	f := a.ix.Feeds[id]
	if !a.onPod() || f == nil || f.Kind != store.KindPeek || f.OnPod || a.peeked[f.URL] {
		return nil
	}
	a.peeked[f.URL] = true
	return a.peek(f.URL)
}

func (a *App) peek(url string) tea.Cmd {
	svc := a.svc
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := svc.PeekNow(ctx, url)
		return peekMsg{err}
	}
}

// Writing.

// send makes a change written in an overlay, which is closed meanwhile. On
// a pod the overlay comes back if the pod didn't get it.
func (a *App) send(from overlay, fn func(ctx context.Context) (core.Change, error)) tea.Cmd {
	if !a.onPod() {
		return a.runChange(fn)
	}
	a.sending++
	return tea.Batch(a.spin(), func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		ch, err := fn(ctx)
		return sentMsg{from, ch, err}
	})
}

func (a *App) onSent(msg sentMsg) tea.Cmd {
	a.sending--
	if msg.err != nil {
		stay := a.stay()
		what := "What you wrote is still here to send again"
		if c, ok := msg.from.(*composer); ok && c.mode != composeEdit {
			c.unsent = true
			what += ", or keep as a draft"
		}
		// Below whatever was opened since.
		a.overlays = append([]overlay{msg.from}, a.overlays...)
		return tea.Batch(a.toast(toastErr, podSays(msg.err, a.svc.Pod)+".\n"+what), stay)
	}
	if a.quitting && a.sending == 0 {
		return a.quitPod()
	}
	return a.podChanged(msg.ch)
}

// podChanged shows a change the pod has made.
func (a *App) podChanged(ch core.Change) tea.Cmd {
	text := capitalize(ch.Summary)
	if h, ok := a.svc.Holding(); ok && ch.Action != "delete" && a.svc.Held(ch.Hash) {
		text += " · publishing in " + fmtLeft(h.Left(time.Now()))
		if ch.Action == "post" {
			k := a.keys
			text += fmt.Sprintf(". Until then you can edit (%s) or delete (%s) it; %s publishes now.", k.First(ActEdit), k.First(ActDelete), k.First(ActRetryHook))
		}
	}
	return tea.Batch(a.reload(), a.holdTick(), a.toast(toastOK, text))
}

// quitPod quits, telling the pod first what you marked just now. That
// takes a moment at most: what it isn't told waits for the next time.
func (a *App) quitPod() tea.Cmd {
	if a.sending > 0 {
		a.quitting = true
		return a.toast(toastInfo, "Sending to "+a.svc.Pod.Host()+" before "+a.leaving()+"…")
	}
	a.quitting = true
	svc := a.svc
	_ = svc.Store.Set("session_end", time.Now().Format(time.RFC3339))
	_ = svc.Store.Set(keyHiddenDraft, a.draft) // it may be waiting for the pod
	return tea.Sequence(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		svc.SendMarks(ctx)
		return nil
	}, tea.Quit)
}

// Your profile.

// podProfileMsg is what the pod says of your profile that this computer's
// copy of the account doesn't: whether it names its software in your feed.
// nil when it has no such setting, or didn't answer.
type podProfileMsg struct {
	fm    *form
	stamp *bool
}

// openPodProfile edits what an app can change of your feed on the pod.
func (a *App) openPodProfile() tea.Cmd {
	md, err := a.svc.OwnMetadata()
	if err != nil {
		return a.toast(toastErr, podSays(err, a.svc.Pod))
	}
	fm := &form{st: a.st, title: "Your profile", width: min(76, a.width-4)}
	fm.intro = "Shown to everyone who follows you. Your avatar and the rest of your account are in Settings on " + a.svc.Pod.Host() + ", in a browser."
	fm.addArea("Description", "A short bio.", md.Description, a.dark)
	fm.addArea("Links", linksHint, strings.Join(md.Links, "\n"), a.dark)
	o := &formOverlay{fm}
	fm.submit = func(v []string) (tea.Cmd, string) {
		links, msg := parseLinks(v[1])
		if msg != "" {
			return nil, msg
		}
		svc, nmd := a.svc, core.Metadata{Description: v[0], Links: links}
		if len(v) > 2 { // see onPodProfile
			stamp := v[2] == clientOn
			nmd.StampClient = &stamp
		}
		return a.send(o, func(ctx context.Context) (core.Change, error) { return svc.SetMetadata(ctx, nmd) }), ""
	}
	fm.start()
	a.overlays = append(a.overlays, o)
	client := a.svc.Pod
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		p, err := client.Profile(ctx)
		if err != nil {
			return podProfileMsg{fm: fm} // saving says what's wrong
		}
		return podProfileMsg{fm, p.StampClient}
	}
}

// onPodProfile adds "Client" to the profile form once the pod has said how
// it's set. A form saved before that leaves the setting alone.
func (a *App) onPodProfile(msg podProfileMsg) {
	if msg.stamp == nil {
		return
	}
	client := clientOff
	if *msg.stamp {
		client = clientOn
	}
	msg.fm.addChoice("Client",
		"←→ switch. On: the pod names its software and version in your feed, in a # client line. Off: it leaves that line out.",
		[]string{clientOff, clientOn}, client)
}

// Disconnecting.

func (a *App) disconnectPod() tea.Cmd {
	host := a.svc.Pod.Host()
	text := "twtxter stops showing your account " + a.who() + ". Nothing changes on the pod, and the copy on this computer stays, so connecting again is quick."
	switch next, ok := a.nextAccount(); {
	case !ok:
		text += "\n\nYou can then connect to another account, or set up a feed of your own."
	case next.Local():
		text += "\n\nIt goes back to your feed in " + shortPath(config.ExpandHome(next.Me.FeedFile)) + "."
	default:
		text += "\n\nIt opens " + next.Name() + " instead."
	}
	return a.confirm("Disconnect "+a.who()+"?", text, "Disconnect", func() tea.Cmd {
		svc, path, account := a.svc, a.cfg.Path, a.cfg.Pod
		home := pod.HomeOf(a.paths.DataDir, a.cfg.Pod.URL, a.cfg.Pod.Nick)
		a.stop() // the pod ends the stream: that's no news
		return tea.Batch(a.toast(toastInfo, "Disconnecting…"), func() tea.Msg {
			// First here: whatever happens next, twtxter is disconnected.
			if err := config.RemovePod(path, account); err != nil {
				return disconnectedMsg{err: err}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			note := "Disconnected from " + host + " as " + account.Nick
			if err := svc.Disconnect(ctx); err != nil {
				note += ", but it couldn't be told: remove this app there too, in Settings, Connected apps"
			}
			if err := home.Forget(); err != nil {
				note += " (its key is still on this computer: " + err.Error() + ")"
			}
			return disconnectedMsg{note: note}
		})
	})
}

func (a *App) onDisconnected(msg disconnectedMsg) tea.Cmd {
	if msg.err != nil {
		return a.toast(toastErr, "Still connected: "+msg.err.Error())
	}
	a.next = &Switch{Notes: []string{msg.note}}
	return a.quitNow()
}
