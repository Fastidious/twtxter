package ui

import (
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
)

// buildItems produces the list rows for the current view.
func (a *App) buildItems() []item {
	ix := a.ix
	twts := func(ts []*store.Twt) []item {
		out := make([]item, 0, len(ts))
		for _, t := range ts {
			_, dim := ix.Hidden(t)
			out = append(out, twtItem{t: t, dim: dim})
		}
		return out
	}
	convs := func(cs []*core.Conversation) []item {
		out := make([]item, 0, len(cs))
		for _, c := range cs {
			out = append(out, convItem{c})
		}
		return out
	}
	var items []item
	switch a.view.kind {
	case vPod:
		ts := ix.Community()
		if a.podGrouped {
			items = convs(ix.Group(ts))
		} else {
			items = a.insertDivider(twts(ts), ts)
		}
		switch {
		case len(items) > 0:
		case !ix.OnPod && ix.Local:
			items = []item{emptyItem{"Nobody on " + ix.LocalHost + " has posted yet.", "What everyone with a feed on this server writes shows up here, whether you follow them or not."}}
		default:
			items = []item{a.nothingYet("What everyone with an account on the pod writes shows up here, whether you follow them or not.")}
		}
	case vTimeline:
		tl := ix.Timeline()
		if a.grouped {
			items = convs(ix.Group(tl))
		} else {
			items = twts(tl)
			items = a.insertDivider(items, tl)
		}
		if len(items) == 0 {
			follows := 0
			for _, f := range ix.Feeds {
				if f.Kind == store.KindFollow {
					follows++
				}
			}
			if ix.Copying {
				items = []item{a.nothingYet("")}
			} else if follows == 0 {
				items = []item{emptyItem{"You don't follow anyone yet.", fmt.Sprintf("Press %s to follow a feed URL, or %s to discover feeds.", a.keys.Keys(ActFollowURL), a.keys.Keys(ActView5))}}
			} else if a.syncing {
				items = []item{emptyItem{"Fetching feeds…", ""}}
			} else {
				items = []item{emptyItem{"Nothing here yet.", fmt.Sprintf("Press %s to write the first twt.", a.keys.Keys(ActNew))}}
			}
		}
	case vMentions:
		items = twts(ix.Mentions())
		if len(items) == 0 {
			items = []item{emptyItem{"No mentions yet.", "Replies to your twts and @mentions of you show up here, even from feeds you don't follow."}}
		}
	case vThreads:
		items = convs(ix.Participated())
		if len(items) == 0 {
			items = []item{emptyItem{"No conversations yet.", "Conversations you start or reply to appear here."}}
		}
	case vBookmarks:
		items = twts(ix.Bookmarks())
		if len(items) == 0 {
			items = []item{emptyItem{"No bookmarks.", fmt.Sprintf("Press %s on a twt to bookmark it.", a.keys.Keys(ActBookmark))}}
		}
	case vDiscover:
		for _, s := range ix.Suggestions() {
			items = append(items, suggItem{s})
		}
		if len(items) == 0 {
			hint := "Suggestions come from the feeds your follows follow."
			if ix.Local && !ix.OnPod {
				hint = "Suggestions come from the feeds your follows follow, and everyone's on " + ix.LocalHost + " you don't follow."
			}
			items = []item{emptyItem{"No suggestions yet.", hint}}
		}
	case vFeeds:
		var fs []*store.Feed
		for _, f := range ix.Feeds {
			if f.Kind == store.KindFollow {
				fs = append(fs, f)
			}
		}
		sort.Slice(fs, func(i, j int) bool {
			pi, pj := needsAttention(fs[i]), needsAttention(fs[j])
			if pi != pj {
				return pi
			}
			return strings.ToLower(fs[i].DisplayNick()) < strings.ToLower(fs[j].DisplayNick())
		})
		for _, f := range fs {
			items = append(items, feedItem{f})
		}
		if len(items) == 0 {
			items = []item{emptyItem{"You don't follow anyone yet.", fmt.Sprintf("Press %s to follow a feed URL.", a.keys.Keys(ActFollowURL))}}
		}
	case vMe:
		if f := ix.Feeds[ix.OwnFeedID]; f != nil {
			items = append(items, profileItem{f})
			items = append(items, twts(ix.FeedTwts(f.ID))...)
		}
	case vFeed:
		if f := ix.Feeds[a.view.feedID]; f != nil {
			items = append(items, profileItem{f})
			items = append(items, twts(ix.FeedTwts(f.ID))...)
			if a.svc.HasArchive(f) {
				items = append(items, archiveItem{f.ID})
			}
		}
	case vSearch:
		items = twts(a.search)
		if len(items) == 0 {
			items = []item{emptyItem{"No twts match “" + a.view.query + "”.", ""}}
		}
	}
	return items
}

// nothingYet says why a view of a pod's twts is empty.
func (a *App) nothingYet(hint string) emptyItem {
	if a.ix.Copying {
		if st, _ := a.svc.PodStatus(); st != core.PodOnline {
			return emptyItem{"Your account isn't copied yet.", "It will be once " + a.svc.Pod.Host() + " can be reached."}
		}
		return emptyItem{"Copying your account from " + a.svc.Pod.Host() + "…", ""}
	}
	return emptyItem{"Nothing here yet.", hint}
}

func needsAttention(f *store.Feed) bool {
	return f.Error != "" || needsReview(f)
}

// needsReview reports a change you have to accept or reject: a new nick, a
// permanent redirect or a changed certificate.
func needsReview(f *store.Feed) bool {
	return f.NickChange != "" || f.PendingRedirect != "" || f.CertChange != ""
}

// insertDivider adds "── N new since you left ──" below the new twts.
func (a *App) insertDivider(items []item, tl []*store.Twt) []item {
	if a.since.IsZero() {
		return items
	}
	n := core.NewSince(tl, a.since)
	if n == 0 {
		return items
	}
	last := -1
	for i, t := range tl {
		if !t.Read && t.FirstSeen.After(a.since) {
			last = i
		}
	}
	if last < 0 || last >= len(items)-1 {
		return items
	}
	out := make([]item, 0, len(items)+1)
	out = append(out, items[:last+1]...)
	out = append(out, dividerItem{fmt.Sprintf("%d new since you left", n)})
	return append(out, items[last+1:]...)
}

// setView switches the list to v. With push, the previous view is kept on
// the back stack.
func (a *App) setView(v view, push bool) tea.Cmd {
	if v == a.view {
		return nil
	}
	if push {
		a.history = append(a.history, a.view)
		if len(a.history) > 50 {
			a.history = a.history[1:]
		}
	} else {
		a.history = nil
	}
	if v.kind == vPod {
		a.podGrouped = false
	}
	a.view = v
	a.list.offset = 0
	a.list.setItems(a.buildItems(), "")
	a.side.build(a.ix, a.view)
	cmd := a.syncThread()
	if v.kind == vDiscover && !a.discoverPeek && a.cfg.Discovery.Peek {
		cmd = tea.Batch(cmd, a.peekSuggestions())
	}
	if v.kind == vFeed {
		cmd = tea.Batch(cmd, a.fetchFeed(v.feedID))
	}
	return cmd
}

func (a *App) popView() (bool, tea.Cmd) {
	if len(a.history) == 0 {
		return false, nil
	}
	v := a.history[len(a.history)-1]
	a.history = a.history[:len(a.history)-1]
	a.view = v
	a.list.offset = 0
	a.list.setItems(a.buildItems(), "")
	a.side.build(a.ix, a.view)
	return true, a.syncThread()
}

// selectedTwt is the twt the next action applies to.
func (a *App) selectedTwt() *store.Twt {
	if a.focus == paneThread {
		if t := a.thread.selectedTwt(); t != nil {
			return t
		}
	}
	switch it := a.list.selected().(type) {
	case twtItem:
		return it.t
	case convItem:
		if it.c.Latest != nil {
			return it.c.Latest
		}
		return it.c.RootTwt
	}
	return nil
}

// listProfile is the feed whose profile the list has selected: a feed, a
// suggestion or a feed view's header. A selected twt doesn't count.
func (a *App) listProfile() *store.Feed {
	switch it := a.list.selected().(type) {
	case feedItem:
		return it.f
	case profileItem:
		return it.f
	case suggItem:
		if it.s.Feed != nil {
			return it.s.Feed
		}
		return &store.Feed{URL: it.s.URL, Nick: it.s.Nick, Kind: store.KindPeek}
	}
	return nil
}

// previewFocused reports whether the focused right pane previews the list's
// selection (a profile) rather than showing a thread.
func (a *App) previewFocused() bool {
	return a.focus == paneThread && a.thread.th == nil
}

// selectedFeed is the feed the next feed action applies to.
func (a *App) selectedFeed() *store.Feed {
	if a.focus == paneSide {
		if it := a.side.selected(); it != nil && it.v.kind == vFeed {
			return a.ix.Feeds[it.v.feedID]
		}
	}
	if a.focus != paneThread || a.previewFocused() {
		if f := a.listProfile(); f != nil {
			return f
		}
	}
	if t := a.selectedTwt(); t != nil {
		if f := a.ix.Feed(t); f != nil {
			return f
		}
	}
	return nil
}

// previewTarget is the feed (or unfetched suggestion) to preview in the
// right pane when the list shows feeds rather than twts.
func (a *App) previewTarget() (*store.Feed, *core.Suggestion) {
	switch it := a.list.selected().(type) {
	case feedItem:
		return it.f, nil
	case profileItem:
		return it.f, nil
	case suggItem:
		if it.s.Feed != nil && !it.s.Feed.LastFetch.IsZero() {
			return it.s.Feed, nil
		}
		return nil, it.s
	}
	return nil, nil
}

// renderPreview shows a feed's profile and latest twts.
func (a *App) renderPreview(f *store.Feed, sg *core.Suggestion, width, height int) string {
	if f == nil {
		st := a.st
		lines := []string{
			"",
			"  " + st.author(sg.URL).Render(sg.Nick) + " " + st.faint.Render(feedLabel(sg.URL)),
			"  " + st.muted.Render(a.suggestedWhy(sg)),
			"",
			"  " + st.faint.Render("Not fetched yet. ") + st.key.Render(a.keys.First(ActOpen)) + st.faint.Render(" fetches a preview (anonymously), ") + st.key.Render(a.keys.First(ActFollow)) + st.faint.Render(" follows."),
		}
		return strings.Join(lines, "\n")
	}
	out := strings.Split(strings.TrimRight(a.drawItem(profileItem{f}, width, false, true), "\n"), "\n")
	// A profile row heads its own twt list, so only the feed list (Feeds,
	// Discover) previews recent twts here.
	if _, ok := a.list.selected().(profileItem); !ok {
		for _, t := range a.ix.FeedTwts(f.ID) {
			if len(out) >= height {
				break
			}
			card := strings.Split(a.drawItem(twtItem{t: t}, width, false, true), "\n")
			out = append(out, card...)
		}
	}
	if len(out) > height {
		out = out[:height]
	}
	return strings.Join(out, "\n")
}

// editedKey is the key that the list's selection has in ix, about to be
// installed, if an edit changed its hash; "" otherwise. Search results are
// from before ix, so there the edited twt takes the old one's place until
// the search has run again.
func (a *App) editedKey(ix *core.Index) string {
	switch it := a.list.selected().(type) {
	case twtItem:
		n := ix.EditedTo(a.ix, it.t)
		if n == nil {
			return ""
		}
		for i, t := range a.search {
			if t.ID == it.t.ID {
				a.search[i] = n
			}
		}
		return twtItem{t: n}.key()
	case convItem:
		if n := ix.EditedTo(a.ix, it.c.RootTwt); n != nil && leaves(ix, it.c.RootTwt) {
			return convItem{&core.Conversation{Root: ix.RootOf(n)}}.key()
		}
	}
	return ""
}

// leaves reports whether to go from t, which was edited, to what it is now
// when that's another conversation: after an edit of your own, or when
// nothing is left of the old one. Replies to a twt stay with its old hash,
// and someone else's edit doesn't take you away from reading them.
func leaves(ix *core.Index, t *store.Twt) bool {
	return ix.IsOwn(t) || ix.Lookup(t.Hash) == nil
}

// syncThread points the thread pane at the list selection and, with
// mark_read = "on-select", marks the twt it lands on read: the selected twt,
// or for a conversation the twt the pane opens at.
func (a *App) syncThread() tea.Cmd {
	var t *store.Twt
	switch it := a.list.selected().(type) {
	case twtItem:
		t = it.t
	case convItem:
		// Like opening a mail thread: land on the first unread twt, or
		// the latest one when everything has been read.
		t = it.c.Latest
		if it.c.Unread() > 0 {
			for _, n := range a.ix.Thread(it.c.Root).Flat() {
				if !n.Twt.Read && (n.Twt.Present || n.Twt.Archived) {
					t = n.Twt
					break
				}
			}
		}
	}
	a.thread.show(a.ix, t)
	var mark tea.Cmd
	if t != nil && a.cfg.UI.MarkRead == "on-select" {
		mark = a.markRead(t, true)
	}
	return tea.Batch(mark, a.gapFill())
}

// markThreadCursor marks the twt under the thread pane's cursor read, with
// mark_read = "on-select".
func (a *App) markThreadCursor() tea.Cmd {
	if t := a.thread.selectedTwt(); t != nil && a.cfg.UI.MarkRead == "on-select" {
		return a.markRead(t, true)
	}
	return nil
}

// markRead updates read state in memory and in the store.
func (a *App) markRead(t *store.Twt, read bool) tea.Cmd {
	if !a.ix.SetRead(t.Hash, read) {
		return nil
	}
	a.sideDirty = true
	svc, h := a.svc, t.Hash
	return tea.Batch(func() tea.Msg {
		if err := svc.MarkRead(read, h); err != nil {
			return errMsg{err}
		}
		return nil
	}, a.syncSoon())
}
