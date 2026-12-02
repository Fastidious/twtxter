package ui

import (
	"fmt"
	"strings"

	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
)

// item is a row of the main list.
type item interface {
	key() string
	selectable() bool
}

type twtItem struct {
	t   *store.Twt
	dim bool
}

type convItem struct{ c *core.Conversation }

type feedItem struct{ f *store.Feed }

type suggItem struct{ s *core.Suggestion }

type profileItem struct{ f *store.Feed }

type dividerItem struct{ text string }

type archiveItem struct{ feedID int64 }

type emptyItem struct{ text, hint string }

func (i twtItem) key() string        { return fmt.Sprintf("t%d", i.t.ID) }
func (i convItem) key() string       { return "c" + i.c.Root }
func (i feedItem) key() string       { return fmt.Sprintf("f%d", i.f.ID) }
func (i suggItem) key() string       { return "s" + i.s.URL }
func (i profileItem) key() string    { return fmt.Sprintf("p%d", i.f.ID) }
func (i dividerItem) key() string    { return "d" + i.text }
func (i archiveItem) key() string    { return fmt.Sprintf("a%d", i.feedID) }
func (i emptyItem) key() string      { return "e" }
func (i twtItem) selectable() bool   { return true }
func (convItem) selectable() bool    { return true }
func (feedItem) selectable() bool    { return true }
func (suggItem) selectable() bool    { return true }
func (profileItem) selectable() bool { return true }
func (dividerItem) selectable() bool { return false }
func (archiveItem) selectable() bool { return true }
func (emptyItem) selectable() bool   { return false }

// list is a virtualized, variable-height list. Only visible items are
// rendered; rendered items are cached by the App.
type list struct {
	items  []item
	cursor int
	offset int

	// last render geometry, for mouse hit testing and media preparation
	ranges []struct{ idx, y0, y1 int }
}

func (l *list) setItems(items []item, keepKey string) {
	l.items = items
	l.cursor = 0
	if keepKey != "" {
		for i, it := range items {
			if it.key() == keepKey {
				l.cursor = i
				break
			}
		}
	}
	l.fixCursor(1)
	if l.offset > l.cursor {
		l.offset = l.cursor
	}
}

func (l *list) selected() item {
	if l.cursor < 0 || l.cursor >= len(l.items) {
		return nil
	}
	it := l.items[l.cursor]
	if !it.selectable() {
		return nil
	}
	return it
}

func (l *list) selectedKey() string {
	if it := l.selected(); it != nil {
		return it.key()
	}
	return ""
}

// fixCursor moves the cursor onto a selectable item, searching in dir.
func (l *list) fixCursor(dir int) {
	if len(l.items) == 0 {
		l.cursor = 0
		return
	}
	l.cursor = min(max(l.cursor, 0), len(l.items)-1)
	for i := l.cursor; i >= 0 && i < len(l.items); i += dir {
		if l.items[i].selectable() {
			l.cursor = i
			return
		}
	}
	for i := l.cursor; i >= 0 && i < len(l.items); i -= dir {
		if l.items[i].selectable() {
			l.cursor = i
			return
		}
	}
}

func (l *list) move(delta int) bool {
	old := l.cursor
	dir := 1
	if delta < 0 {
		dir = -1
	}
	for n := 0; n < abs(delta); n++ {
		next := l.cursor + dir
		for next >= 0 && next < len(l.items) && !l.items[next].selectable() {
			next += dir
		}
		if next < 0 || next >= len(l.items) {
			break
		}
		l.cursor = next
	}
	return l.cursor != old
}

func (l *list) home() { l.cursor = 0; l.fixCursor(1) }
func (l *list) end()  { l.cursor = len(l.items) - 1; l.fixCursor(-1) }

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// render draws the visible window of the list. heightOf/render come from
// the App (cached card rendering).
func (l *list) render(width, height int, draw func(it item, selected bool) string) string {
	l.ranges = l.ranges[:0]
	if len(l.items) == 0 || height <= 0 {
		return ""
	}
	l.cursor = min(max(l.cursor, 0), len(l.items)-1)
	if l.offset > l.cursor {
		l.offset = l.cursor
	}
	// Scroll so the cursor item fits; keep one item of context above when
	// possible.
	heights := map[int]int{}
	h := func(i int) int {
		if v, ok := heights[i]; ok {
			return v
		}
		v := strings.Count(draw(l.items[i], i == l.cursor), "\n") + 1
		heights[i] = v
		return v
	}
	for {
		total := 0
		for i := l.offset; i <= l.cursor; i++ {
			total += h(i)
		}
		if total <= height || l.offset >= l.cursor {
			break
		}
		l.offset++
	}
	if l.offset == l.cursor && l.offset > 0 && h(l.offset-1)+h(l.cursor) <= height/2 {
		l.offset--
	}
	var out []string
	y := 0
	for i := l.offset; i < len(l.items) && y < height; i++ {
		block := strings.Split(draw(l.items[i], i == l.cursor), "\n")
		if y+len(block) > height {
			block = block[:height-y]
		}
		l.ranges = append(l.ranges, struct{ idx, y0, y1 int }{i, y, y + len(block)})
		out = append(out, block...)
		y += len(block)
	}
	return strings.Join(out, "\n")
}

// hit returns the item index at row y of the last render.
func (l *list) hit(y int) (int, bool) {
	for _, r := range l.ranges {
		if y >= r.y0 && y < r.y1 {
			return r.idx, l.items[r.idx].selectable()
		}
	}
	return 0, false
}

// visible returns the indexes rendered last time.
func (l *list) visible() []int {
	out := make([]int, 0, len(l.ranges))
	for _, r := range l.ranges {
		out = append(out, r.idx)
	}
	return out
}
