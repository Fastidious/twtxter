package ui

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/twtxt"
)

func (a *App) onKey(msg tea.KeyPressMsg) tea.Cmd {
	if a.quitting && msg.String() == "ctrl+c" {
		a.next = nil
		return a.quitNow() // don't wait for publishing after all
	}
	if a.ix == nil {
		if msg.String() == "ctrl+c" || msg.String() == "q" {
			return a.quit()
		}
		return nil
	}
	act, ok := a.keys.Lookup(msg.String())
	if !ok {
		// Thread pane extras: fold with "+"/"-".
		if a.focus == paneThread && (msg.String() == "+" || msg.String() == "-") {
			a.thread.toggleFold(a.ix)
		}
		return nil
	}
	return a.do(act)
}

// do performs an action.
func (a *App) do(act Action) tea.Cmd {
	if !a.applies(act) {
		return a.whyNot(act)
	}
	switch act {
	case ActQuit:
		a.next = nil // for good, also when it was about to switch
		return a.quit()
	case ActBackground:
		return a.hideInBackground()
	case ActUp, ActDown, ActPageUp, ActPageDown, ActTop, ActBottom:
		return a.navigate(act)
	case ActNextPane:
		return a.cyclePane(1)
	case ActPrevPane:
		return a.cyclePane(-1)
	case ActOpen:
		return a.open()
	case ActBack:
		return a.back()
	case ActNextUnread:
		return a.nextUnread()
	case ActNew:
		return a.openComposer(composeNew, nil, a.newTwtText(), "")
	case ActReply, ActBranch:
		t := a.selectedTwt()
		if t == nil {
			return a.toast(toastInfo, "Select a twt to reply to")
		}
		return a.openReply(t, act == ActBranch)
	case ActEdit:
		t := a.selectedTwt()
		if t == nil || !a.ix.IsOwn(t) {
			return a.toast(toastInfo, "You can only edit your own twts")
		}
		subject, body := twtxt.SplitEdit(t.Text)
		return a.openComposer(composeEdit, t, strings.ReplaceAll(body, "\u2028", "\n"), subject)
	case ActDelete:
		t := a.selectedTwt()
		if t == nil || !a.ix.IsOwn(t) {
			return a.toast(toastInfo, "You can only delete your own twts")
		}
		msg := "Delete this twt from your feed?"
		if n := a.ix.ReplyCount(t.Hash); n > 0 {
			msg += fmt.Sprintf("\n%d %s will lose their parent.", n, plural(n, "reply", "replies"))
		} else if a.svc.Held(t.Hash) {
			msg += "\nIt isn't published yet, so nobody will see it."
		}
		hash := t.Hash
		return a.confirm("Delete twt", msg, "Delete", func() tea.Cmd {
			return a.runChange(func(ctx context.Context) (core.Change, error) { return a.svc.Delete(ctx, hash) })
		})
	case ActOpenLink:
		return a.openLinks()
	case ActImages:
		return a.viewImage()
	case ActCopy:
		return a.copyMenu()
	case ActBookmark:
		t := a.selectedTwt()
		if t == nil {
			return nil
		}
		on := !t.Marked
		if err := a.svc.SetBookmark(t.Hash, on); err != nil {
			return a.toast(toastErr, err.Error())
		}
		for _, same := range a.ix.ByHash[t.Hash] {
			same.Marked = on
		}
		if on {
			return tea.Batch(a.syncSoon(), a.toast(toastInfo, "★ Bookmarked"))
		}
		return tea.Batch(a.syncSoon(), a.toast(toastInfo, "Bookmark removed"))
	case ActMute:
		return a.muteMenu()
	case ActFollow:
		return a.toggleFollow(a.selectedFeed())
	case ActRename:
		return a.renameFeed(a.selectedFeed())
	case ActProfile:
		if f := a.selectedFeed(); f != nil && f.ID != 0 {
			a.focus = paneList
			return a.setView(view{kind: vFeed, feedID: f.ID}, true)
		}
	case ActToggleRead:
		if t := a.selectedTwt(); t != nil {
			return a.markRead(t, !t.Read)
		}
	case ActAllRead:
		label, twts := a.viewScope()
		return a.confirmMarkRead(label, twts)
	case ActAllReadAll:
		return a.confirmMarkRead("all views", a.ix.All)
	case ActGrouped:
		if a.view.kind == vPod {
			a.podGrouped = !a.podGrouped
		} else {
			a.grouped = !a.grouped
			if a.view.kind != vTimeline {
				return a.setView(view{kind: vTimeline}, false)
			}
		}
		a.list.setItems(a.buildItems(), "")
		return a.syncThread()
	case ActSaveGrouped:
		mode, how := a.timelineMode()
		return a.saveDefault(&a.cfg.UI.Timeline, mode, config.SetTimeline,
			"The timeline will open "+how+" from now on", "The timeline already opens "+how)
	case ActSaveThread:
		mode, how := a.threadMode()
		return a.saveDefault(&a.cfg.UI.ThreadView, mode, config.SetThreadView,
			"Threads will show "+how+" from now on", "Threads already show "+how)
	case ActThreadMode:
		a.thread.flat = !a.thread.flat
		if t := a.thread.focus; t != "" {
			// Flat shows every depth; back in the tree the twt can be
			// past the depth limit.
			a.thread.land(a.ix, t)
		} else {
			a.thread.rebuild(a.ix)
		}
	case ActMaximize:
		a.maximized = !a.maximized
		if a.maximized && a.focus == paneSide {
			a.focus = paneList
		}
		a.cache = map[string]string{}
	case ActRaw:
		if t := a.selectedTwt(); t != nil {
			a.raw[t.ID] = !a.raw[t.ID]
		}
	case ActSearch:
		return a.prompt("Search twts", "words, #tags, from:nick, dates…", a.searchQuery, func(q string) tea.Cmd {
			q = strings.TrimSpace(q)
			if q == "" {
				return nil
			}
			return a.runSearch(q, false)
		})
	case ActPalette:
		return a.openPalette()
	case ActHelp:
		a.overlays = append(a.overlays, &helpOverlay{})
	case ActRefresh:
		if a.syncing {
			a.syncAsked = true
			return a.toast(toastInfo, "Already syncing…")
		}
		return a.startSync(true)
	case ActSidebar:
		a.sideHidden = !a.sideHidden
		if a.sideHidden && a.focus == paneSide {
			a.focus = paneList
		}
		_ = a.svc.Store.Set(keySideHidden, boolKV(a.sideHidden))
	case ActView1, ActView2, ActView3, ActView4, ActView5, ActView6, ActView7, ActView8:
		k := map[Action]viewKind{ActView1: vTimeline, ActView2: vMentions, ActView3: vThreads, ActView4: vBookmarks, ActView5: vDiscover, ActView6: vFeeds, ActView7: vMe, ActView8: vPod}[act]
		a.focus = paneList
		a.pushed = false
		return a.setView(view{kind: k}, false)
	case ActFollowURL:
		return a.prompt("Follow a feed", "https://example.com/twtxt.txt", "", func(u string) tea.Cmd {
			u = strings.TrimSpace(u)
			if u == "" {
				return nil
			}
			return a.askNickAndFollow(&store.Feed{URL: u, Kind: store.KindPeek})
		})
	case ActImport:
		return a.importFollows()
	case ActMetadata:
		return a.openMetaEditor()
	case ActAccounts:
		return a.openAccounts()
	case ActConnect:
		return a.openConnect(a.onPod())
	case ActAddAccount:
		return a.openConnect(false)
	case ActAddFeed:
		return a.addFeed()
	case ActDisconnect:
		return a.disconnectPod()
	case ActPublishCfg:
		return a.openPublishSettings()
	case ActSyncCfg:
		return a.openSyncSettings()
	case ActRetryHook:
		if _, ok := a.svc.Holding(); ok {
			return a.releaseHold()
		}
		ch := core.Change{Action: "post", Summary: republish, Files: []string{a.cfg.Me.FeedFile}}
		if a.lastChange != nil {
			ch = *a.lastChange
			ch.Summary = republish
		}
		return a.runHook(ch)
	case ActCycleTheme:
		names := theme.Names(a.paths.ThemesDir)
		next := names[0]
		for i, n := range names {
			if n == a.theme.Name {
				next = names[(i+1)%len(names)]
			}
		}
		return a.setTheme(next)
	case ActToggleBots:
		a.cfg.UI.HideBots = !a.cfg.UI.HideBots
		msg := "Showing bots and bridges"
		if a.cfg.UI.HideBots {
			msg = "Hiding bots and bridges"
		}
		// Keep it for next time.
		kind := toastInfo
		if a.cfg.Path != "" {
			if err := config.SetHideBots(a.cfg.Path, a.cfg.UI.HideBots); err != nil {
				kind, msg = toastErr, msg+" (couldn't save it: "+err.Error()+")"
			}
		}
		return tea.Batch(a.reload(), a.toast(kind, msg))
	case ActLoadArchive:
		f := a.selectedFeed()
		if a.view.kind == vFeed {
			f = a.ix.Feeds[a.view.feedID]
		}
		return a.loadArchive(f)
	}
	return nil
}

// viewScope names the current view and lists the twts it covers, for
// "mark this view as read".
func (a *App) viewScope() (string, []*store.Twt) {
	ix := a.ix
	switch a.view.kind {
	case vMentions:
		return "Mentions", ix.Mentions()
	case vThreads:
		var out []*store.Twt
		for _, c := range ix.Participated() {
			for _, n := range ix.Thread(c.Root).Nodes {
				if n.Twt != nil {
					out = append(out, n.Twt)
				}
			}
		}
		return "your threads", out
	case vPod:
		return "the " + viewName(ix, vPod) + " view", ix.Community()
	case vBookmarks:
		return "Bookmarks", ix.Bookmarks()
	case vFeed:
		if f := ix.Feeds[a.view.feedID]; f != nil {
			return f.DisplayNick() + "'s twts", ix.FeedTwts(f.ID)
		}
	case vSearch:
		return "these search results", a.search
	case vMe:
		return "your feed", ix.FeedTwts(ix.OwnFeedID)
	case vDiscover:
		return "Discover", nil
	}
	return "Timeline", ix.Timeline()
}

// confirmMarkRead asks before marking the unread twts among twts as read
// (there's no undo). Enter confirms.
func (a *App) confirmMarkRead(label string, twts []*store.Twt) tea.Cmd {
	// Count what's unread, but store every twt in scope as read: a twt
	// selected a moment ago may be read in memory with its save in flight.
	var hashes []string
	seen := map[string]bool{}
	n := 0
	for _, t := range twts {
		if seen[t.Hash] {
			continue
		}
		seen[t.Hash] = true
		hashes = append(hashes, t.Hash)
		if !t.Read {
			n++
		}
	}
	if n == 0 {
		return a.toast(toastOK, "Nothing unread in "+label+" ✓")
	}
	text := fmt.Sprintf("Mark %d unread %s in %s as read?", n, plural(n, "twt", "twts"), label)
	a.overlays = append(a.overlays, &confirmOverlay{title: "Mark as read", text: text, yes: "Mark read", yesSel: true, run: func() tea.Cmd {
		for _, h := range hashes {
			a.ix.SetRead(h, true)
		}
		a.cache = map[string]string{}
		a.sideDirty = true
		a.list.setItems(a.buildItems(), a.list.selectedKey())
		svc := a.svc
		return tea.Batch(func() tea.Msg {
			if err := svc.MarkRead(true, hashes...); err != nil {
				return errMsg{err}
			}
			return infoMsg(fmt.Sprintf("Marked %d %s as read ✓", n, plural(n, "twt", "twts")))
		}, a.syncSoon())
	}})
	return nil
}

// viewGrouped reports whether the toggle finds its list grouped by
// conversation: the Pod view's own in the Pod view, the Timeline's anywhere
// else. They are apart because a grouped row shows who started the
// conversation, often someone who isn't on the pod.
func (a *App) viewGrouped() bool {
	if a.view.kind == vPod {
		return a.podGrouped
	}
	return a.grouped
}

// timelineMode is the Timeline's grouping as a ui.timeline value, and how to
// say it ("grouped by conversation").
func (a *App) timelineMode() (mode, how string) {
	if a.grouped {
		return "grouped", "grouped by conversation"
	}
	return "chronological", "chronologically"
}

// threadMode is the current thread view as a ui.thread_view value, and how
// to say it ("as trees").
func (a *App) threadMode() (mode, how string) {
	if a.thread.flat {
		return "flat", "as flat lists"
	}
	return "tree", "as trees"
}

// saveDefault makes a view toggle's current state (mode) the default by
// writing it to the config with set, then updating saved: the toggles (g,
// t) only change it for this session.
func (a *App) saveDefault(saved *string, mode string, set func(path, mode string) error, done, already string) tea.Cmd {
	if mode == *saved {
		return a.toast(toastInfo, already)
	}
	if a.cfg.Path == "" {
		return a.toast(toastErr, "No config file to save to")
	}
	if err := set(a.cfg.Path, mode); err != nil {
		return a.toast(toastErr, err.Error())
	}
	*saved = mode
	return a.toast(toastOK, done)
}

func (a *App) setTheme(name string) tea.Cmd {
	th, err := theme.Load(name, a.paths.ThemesDir)
	if err != nil {
		return a.toast(toastErr, err.Error())
	}
	a.theme = th
	a.applyTheme()
	// Keep it for next time.
	if name != a.cfg.UI.Theme && a.cfg.Path != "" {
		if err := config.SetTheme(a.cfg.Path, name); err != nil {
			return a.toast(toastErr, "Theme: "+th.Name+" (couldn't save it: "+err.Error()+")")
		}
		a.cfg.UI.Theme = name
	}
	return a.toast(toastOK, "Theme: "+th.Name)
}

func (a *App) navigate(act Action) tea.Cmd {
	page := max((a.height-4)/5, 3)
	switch a.focus {
	case paneSide:
		d := map[Action]int{ActUp: -1, ActDown: 1, ActPageUp: -page, ActPageDown: page, ActTop: -1 << 20, ActBottom: 1 << 20}[act]
		if d == 1<<20 || d == -1<<20 {
			for i := 0; i < len(a.side.items); i++ {
				a.side.move(sign(d))
			}
		} else {
			for i := 0; i < abs(d); i++ {
				a.side.move(sign(d))
			}
		}
		if it := a.side.selected(); it != nil {
			return a.setView(it.v, false)
		}
	case paneThread:
		switch act {
		case ActUp:
			a.thread.step(-1, threadScroll, 1)
		case ActDown:
			a.thread.step(1, threadScroll, 1)
		case ActPageUp:
			a.thread.step(-1, a.thread.pageLines(), page)
		case ActPageDown:
			a.thread.step(1, a.thread.pageLines(), page)
		case ActTop:
			a.thread.top()
		case ActBottom:
			a.thread.bottom()
		}
		return a.markThreadCursor()
	default:
		moved := false
		switch act {
		case ActUp:
			moved = a.list.move(-1)
		case ActDown:
			moved = a.list.move(1)
		case ActPageUp:
			moved = a.list.move(-page)
		case ActPageDown:
			moved = a.list.move(page)
		case ActTop:
			a.list.home()
			moved = true
		case ActBottom:
			a.list.end()
			moved = true
		}
		if moved {
			cmd := a.syncThread()
			if _, ok := a.list.selected().(archiveItem); ok {
				return tea.Batch(cmd, a.do(ActOpen))
			}
			return cmd
		}
	}
	return nil
}

func sign(n int) int {
	if n < 0 {
		return -1
	}
	return 1
}

func (a *App) visiblePanes() []pane {
	sideW, listW, threadW, _ := a.layout()
	var ps []pane
	if sideW > 0 || (a.width < 100 && !a.sideHidden) {
		ps = append(ps, paneSide)
	}
	if listW > 0 || a.width < 100 {
		ps = append(ps, paneList)
	}
	if threadW > 0 || a.width < 100 {
		ps = append(ps, paneThread)
	}
	return ps
}

func (a *App) cyclePane(d int) tea.Cmd {
	if a.maximized {
		a.maximized = false
	}
	ps := a.visiblePanes()
	if a.width < 140 && a.width >= 100 {
		// The rail is navigable too, but skip it when moving right from it.
		ps = []pane{paneSide, paneList, paneThread}
		if a.sideHidden {
			ps = ps[1:]
		}
	}
	i := 0
	for j, p := range ps {
		if p == a.focus {
			i = j
		}
	}
	i = (i + d + len(ps)) % len(ps)
	if d > 0 && ps[i] == paneSide && a.focus == paneThread {
		return nil // don't wrap around from the thread
	}
	if d < 0 && a.focus == paneSide {
		return nil
	}
	a.focus = ps[i]
	a.pushed = a.width < 100 && a.focus == paneThread
	if a.focus == paneThread && a.thread.selectedTwt() == nil {
		a.thread.cursorTo(a.thread.focus)
	}
	return nil
}

func (a *App) open() tea.Cmd {
	switch a.focus {
	case paneSide:
		a.focus = paneList
		return nil
	case paneThread:
		a.thread.enter(a.ix)
		return nil
	}
	switch it := a.list.selected().(type) {
	case twtItem, convItem:
		a.focus = paneThread
		a.pushed = a.width < 100
		a.thread.cursorTo(a.thread.focus)
	case feedItem:
		return a.feedMenu(it.f)
	case suggItem:
		f := it.s.Feed
		if f == nil || f.ID == 0 {
			return tea.Batch(a.toast(toastInfo, "Fetching "+feedLabel(it.s.URL)+"…"), a.peek(it.s.URL))
		}
		return a.setView(view{kind: vFeed, feedID: f.ID}, true)
	case profileItem:
		if it.f.Kind == store.KindOwn {
			return a.openMetaEditor()
		}
		return a.openLinks()
	case archiveItem:
		return a.loadArchive(a.ix.Feeds[it.feedID])
	}
	return nil
}

func (a *App) back() tea.Cmd {
	if a.maximized {
		a.maximized = false
		return nil
	}
	switch a.focus {
	case paneThread:
		if a.thread.back(a.ix) {
			return nil
		}
		a.focus = paneList
		a.pushed = false
		return nil
	case paneList:
		if ok, cmd := a.popView(); ok {
			return cmd
		}
		if a.view.kind != vTimeline {
			return a.setView(view{kind: vTimeline}, false)
		}
	}
	return nil
}

func (a *App) nextUnread() tea.Cmd {
	n := len(a.list.items)
	for d := 1; d <= n; d++ {
		i := (a.list.cursor + d) % n
		switch it := a.list.items[i].(type) {
		case twtItem:
			if !it.t.Read {
				a.list.cursor = i
				a.focus = paneList
				return a.syncThread()
			}
		case convItem:
			if it.c.Unread() > 0 {
				a.list.cursor = i
				a.focus = paneList
				return a.syncThread()
			}
		}
	}
	if a.view.kind != vTimeline && a.side.count(vTimeline) > 0 {
		cmd := a.setView(view{kind: vTimeline}, false)
		return tea.Batch(cmd, a.nextUnread())
	}
	return a.toast(toastOK, "All caught up ✓")
}

// links of the selected twt (or profile).
func (a *App) linksOf() []string {
	if a.focus != paneThread {
		if it, ok := a.list.selected().(profileItem); ok {
			var out []string
			for _, l := range it.f.Meta.Links() {
				out = append(out, l.URL)
			}
			return append(out, it.f.URL)
		}
	}
	t := a.selectedTwt()
	if t == nil {
		return nil
	}
	var out []string
	for _, tk := range a.ix.Doc(t).Tokens {
		if tk.Kind == twtxt.KLink || tk.Kind == twtxt.KImage {
			out = append(out, tk.URL)
		}
	}
	return out
}

func (a *App) openLinks() tea.Cmd {
	links := a.linksOf()
	switch len(links) {
	case 0:
		return a.toast(toastInfo, "No links here")
	case 1:
		return openURL(links[0])
	}
	var opts []menuOption
	for i, l := range links {
		u := l
		opts = append(opts, menuOption{label: superscript(i+1) + " " + shortURL(l, menuMaxW), run: func() tea.Cmd { return openURL(u) }})
	}
	return a.menu("Open link", opts)
}

func openURL(u string) tea.Cmd {
	return func() tea.Msg {
		cmd := "xdg-open"
		if runtime.GOOS == "darwin" {
			cmd = "open"
		}
		if err := exec.Command(cmd, u).Start(); err != nil {
			return errMsg{fmt.Errorf("opening %s: %w", u, err)}
		}
		return infoMsg("Opened " + openURLHost(u))
	}
}

func (a *App) copyMenu() tea.Cmd {
	t := a.selectedTwt()
	f := a.selectedFeed()
	var opts []menuOption
	clip := func(label, s string) menuOption {
		return menuOption{label: label, run: func() tea.Cmd {
			return tea.Batch(tea.SetClipboard(s), a.toast(toastInfo, "Copied "+strings.ToLower(strings.SplitN(label, " ", 2)[0])))
		}}
	}
	if t != nil {
		opts = append(opts,
			clip("Text", twtxt.PlainText(a.ix.Doc(t).Tokens, a.ix.NickFor)),
			clip("Raw twt line", t.TSRaw+"\t"+t.Text),
			clip("Hash  #"+t.Hash, t.Hash),
			clip("Subject  (#"+t.Hash+")", "(#"+t.Hash+")"),
		)
	}
	if f != nil {
		opts = append(opts, clip("Feed URL", f.URL), clip("Mention  @<"+f.DisplayNick()+" …>", "@<"+f.DisplayNick()+" "+f.URL+">"))
	}
	for _, l := range a.linksOf() {
		opts = append(opts, clip("Link "+shortURL(l, 50), l))
	}
	if len(opts) == 0 {
		return nil
	}
	return a.menu("Copy", opts)
}

func (a *App) muteMenu() tea.Cmd {
	t := a.selectedTwt()
	f := a.selectedFeed()
	var opts []menuOption
	svc := a.svc
	set := func(kind, value string, on bool, msg string) tea.Cmd {
		return tea.Batch(tea.Sequence(func() tea.Msg {
			if err := svc.SetMute(kind, value, on); err != nil {
				return errMsg{err}
			}
			return infoMsg(msg)
		}, a.reload()), a.syncSoon())
	}
	if f != nil && f.Kind != store.KindOwn {
		key := twtxt.NormalizeFeedURL(f.URL)
		if a.ix.IsMuted(store.MuteFeed, key) {
			opts = append(opts, menuOption{label: "Unmute " + f.DisplayNick(), run: func() tea.Cmd { return set(store.MuteFeed, key, false, "Unmuted "+f.DisplayNick()) }})
		} else {
			opts = append(opts, menuOption{label: "Mute " + f.DisplayNick() + " (hide their twts)", run: func() tea.Cmd { return set(store.MuteFeed, key, true, "Muted "+f.DisplayNick()) }})
		}
	}
	if t != nil {
		root := a.ix.RootOf(t)
		if a.ix.IsMuted(store.MuteThread, root) {
			opts = append(opts, menuOption{label: "Unmute this conversation", run: func() tea.Cmd { return set(store.MuteThread, root, false, "Conversation unmuted") }})
		} else {
			opts = append(opts, menuOption{label: "Mute this conversation", run: func() tea.Cmd { return set(store.MuteThread, root, true, "Conversation muted") }})
		}
	}
	if len(opts) == 0 {
		return nil
	}
	return a.menu("Mute", opts)
}

func (a *App) toggleFollow(f *store.Feed) tea.Cmd {
	if f == nil {
		return nil
	}
	switch f.Kind {
	case store.KindOwn:
		return a.toast(toastInfo, "That's you!")
	case store.KindFollow:
		u := f.URL
		return a.confirm("Unfollow", "Unfollow "+f.DisplayNick()+"?\nTheir twts stay in conversations you've seen.", "Unfollow", func() tea.Cmd {
			return a.runChange(func(ctx context.Context) (core.Change, error) { return a.svc.Unfollow(ctx, u) })
		})
	}
	return a.askNickAndFollow(f)
}

func (a *App) askNickAndFollow(f *store.Feed) tea.Cmd {
	def := f.MetaNick
	if def == "" {
		def = f.Nick
	}
	if def == "" {
		def = store.HostNick(f.URL)
	}
	u := f.URL
	return a.prompt("Follow "+feedLabel(u)+" as", "nick", def, func(nick string) tea.Cmd {
		return a.runChange(func(ctx context.Context) (core.Change, error) { return a.svc.Follow(ctx, nick, u) })
	})
}

// renameFeed asks for the nick to follow f by.
func (a *App) renameFeed(f *store.Feed) tea.Cmd {
	if f == nil || f.Kind != store.KindFollow {
		return a.toast(toastInfo, "Only feeds you follow have a name of your own")
	}
	hint := "nick"
	if f.MetaNick != "" && f.MetaNick != f.Nick {
		hint = "they call themselves " + f.MetaNick
	}
	return a.prompt("Rename "+f.DisplayNick(), hint, f.DisplayNick(), func(nick string) tea.Cmd {
		if nick = strings.TrimSpace(nick); nick == "" || nick == f.Nick {
			return nil
		}
		return a.runChange(func(ctx context.Context) (core.Change, error) { return a.svc.RenameFollow(ctx, f, nick) })
	})
}

func (a *App) feedMenu(f *store.Feed) tea.Cmd {
	opts := []menuOption{{label: "Open " + f.DisplayNick() + "'s feed", run: func() tea.Cmd {
		return a.setView(view{kind: vFeed, feedID: f.ID}, true)
	}}}
	if f.NickChange != "" {
		opts = append(opts,
			menuOption{label: fmt.Sprintf("Rename to %q (their new nick)", f.NickChange), run: func() tea.Cmd {
				return a.runChange(func(ctx context.Context) (core.Change, error) { return a.svc.AcceptNickChange(ctx, f) })
			}},
			menuOption{label: fmt.Sprintf("Keep calling them %q", f.DisplayNick()), run: func() tea.Cmd {
				return tea.Sequence(func() tea.Msg { return errMsg{a.svc.Store.DismissNickChange(f.ID)} }, a.reload())
			}})
	}
	if f.PendingRedirect != "" {
		opts = append(opts,
			menuOption{label: "Follow the new URL " + shortURL(f.PendingRedirect, 50), run: func() tea.Cmd {
				return a.runChange(func(ctx context.Context) (core.Change, error) { return a.svc.AcceptRedirect(ctx, f) })
			}},
			menuOption{label: "Ignore the redirect", run: func() tea.Cmd {
				return tea.Sequence(func() tea.Msg { return errMsg{a.svc.Store.ClearRedirect(f.ID)} }, a.reload())
			}})
	}
	if f.CertChange != "" {
		server := f.CertChange
		opts = append(opts, menuOption{label: "Review the new certificate of " + fetch.ServerName(server), run: func() tea.Cmd {
			return a.reviewCert(server)
		}})
	}
	opts = append(opts, menuOption{label: "Unfollow", run: func() tea.Cmd { return a.toggleFollow(f) }})
	if len(opts) == 2 && f.NickChange == "" && f.PendingRedirect == "" && f.CertChange == "" {
		return opts[0].run()
	}
	return a.menu(f.DisplayNick(), opts)
}

// reviewCert asks whether to trust the certificate a Gemini server presents
// now in place of the one trusted on first use.
func (a *App) reviewCert(server string) tea.Cmd {
	name := fetch.ServerName(server)
	pc, err := a.svc.Store.PendingPin(server)
	if err != nil {
		return tea.Batch(a.toast(toastInfo, name+"'s certificate is trusted again"), a.reload())
	}
	text := fmt.Sprintf("%s now presents a different certificate from the one you trusted on %s, which is valid until %s.\n\n"+
		"That's expected if its owner replaced the certificate early, and it's also what someone intercepting the connection would look like. "+
		"If you can, compare the new fingerprint with one its owner publishes.\n\n"+
		"Trusted  %s\nNew      %s\n\n"+
		"Its feeds aren't read until you trust it.",
		name, pc.TrustedSince.Local().Format("2 Jan 2006"), pc.TrustedUntil.Local().Format("2 Jan 2006"),
		fingerprintLines(pc.Trusted), fingerprintLines(pc.Pending))
	fp := pc.Pending
	return a.confirm("Certificate changed", text, "Trust", func() tea.Cmd {
		if err := a.svc.Store.AcceptPin(server, fp); err != nil {
			return tea.Batch(a.toast(toastErr, err.Error()), a.reload())
		}
		return tea.Batch(a.toast(toastOK, "Trusted the new certificate of "+name), a.reload(), a.startSync(false))
	})
}

// fingerprintLines shows a SHA-256 fingerprint in groups of four hex
// digits, eight groups to a line, the second line indented to match the
// labels in reviewCert.
func fingerprintLines(fp string) string {
	var groups []string
	for i := 0; i < len(fp); i += 4 {
		groups = append(groups, fp[i:min(i+4, len(fp))])
	}
	if len(groups) <= 8 {
		return strings.Join(groups, " ")
	}
	return strings.Join(groups[:8], " ") + "\n         " + strings.Join(groups[8:], " ")
}

func (a *App) loadArchive(f *store.Feed) tea.Cmd {
	if f == nil || !a.svc.HasArchive(f) {
		return a.toast(toastInfo, "No (more) archived twts for this feed")
	}
	svc, id := a.svc, f.ID
	return tea.Batch(a.toast(toastInfo, "Loading archive…"), func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		n, more, err := svc.LoadArchive(ctx, id)
		return archiveMsg{added: n, more: more, err: err}
	})
}

// Mouse handling.

func (a *App) paneAt(x, y int) (pane, rect, bool) {
	for p, r := range a.rects {
		if r.contains(x, y) {
			return p, r, true
		}
	}
	return 0, rect{}, false
}

func (a *App) onWheel(m tea.Mouse) tea.Cmd {
	p, _, ok := a.paneAt(m.X, m.Y)
	if !ok {
		return nil
	}
	d := 1
	if m.Button == tea.MouseWheelUp {
		d = -1
	}
	switch p {
	case paneSide:
		a.side.move(d)
		if it := a.side.selected(); it != nil {
			return a.setView(it.v, false)
		}
	case paneThread:
		a.thread.step(d, threadScroll, 1)
		return a.markThreadCursor()
	default:
		if a.list.move(d) {
			return a.syncThread()
		}
	}
	return nil
}

func (a *App) onClick(m tea.Mouse) tea.Cmd {
	if m.Button != tea.MouseLeft {
		return nil
	}
	p, r, ok := a.paneAt(m.X, m.Y)
	if !ok {
		return nil
	}
	y := m.Y - r.y - 1
	prevFocus := a.focus
	a.focus = p
	switch p {
	case paneSide:
		if i, ok := a.side.hit(y); ok {
			a.side.cursor = i
			return a.setView(a.side.items[i].v, false)
		}
	case paneThread:
		if i, ok := a.thread.hit(y); ok {
			if i == a.thread.cursor && prevFocus == paneThread {
				a.thread.enter(a.ix)
				return nil
			}
			a.thread.pick(i)
			return a.markThreadCursor()
		}
	default:
		if i, ok := a.list.hit(y); ok {
			if i == a.list.cursor && prevFocus == paneList {
				return a.open()
			}
			a.list.cursor = i
			return a.syncThread()
		}
	}
	return nil
}
