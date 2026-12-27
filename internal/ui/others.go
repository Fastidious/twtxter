package ui

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/pod"
)

// The accounts that aren't open (see accounts.go) sync too, each with a
// service and database of its own: the picker and the status bar say how
// much there is to read there, and their mentions notify. Nothing is
// published for them: that takes opening them.

// othersWait is how long they wait before their first sync: the open
// account goes first, and passing through one on the way to another costs
// nothing. (Tests wait less.)
var othersWait = 3 * time.Second

// other is an account that isn't open.
type other struct {
	acc  config.Account
	at   core.Watched // the last news of it
	stop context.CancelFunc
	done chan struct{} // closed once it's closed
}

// otherMsg is news of an account that isn't open.
type otherMsg struct {
	o  *other
	at core.Watched
}

// OtherAccounts are those in list to keep up to date while open is the one
// shown: not a local feed that's on a pod, which can't be opened either,
// nor an account that isn't connected to its pod any more.
func OtherAccounts(dataDir string, list []config.Account, open, version string) []config.Account {
	check := core.NewPodCheck(dataDir, list, nil, version)
	var out []config.Account
	for _, acc := range list {
		switch {
		case acc.Is(open):
			continue
		case !acc.Local():
			if tok, err := pod.HomeOf(dataDir, acc.Pod.URL, acc.Pod.Nick).Token(); err != nil || tok == "" {
				continue
			}
		case !acc.System && check.Connected(core.LocalURLs(acc.Me)...) != nil:
			continue
		}
		out = append(out, acc)
	}
	return out
}

// watchOthers starts keeping the other accounts up to date, those that
// aren't already.
func (a *App) watchOthers() tea.Cmd {
	if a.openOther == nil || a.ctx.Err() != nil {
		return nil
	}
	_, list := a.accountList()
	if len(list) < 2 {
		return nil
	}
	var cmd tea.Cmd
	if a.fromOthers == nil { // else it's waiting already
		a.fromOthers = make(chan otherMsg)
		cmd = a.waitOther()
	}
	for _, acc := range OtherAccounts(a.paths.DataDir, list, a.account().Name(), a.version) {
		if a.otherNamed(acc.Name()) == nil {
			a.watch(acc)
		}
	}
	return cmd
}

func (a *App) watch(acc config.Account) {
	ctx, stop := context.WithCancel(a.ctx)
	o := &other{acc: acc, stop: stop, done: make(chan struct{})}
	a.others = append(a.others, o)
	open, news := a.openOther, a.fromOthers
	go func() {
		defer close(o.done)
		svc, err := open(acc)
		if err != nil {
			log.Printf("%s: %v", acc.Label(), err)
			return
		}
		defer svc.Store.Close()
		if acc.Local() {
			_ = svc.Reschedule() // the intervals may be others now
		}
		svc.Watch(ctx, othersWait, syncEvery, func(at core.Watched) {
			select {
			case news <- otherMsg{o, at}:
			case <-ctx.Done():
			}
		})
	}()
}

func (a *App) waitOther() tea.Cmd {
	ch, ctx := a.fromOthers, a.ctx
	return func() tea.Msg {
		select {
		case m := <-ch:
			return m
		case <-ctx.Done():
			return nil
		}
	}
}

func (a *App) onOther(m otherMsg) tea.Cmd {
	next := a.waitOther()
	if !slices.Contains(a.others, m.o) {
		return next // removed meanwhile
	}
	m.o.at = m.at
	if len(m.at.Fresh) == 0 {
		return next
	}
	return tea.Batch(next, a.notifyMentions(m.o.acc.Label()+": "+mentionSummary(m.at.Fresh[0].Nick, len(m.at.Fresh))))
}

func (a *App) otherNamed(name string) *other {
	for _, o := range a.others {
		if o.acc.Is(name) {
			return o
		}
	}
	return nil
}

// unwatch stops keeping some of the other accounts up to date.
func (a *App) unwatch(which func(config.Account) bool) {
	a.others = slices.DeleteFunc(a.others, func(o *other) bool {
		if !which(o.acc) {
			return false
		}
		o.stop()
		return true
	})
}

// closeOthers waits a moment for the other accounts to close.
func (a *App) closeOthers() {
	late := time.After(3 * time.Second)
	for _, o := range a.others {
		o.stop()
		select {
		case <-o.done:
		case <-late:
			return
		}
	}
}

// toRead is how much there is to read in an account, as far as is known.
func (a *App) toRead(acc config.Account) (unread, mentions int) {
	if a.isOpen(acc) && a.ix != nil {
		return core.UnreadCount(a.ix.Timeline()), core.UnreadCount(a.ix.Mentions())
	}
	if o := a.otherNamed(acc.Name()); o != nil {
		return o.at.Unread, o.at.Mentions
	}
	return 0, 0
}

// readText writes how much there is to read: "14 unread, 2 mentions"; ""
// for nothing.
func readText(unread, mentions int) string {
	var parts []string
	if unread > 0 {
		parts = append(parts, fmt.Sprintf("%d unread", unread))
	}
	if mentions > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", mentions, plural(mentions, "mention", "mentions")))
	}
	return strings.Join(parts, ", ")
}

// elsewhere is what there is to read in the other accounts, for the status
// bar; "" for nothing.
func (a *App) elsewhere() string {
	unread, mentions := 0, 0
	for _, o := range a.others {
		unread, mentions = unread+o.at.Unread, mentions+o.at.Mentions
	}
	s := readText(unread, mentions)
	if s == "" {
		return ""
	}
	style := a.st.unread
	if mentions > 0 {
		style = a.st.mentionMe
	}
	where := " elsewhere"
	if k := a.keys.First(ActAccounts); k != "" {
		where += " (" + k + ")"
	}
	return style.Render(s) + a.st.muted.Render(where)
}
