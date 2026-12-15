package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
)

type viewKind int

const (
	vTimeline viewKind = iota
	vMentions
	vThreads
	vBookmarks
	vDiscover
	vFeeds
	vMe
	vFeed
	vSearch
	vPod
)

// view identifies what the main list shows.
type view struct {
	kind   viewKind
	feedID int64
	query  string
}

var viewInfo = map[viewKind]struct{ icon, name string }{
	vTimeline:  {"◉", "Timeline"},
	vMentions:  {"@", "Mentions"},
	vThreads:   {"⇄", "Threads"},
	vBookmarks: {"★", "Bookmarks"},
	vDiscover:  {"✦", "Discover"},
	vFeeds:     {"≡", "Feeds"},
	vMe:        {"◐", "Your feed"},
	vFeed:      {"◌", "Feed"},
	vSearch:    {"⌕", "Search"},
	vPod:       {"⌂", "Pod"}, // "Local" on a server (see viewName)
}

// viewName is what a view is called: the view of everyone where your
// account is, is the Pod view on a pod, and the Local view on a server
// with a system file (see core.Index.Community).
func viewName(ix *core.Index, k viewKind) string {
	if k == vPod && ix != nil && !ix.OnPod && ix.Local {
		return "Local"
	}
	return viewInfo[k].name
}

type sideItem struct {
	v      view
	label  string
	icon   string
	count  int  // unread count
	alert  bool // feed has a change to review
	failed bool // feed's last fetch failed: shown dimmed
	header bool
	url    string
}

type sidebar struct {
	items  []sideItem
	cursor int
	offset int
	ranges []struct{ idx, y0, y1 int }
}

func (s *sidebar) build(ix *core.Index, current view) {
	tl := ix.Timeline()
	unreadTL := core.UnreadCount(tl)
	mentions := core.UnreadCount(ix.Mentions())
	threadsUnread := 0
	for _, c := range ix.Participated() {
		threadsUnread += c.Unread()
	}
	items := []sideItem{
		{v: view{kind: vTimeline}, count: unreadTL},
		{v: view{kind: vMentions}, count: mentions},
		{v: view{kind: vThreads}, count: threadsUnread},
	}
	if ix.OnPod || ix.Local {
		items = append(items, sideItem{v: view{kind: vPod}, count: core.UnreadCount(ix.Community())})
	}
	items = append(items, []sideItem{
		{v: view{kind: vBookmarks}},
		{v: view{kind: vDiscover}},
		{v: view{kind: vFeeds}},
		{v: view{kind: vMe}},
	}...)
	feedsAt := 0
	for i := range items {
		items[i].icon, items[i].label = viewInfo[items[i].v.kind].icon, viewName(ix, items[i].v.kind)
		if items[i].v.kind == vFeeds {
			feedsAt = i
		}
	}
	// Feeds with problems flag the Feeds entry.
	var feeds []*store.Feed
	for _, f := range ix.Feeds {
		if f.Kind == store.KindFollow {
			feeds = append(feeds, f)
			if needsReview(f) {
				items[feedsAt].alert = true
			}
		}
	}
	sort.Slice(feeds, func(i, j int) bool {
		return strings.ToLower(feeds[i].DisplayNick()) < strings.ToLower(feeds[j].DisplayNick())
	})
	if len(feeds) > 0 {
		items = append(items, sideItem{header: true, label: fmt.Sprintf("FOLLOWING · %d", len(feeds))})
	}
	for _, f := range feeds {
		items = append(items, sideItem{
			v:      view{kind: vFeed, feedID: f.ID},
			label:  f.DisplayNick(),
			count:  f.Unread,
			alert:  needsReview(f),
			failed: f.Error != "",
			url:    f.URL,
		})
	}
	s.items = items
	// keep the cursor on the current view
	for i, it := range items {
		if !it.header && it.v.kind == current.kind && it.v.feedID == current.feedID {
			s.cursor = i
			return
		}
	}
	if s.cursor >= len(items) {
		s.cursor = 0
	}
}

func (s *sidebar) move(d int) {
	n := s.cursor + d
	for n >= 0 && n < len(s.items) && s.items[n].header {
		n += d
	}
	if n >= 0 && n < len(s.items) {
		s.cursor = n
	}
}

func (s *sidebar) selected() *sideItem {
	if s.cursor < 0 || s.cursor >= len(s.items) {
		return nil
	}
	return &s.items[s.cursor]
}

func (a *App) renderSidebar(width, height int, focused, rail bool) string {
	s := &a.side
	st := a.st
	var lines []string
	s.ranges = s.ranges[:0]
	if s.offset > s.cursor {
		s.offset = s.cursor
	}
	if s.cursor-s.offset >= height {
		s.offset = s.cursor - height + 1
	}
	for i := s.offset; i < len(s.items) && len(lines) < height; i++ {
		it := s.items[i]
		cur := it.v.kind == a.view.kind && it.v.feedID == a.view.feedID && !it.header
		sel := focused && i == s.cursor
		var line string
		switch {
		case it.header:
			if rail {
				line = st.faint.Render(strings.Repeat("─", width))
			} else {
				line = " " + st.faint.Render(it.label)
				if len(lines) > 0 {
					lines = append(lines, "")
				}
			}
		case rail:
			icon := it.icon
			if it.v.kind == vFeed {
				icon = feedDot(it, st)
			} else if cur {
				icon = st.accent.Render(icon)
			} else {
				icon = st.muted.Render(icon)
			}
			dot := " "
			if it.count > 0 {
				dot = st.unread.Render("•")
			}
			line = " " + icon + dot
		default:
			marker := "  "
			if cur {
				marker = st.accent.Render("▌") + " "
			}
			var label string
			if it.v.kind == vFeed {
				name := st.text
				if it.failed {
					name = st.faint
				}
				label = feedDot(it, st) + " " + a.followName(it.label, it.url, name)
			} else {
				ls := st.muted
				if cur {
					ls = st.bold
				}
				is := st.faint
				if cur {
					is = st.accent
				}
				label = is.Render(it.icon) + " " + ls.Render(it.label)
			}
			right := ""
			if it.alert {
				right = st.warn.Render("⚠")
			}
			if it.count > 0 {
				c := fmt.Sprint(it.count)
				if it.count > 999 {
					c = "999+"
				}
				if right != "" {
					right += " "
				}
				right += st.unread.Render(c)
			}
			line = marker + headerLine(label, right, width-3)
		}
		line = pad(line, width)
		if sel {
			line = withBackground(line, st.selBg, width)
			if st.selBg == "" {
				line = st.accent.Render("›") + ansi.Cut(line, 1, width)
			}
		}
		s.ranges = append(s.ranges, struct{ idx, y0, y1 int }{i, len(lines), len(lines) + 1})
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// feedDot is a followed feed's dot: its author color, or faint like the
// rest of the entry while the feed can't be fetched.
func feedDot(it sideItem, st *styles) string {
	if it.failed {
		return st.faint.Render("●")
	}
	return st.author(it.url).Render("●")
}

func (s *sidebar) hit(y int) (int, bool) {
	for _, r := range s.ranges {
		if y >= r.y0 && y < r.y1 && !s.items[r.idx].header {
			return r.idx, true
		}
	}
	return 0, false
}
