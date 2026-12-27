package ui

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"

	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// The command palette lists what you can do right now, grouped by task.
// Commands that can't apply (e.g. editing someone else's twt) are left out,
// and toggles are labelled with what they will do.

const paletteRows = 16 // fixed list height, so the palette never resizes

type paletteEntry struct {
	section string
	label   string
	keys    string
	current bool // e.g. the active theme
	run     func() tea.Cmd
}

type paletteRow struct {
	header string // section header when non-empty
	spacer bool   // blank line between sections
	entry  int
}

func (r paletteRow) selectable() bool { return r.header == "" && !r.spacer }

type paletteOverlay struct {
	input   textinput.Model
	entries []paletteEntry
	rows    []paletteRow
	cursor  int // index into rows; always on an entry
	offset  int
}

// paletteEntries builds the commands that apply in the current context.
func (a *App) paletteEntries() []paletteEntry {
	var es []paletteEntry
	add := func(section string, act Action, label string) {
		if !a.applies(act) {
			return
		}
		es = append(es, paletteEntry{section: section, label: label, keys: a.keys.First(act), run: func() tea.Cmd { return a.do(act) }})
	}
	t := a.selectedTwt()
	f := a.selectedFeed()

	const write = "Write"
	add(write, ActNew, "New twt")
	if t != nil {
		add(write, ActReply, "Reply")
		add(write, ActBranch, "Branch off a sub-thread")
		if a.ix.IsOwn(t) {
			add(write, ActEdit, "Edit twt")
			add(write, ActDelete, "Delete twt")
		}
	}

	const sel = "Selected twt"
	if t != nil {
		hasLinks, hasImages := false, false
		for _, tk := range a.ix.Doc(t).Tokens {
			hasLinks = hasLinks || tk.Kind == twtxt.KLink || tk.Kind == twtxt.KImage
			hasImages = hasImages || tk.Kind == twtxt.KImage
		}
		if hasLinks {
			add(sel, ActOpenLink, "Open link…")
		}
		if hasImages || avatarURL(a.ix.Feed(t)) != "" {
			add(sel, ActImages, "View image")
		}
		add(sel, ActCopy, "Copy…")
		if t.Marked {
			add(sel, ActBookmark, "Remove bookmark")
		} else {
			add(sel, ActBookmark, "Bookmark")
		}
		if t.Read {
			add(sel, ActToggleRead, "Mark as unread")
		} else {
			add(sel, ActToggleRead, "Mark as read")
		}
		if a.raw[t.ID] {
			add(sel, ActRaw, "Show formatted text")
		} else {
			add(sel, ActRaw, "Show raw text")
		}
	}
	if f != nil && f.Kind != store.KindOwn {
		if f.ID != 0 {
			add(sel, ActProfile, "Open "+f.DisplayNick()+"'s profile")
		}
		if f.Kind == store.KindFollow {
			add(sel, ActRename, "Rename "+f.DisplayNick()+"…")
			add(sel, ActFollow, "Unfollow "+f.DisplayNick())
		} else {
			add(sel, ActFollow, "Follow "+f.DisplayNick()+"…")
		}
		add(sel, ActMute, "Mute…")
	} else if t != nil {
		add(sel, ActMute, "Mute…")
	}

	const views = "Views"
	add(views, ActView1, "Timeline")
	add(views, ActView2, "Mentions")
	add(views, ActView3, "Your threads")
	add(views, ActView8, viewName(a.ix, vPod))
	add(views, ActView4, "Bookmarks")
	add(views, ActView5, "Discover")
	add(views, ActView6, "Feeds")
	add(views, ActView7, "Your feed")
	add(views, ActSearch, "Search twts…")

	const reading = "Reading"
	add(reading, ActNextUnread, "Jump to next unread")
	scope, _ := a.viewScope()
	if scope == "Timeline" || scope == "Mentions" || scope == "Bookmarks" {
		scope = strings.ToLower(scope)
	}
	add(reading, ActAllRead, "Mark "+scope+" as read")
	add(reading, ActAllReadAll, "Mark everything as read")
	list := "timeline"
	if a.view.kind == vPod {
		list = "the " + viewName(a.ix, vPod) + " view"
	}
	if a.viewGrouped() {
		add(reading, ActGrouped, "Show "+list+" chronologically")
	} else {
		add(reading, ActGrouped, "Group "+list+" by conversation")
	}
	if mode, how := a.timelineMode(); mode != a.cfg.UI.Timeline {
		add(reading, ActSaveGrouped, "Always open the timeline "+how)
	}
	if a.thread.flat {
		add(reading, ActThreadMode, "Show threads as trees")
	} else {
		add(reading, ActThreadMode, "Show threads as flat lists")
	}
	if mode, how := a.threadMode(); mode != a.cfg.UI.ThreadView {
		add(reading, ActSaveThread, "Always show threads "+how)
	}
	if a.maximized {
		add(reading, ActMaximize, "Restore panes")
	} else {
		add(reading, ActMaximize, "Maximize pane")
	}
	if a.sideHidden {
		add(reading, ActSidebar, "Show sidebar")
	} else {
		add(reading, ActSidebar, "Hide sidebar")
	}
	if a.cfg.UI.HideBots {
		add(reading, ActToggleBots, "Show bots & bridges")
	} else {
		add(reading, ActToggleBots, "Hide bots & bridges")
	}

	const feeds = "Feeds"
	if a.onPod() {
		add(feeds, ActRefresh, "Sync with "+a.svc.Pod.Host())
	} else {
		add(feeds, ActRefresh, "Refresh all feeds")
	}
	add(feeds, ActSyncCfg, "Sync settings…")
	add(feeds, ActFollowURL, "Follow a feed by URL…")
	add(feeds, ActImport, "Import follows…")
	archive := f
	if a.view.kind == vFeed {
		archive = a.ix.Feeds[a.view.feedID]
	}
	if archive != nil && archive.ID != 0 && a.svc.HasArchive(archive) {
		add(feeds, ActLoadArchive, "Load "+archive.DisplayNick()+"'s archived twts")
	}

	const mine = "Your feed"
	if a.onPod() {
		add(mine, ActMetadata, "Edit your profile…")
	} else {
		add(mine, ActMetadata, "Edit feed metadata…")
	}
	add(mine, ActPublishCfg, "Publishing settings…")
	if h, ok := a.svc.Holding(); ok {
		add(mine, ActRetryHook, "Publish now (instead of in "+fmtLeft(h.Left(time.Now()))+")")
	} else if a.svc.Unpublished() {
		add(mine, ActRetryHook, "Retry publishing")
	} else {
		add(mine, ActRetryHook, "Publish now")
	}

	const accounts = "Accounts"
	add(accounts, ActAccounts, "Accounts…")
	_, all := a.accountList()
	for _, acc := range all {
		if a.isOpen(acc) {
			continue
		}
		label := "Switch to " + acc.Label()
		if s := readText(a.toRead(acc)); s != "" {
			label += " (" + s + ")"
		}
		es = append(es, paletteEntry{section: accounts, label: label, run: func() tea.Cmd { return a.goToAccount(acc.Name()) }})
	}
	if a.onPod() {
		add(accounts, ActConnect, "Connect again…")
		add(accounts, ActAddAccount, "Add a pod account…")
		add(accounts, ActDisconnect, "Disconnect "+a.who()+"…")
	} else {
		add(accounts, ActConnect, "Connect to a pod…")
		if acc := a.account(); a.several && !acc.System {
			es = append(es, paletteEntry{section: accounts, label: "Remove " + a.who() + "…", run: func() tea.Cmd { return a.removeAccount(acc) }})
		}
	}
	add(accounts, ActAddFeed, "Set up a local feed…")

	const look = "Appearance"
	for _, name := range theme.Names(a.paths.ThemesDir) {
		n := name
		es = append(es, paletteEntry{section: look, label: "Theme: " + n, current: n == a.theme.Name, run: func() tea.Cmd { return a.setTheme(n) }})
	}

	const app = "App"
	add(app, ActHelp, "Keyboard shortcuts")
	es = append(es, paletteEntry{section: app, label: "About", run: func() tea.Cmd {
		a.overlays = append(a.overlays, &aboutOverlay{})
		return nil
	}})
	add(app, ActQuit, "Quit")
	return es
}

func (a *App) openPalette() tea.Cmd {
	p := &paletteOverlay{input: a.newInput("type to filter commands…", "", min(60, a.width-10)), entries: a.paletteEntries()}
	p.filter()
	a.overlays = append(a.overlays, p)
	return nil
}

// filter rebuilds the rows: grouped by section when the query is empty,
// otherwise matches ranked best first.
func (p *paletteOverlay) filter() {
	q := strings.TrimSpace(p.input.Value())
	p.rows = p.rows[:0]
	if q == "" {
		last := ""
		for i, e := range p.entries {
			if e.section != last {
				if last != "" {
					p.rows = append(p.rows, paletteRow{spacer: true})
				}
				p.rows = append(p.rows, paletteRow{header: e.section})
				last = e.section
			}
			p.rows = append(p.rows, paletteRow{entry: i})
		}
	} else {
		targets := make([]string, len(p.entries))
		for i, e := range p.entries {
			targets[i] = e.label + " " + e.section
		}
		for _, m := range fuzzy.Find(q, targets) {
			p.rows = append(p.rows, paletteRow{entry: m.Index})
		}
	}
	p.cursor, p.offset = 0, 0
	p.skipHeaders(1)
}

func (p *paletteOverlay) skipHeaders(dir int) {
	for p.cursor >= 0 && p.cursor < len(p.rows) && !p.rows[p.cursor].selectable() {
		p.cursor += dir
	}
	if p.cursor < 0 || p.cursor >= len(p.rows) {
		p.cursor = 0
		for p.cursor < len(p.rows) && !p.rows[p.cursor].selectable() {
			p.cursor++
		}
	}
}

func (p *paletteOverlay) move(d int) {
	next := p.cursor + d
	for next >= 0 && next < len(p.rows) && !p.rows[next].selectable() {
		next += d
	}
	if next >= 0 && next < len(p.rows) {
		p.cursor = next
	}
}

func (p *paletteOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			return true, nil
		case "up", "ctrl+k", "shift+tab":
			p.move(-1)
			return false, nil
		case "down", "ctrl+j", "tab":
			p.move(1)
			return false, nil
		case "pgup":
			p.move(-paletteRows / 2)
			return false, nil
		case "pgdown":
			p.move(paletteRows / 2)
			return false, nil
		case "enter":
			if p.cursor >= len(p.rows) || !p.rows[p.cursor].selectable() {
				return true, nil
			}
			// run may open another overlay; updateOverlay removes only this one.
			return true, p.entries[p.rows[p.cursor].entry].run()
		}
	}
	var cmd tea.Cmd
	before := p.input.Value()
	p.input, cmd = p.input.Update(msg)
	if p.input.Value() != before {
		p.filter()
	}
	return false, cmd
}

func (p *paletteOverlay) View(a *App) string {
	st := a.st
	w := min(64, a.width-6)
	inner := w - 4
	// Keep the cursor visible, with its section header when there is room.
	if p.cursor < p.offset {
		p.offset = p.cursor
		for p.offset > 0 && !p.rows[p.offset-1].selectable() {
			p.offset--
		}
	}
	if p.cursor >= p.offset+paletteRows {
		p.offset = p.cursor - paletteRows + 1
	}
	searching := strings.TrimSpace(p.input.Value()) != ""
	lines := []string{p.input.View(), ""}
	// Don't end the window on a header or spacer with nothing under it.
	end := min(len(p.rows), p.offset+paletteRows)
	for end > p.offset+1 && !p.rows[end-1].selectable() {
		end--
	}
	for i := p.offset; i < end; i++ {
		r := p.rows[i]
		if r.spacer {
			lines = append(lines, "")
			continue
		}
		if r.header != "" {
			lines = append(lines, st.faint.Render(strings.ToUpper(r.header)))
			continue
		}
		e := p.entries[r.entry]
		label := e.label
		if e.current {
			label += " ✓"
		}
		right := ""
		if searching {
			right = st.faint.Render(e.section) + "  "
		}
		if e.keys != "" {
			right += st.key.Render(pad(e.keys, 6))
		} else {
			right += strings.Repeat(" ", 6)
		}
		label = ansi.Truncate(label, inner-ansi.StringWidth(right)-3, "…")
		if i == p.cursor {
			lines = append(lines, headerLine(st.accent.Render("› ")+st.bold.Render(label), right, inner))
		} else {
			lines = append(lines, headerLine("  "+st.muted.Render(label), right, inner))
		}
	}
	if len(p.rows) == 0 {
		lines = append(lines, st.faint.Render("  no matching command"))
	}
	for len(lines) < paletteRows+2 {
		lines = append(lines, "")
	}
	return a.modal("Commands", strings.Join(lines, "\n"), "↑↓ choose · ⏎ run · esc close", w)
}

func (p *paletteOverlay) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), 2
}
