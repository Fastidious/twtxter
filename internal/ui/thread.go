package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
)

const maxIndent = 4 // tree levels before deeper replies collapse into a zoom row

type trowKind int

const (
	rowTwt trowKind = iota
	rowMissing
	rowFolded
	rowDeeper
)

// trow is one selectable row of the thread pane.
type trow struct {
	kind   trowKind
	node   *core.Node
	rails  string // guide rails for the first line
	cont   string // guide rails for following lines
	hidden int    // replies hidden behind a fold / depth limit
	quote  string // flat mode: "re: …" context
	rel    int    // depth relative to the displayed root
}

// threadPane shows the conversation around the selected twt.
type threadPane struct {
	root   string   // conversation root hash
	zoom   []string // zoom stack (hashes); the last is the displayed root
	folded map[string]bool
	flat   bool
	cursor int
	offset int
	// skip is how many lines of skipOf, the selected twt, are scrolled
	// out above the pane when that twt alone is taller than the pane. It
	// goes by hash so that the position holds while the rows are rebuilt.
	skip   int
	skipOf string
	// From the last render: tallOf is the selected twt when it is taller
	// than the pane, which scrolls through it up to tallMax lines; avail
	// is how many lines the pane had for rows.
	tallOf  string
	tallMax int
	avail   int
	rows    []trow
	th      *core.Thread
	focus   string // hash to highlight / keep the cursor on
	ranges  []struct{ idx, y0, y1 int }
}

func newThreadPane(flat bool) *threadPane {
	return &threadPane{folded: map[string]bool{}, flat: flat}
}

// show switches to the conversation of t (keeping state if it's the same).
func (p *threadPane) show(ix *core.Index, t *store.Twt) {
	if t == nil {
		p.root, p.th, p.rows, p.zoom = "", nil, nil, nil
		return
	}
	root := ix.RootOf(t)
	if root != p.root {
		p.root = root
		p.zoom = nil
		p.folded = map[string]bool{}
		p.cursor, p.offset = 0, 0
	}
	if t.Hash != p.focus {
		p.skip, p.skipOf = 0, "" // a twt picked in the list shows from its start
	}
	p.focus = t.Hash
	p.land(ix, t.Hash)
}

// update shows the conversation as it is in ix, which replaces old. An edit
// changes a twt's hash, so the pane goes from the old one to the new. It
// reports false when all it showed was a twt that has been deleted.
func (p *threadPane) update(old, ix *core.Index) bool {
	if t := p.selectedTwt(); t != nil {
		if n := ix.EditedTo(old, t); n != nil && (ix.RootOf(n) == p.root || leaves(ix, t)) {
			p.show(ix, n)
			return true
		}
	}
	if old != nil {
		if n := ix.EditedTo(old, old.Lookup(p.focus)); n != nil && ix.RootOf(n) == p.root {
			p.focus = n.Hash
		}
	}
	p.rebuild(ix)
	return p.th.Root.Twt != nil || len(p.th.Root.Children) > 0 || old == nil || old.Lookup(p.root) == nil
}

// land rebuilds the pane with the cursor on the twt hash. A twt in a folded
// branch, past the depth limit or outside the zoomed branch has no row, so
// land reveals it first.
func (p *threadPane) land(ix *core.Index, hash string) {
	p.rebuild(ix)
	if p.root == "" || p.cursorTo(hash) || !p.reveal(hash) {
		return
	}
	p.rebuild(ix)
	p.cursorTo(hash)
}

// reveal changes the folds and zooms so that the twt hash gets a row: it
// zooms out of branches the twt isn't in, unfolds the replies leading to
// it, then zooms in at the depth limit the way the "deeper replies" rows
// do. It reports whether it changed anything.
func (p *threadPane) reveal(hash string) bool {
	n := p.th.Find(hash)
	if n == nil {
		return false
	}
	on := map[string]bool{}
	for a := n; a != nil; a = a.Parent {
		on[a.Hash] = true
	}
	k := 0
	for k < len(p.zoom) && on[p.zoom[k]] {
		k++
	}
	changed := k < len(p.zoom)
	p.zoom = p.zoom[:k]
	if !p.flat {
		base := p.th.Root
		if k > 0 {
			base = p.th.Find(p.zoom[k-1])
		}
		var path []*core.Node // from base down to n's parent
		for a := n.Parent; a != nil && a.Depth >= base.Depth; a = a.Parent {
			path = append([]*core.Node{a}, path...)
		}
		for _, a := range path {
			if p.folded[a.Hash] {
				delete(p.folded, a.Hash)
				changed = true
			}
		}
		for _, a := range path {
			if n.Depth-base.Depth <= maxIndent {
				break
			}
			if a.Depth-base.Depth == maxIndent {
				p.zoom = append(p.zoom, a.Hash)
				base = a
				changed = true
			}
		}
	}
	if changed {
		p.offset = 0
	}
	return changed
}

func (p *threadPane) displayRoot() string {
	if len(p.zoom) > 0 {
		return p.zoom[len(p.zoom)-1]
	}
	return p.root
}

func (p *threadPane) rebuild(ix *core.Index) {
	if p.root == "" {
		p.rows = nil
		return
	}
	p.th = ix.Thread(p.root)
	start := p.th.Root
	if r := p.displayRoot(); r != p.root {
		if n := p.th.Find(r); n != nil {
			start = n
		} else {
			p.zoom = nil
		}
	}
	p.rows = p.rows[:0]
	if p.flat {
		p.buildFlat(ix, start)
	} else {
		p.buildTree(start, "", "", 0, true)
	}
	if p.cursor >= len(p.rows) {
		p.cursor = max(len(p.rows)-1, 0)
	}
}

func (p *threadPane) buildTree(n *core.Node, rails, cont string, depth int, isRoot bool) {
	kind := rowTwt
	if n.Twt == nil {
		kind = rowMissing
	}
	p.rows = append(p.rows, trow{kind: kind, node: n, rails: rails, cont: cont, rel: depth})
	if len(n.Children) == 0 {
		return
	}
	if p.folded[n.Hash] {
		p.rows = append(p.rows, trow{kind: rowFolded, node: n, rails: cont + "╰ ", cont: cont + "  ", hidden: subtreeSize(n)})
		return
	}
	if depth >= maxIndent {
		p.rows = append(p.rows, trow{kind: rowDeeper, node: n, rails: cont + "╰ ", cont: cont + "  ", hidden: subtreeSize(n)})
		return
	}
	for i, c := range n.Children {
		last := i == len(n.Children)-1
		branch, next := "├─ ", "│  "
		if last {
			branch, next = "╰─ ", "   "
		}
		p.buildTree(c, cont+branch, cont+next, depth+1, false)
	}
}

func subtreeSize(n *core.Node) int {
	s := 0
	for _, c := range n.Children {
		s += 1 + subtreeSize(c)
	}
	return s
}

func (p *threadPane) buildFlat(ix *core.Index, start *core.Node) {
	var nodes []*core.Node
	var walk func(n *core.Node)
	walk = func(n *core.Node) {
		nodes = append(nodes, n)
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(start)
	// chronological, missing twts last
	sortNodes(nodes)
	for _, n := range nodes {
		r := trow{kind: rowTwt, node: n}
		if n.Twt == nil {
			r.kind = rowMissing
		}
		if n.Parent != nil && n.Parent != start && n.Parent.Twt != nil {
			r.quote = n.Parent.Hash
		}
		p.rows = append(p.rows, r)
	}
}

func sortNodes(ns []*core.Node) {
	for i := 1; i < len(ns); i++ {
		for j := i; j > 0 && less(ns[j], ns[j-1]); j-- {
			ns[j], ns[j-1] = ns[j-1], ns[j]
		}
	}
}

func less(a, b *core.Node) bool {
	if a.Twt == nil || b.Twt == nil {
		return a.Twt != nil
	}
	return a.Twt.Created.Before(b.Twt.Created)
}

// cursorTo puts the cursor on the twt hash and reports whether it has a row.
func (p *threadPane) cursorTo(hash string) bool {
	for i, r := range p.rows {
		if (r.kind == rowTwt || r.kind == rowMissing) && r.node.Hash == hash {
			p.cursor = i
			return true
		}
	}
	return false
}

func (p *threadPane) selected() *trow {
	if p.cursor < 0 || p.cursor >= len(p.rows) {
		return nil
	}
	return &p.rows[p.cursor]
}

func (p *threadPane) selectedTwt() *store.Twt {
	if r := p.selected(); r != nil && r.kind == rowTwt {
		return r.node.Twt
	}
	return nil
}

func (p *threadPane) move(d int) {
	was := p.cursor
	p.cursor = min(max(p.cursor+d, 0), max(len(p.rows)-1, 0))
	if p.cursor == was {
		return
	}
	// Reached going down, a twt taller than the pane shows from its start;
	// going up, from its end, so that going on up scrolls through it.
	p.skip, p.skipOf = 0, ""
	if r := p.selected(); d < 0 && r != nil && r.kind == rowTwt {
		p.skip, p.skipOf = math.MaxInt, r.node.Hash
	}
}

// threadScroll is how many lines ↑, ↓ and a turn of the wheel scroll a twt
// taller than the pane.
const threadScroll = 3

// scroll moves the view n lines down (up when negative) inside the
// selected twt when it is taller than the pane. It reports false when the
// twt fits, or its end that way is already in view: then the cursor moves.
func (p *threadPane) scroll(n int) bool {
	r := p.selected()
	if r == nil || r.kind != rowTwt || r.node.Hash != p.tallOf {
		return false
	}
	skip := 0
	if p.skipOf == p.tallOf {
		skip = min(p.skip, p.tallMax)
	}
	next := min(max(skip+n, 0), p.tallMax)
	if next == skip {
		return false
	}
	p.skip, p.skipOf = next, p.tallOf
	return true
}

// pageLines is how far PgUp and PgDn scroll a twt taller than the pane:
// a pane's height, less two lines kept for context.
func (p *threadPane) pageLines() int { return max(p.avail-2, 1) }

// step goes down (d > 0) or up through the thread: by lines while the
// selected twt runs past the pane that way, otherwise by rows.
func (p *threadPane) step(d, lines, rows int) {
	if !p.scroll(d * lines) {
		p.move(d * rows)
	}
}

// top selects the first row, from its start.
func (p *threadPane) top() {
	p.cursor, p.skip, p.skipOf = 0, 0, ""
}

// bottom selects the last row, at its end.
func (p *threadPane) bottom() {
	p.cursor = max(len(p.rows)-1, 0)
	p.skip, p.skipOf = 0, ""
	if r := p.selected(); r != nil && r.kind == rowTwt {
		p.skip, p.skipOf = math.MaxInt, r.node.Hash
	}
}

// pick selects row i, as a click does.
func (p *threadPane) pick(i int) {
	if i != p.cursor {
		p.cursor, p.skip, p.skipOf = i, 0, ""
	}
}

// more reports whether the selected twt runs past the bottom of the pane
// and past its top, as the last render drew it.
func (p *threadPane) more() (below, above bool) {
	r := p.selected()
	if r == nil || r.kind != rowTwt || r.node.Hash != p.tallOf {
		return false, false
	}
	skip := 0
	if p.skipOf == p.tallOf {
		skip = p.skip
	}
	return skip < p.tallMax, skip > 0
}

// enter zooms into the selected branch (or unfolds).
func (p *threadPane) enter(ix *core.Index) bool {
	r := p.selected()
	if r == nil {
		return false
	}
	switch r.kind {
	case rowFolded:
		delete(p.folded, r.node.Hash)
		p.rebuild(ix)
		return true
	case rowDeeper:
		p.zoom = append(p.zoom, r.node.Hash)
		p.rebuild(ix)
		p.cursor = 0
		return true
	case rowTwt, rowMissing:
		if len(r.node.Children) > 0 && r.node.Hash != p.displayRoot() {
			p.zoom = append(p.zoom, r.node.Hash)
			p.rebuild(ix)
			p.cursor = 0
			return true
		}
	}
	return false
}

// back zooms out one level. It returns false at the top.
func (p *threadPane) back(ix *core.Index) bool {
	if len(p.zoom) == 0 {
		return false
	}
	from := p.zoom[len(p.zoom)-1]
	p.zoom = p.zoom[:len(p.zoom)-1]
	p.rebuild(ix)
	p.cursorTo(from)
	return true
}

// toggleFold folds/unfolds the selected node's replies.
func (p *threadPane) toggleFold(ix *core.Index) {
	r := p.selected()
	if r == nil || len(r.node.Children) == 0 {
		return
	}
	h := r.node.Hash
	p.folded[h] = !p.folded[h]
	p.rebuild(ix)
	p.cursorTo(h)
}

// breadcrumbs renders "root › a › b" for the zoom stack.
func (a *App) breadcrumbs(p *threadPane, width int) string {
	if len(p.zoom) == 0 {
		return ""
	}
	var parts []string
	name := func(h string) string {
		if t := a.ix.Lookup(h); t != nil {
			if f := a.ix.Feed(t); f != nil {
				return a.inlineName(f.DisplayNick(), t.FeedURL, a.st.author(t.FeedURL))
			}
			return t.Nick
		}
		return a.st.faint.Render("#" + h)
	}
	parts = append(parts, name(p.root))
	for _, h := range p.zoom {
		parts = append(parts, name(h))
	}
	s := strings.Join(parts, a.st.faint.Render(" › ")) + a.st.faint.Render("  (zoomed · "+a.keys.First(ActBack)+" out)")
	return ansi.TruncateLeft(s, max(ansi.StringWidth(s)-width, 0), "…")
}

// renderThread draws the thread pane content.
func (a *App) renderThread(p *threadPane, width, height int, focused bool) string {
	if p.root == "" || p.th == nil {
		return a.st.faint.Render("\n  Select a twt to see its conversation.")
	}
	var header []string
	if bc := a.breadcrumbs(p, width-2); bc != "" {
		header = append(header, " "+bc, a.st.faint.Render(strings.Repeat("─", width)))
	}
	if p.th.Root.Twt == nil && len(p.zoom) == 0 && len(p.th.MissingAuthors) > 0 && a.lookingFor(p.root) {
		header = append(header, a.st.faint.Render(ansi.Truncate(" ⋯ looking for the start of this conversation…", width, "…")))
	}
	avail := height - len(header)
	draw := func(i int) string { return a.drawTrow(p, i, width, focused && i == p.cursor) }
	// keep cursor visible
	if p.offset > p.cursor {
		p.offset = p.cursor
	}
	hs := map[int]int{}
	h := func(i int) int {
		if v, ok := hs[i]; ok {
			return v
		}
		v := strings.Count(draw(i), "\n") + 1
		hs[i] = v
		return v
	}
	for {
		total := 0
		for i := p.offset; i <= p.cursor && i < len(p.rows); i++ {
			total += h(i)
		}
		if total <= avail || p.offset >= p.cursor {
			break
		}
		p.offset++
	}
	// A twt taller than the pane is at its top, and is drawn from skip
	// lines in: ↑ and ↓ scroll through it (see scroll).
	skip := 0
	p.tallOf, p.tallMax, p.avail = "", 0, avail
	if r := p.selected(); r != nil && r.kind == rowTwt && p.offset == p.cursor && avail > 0 && h(p.cursor) > avail {
		p.tallOf, p.tallMax = r.node.Hash, h(p.cursor)-avail
		if p.skipOf == p.tallOf {
			skip = min(max(p.skip, 0), p.tallMax)
			p.skip = skip
		}
	}
	out := append([]string(nil), header...)
	p.ranges = p.ranges[:0]
	y := len(header)
	for i := p.offset; i < len(p.rows) && y < height; i++ {
		block := strings.Split(draw(i), "\n")
		if i == p.offset {
			block = block[skip:]
		}
		if y+len(block) > height {
			block = block[:height-y]
		}
		p.ranges = append(p.ranges, struct{ idx, y0, y1 int }{i, y, y + len(block)})
		out = append(out, block...)
		y += len(block)
	}
	if p.th.Size <= 1 && len(p.th.Root.Children) == 0 && y < height-1 {
		k := a.keys
		hint := a.st.faint.Render("  No replies yet · ") + a.st.key.Render(k.First(ActReply)) + a.st.faint.Render(" to reply")
		out = append(out, hint)
	}
	return strings.Join(out, "\n")
}

func (a *App) drawTrow(p *threadPane, i, width int, sel bool) string {
	r := p.rows[i]
	hashFocus := r.node != nil && r.node.Hash == p.focus
	key := fmt.Sprintf("tr|%s|%d|%d|%t|%t|%s|%t", r.node.Hash, r.kind, width, sel, hashFocus, r.rails, p.flat)
	if r.node.Twt != nil {
		key += fmt.Sprintf("|%t|%t|%t", r.node.Twt.Read, r.node.Twt.Marked, a.raw[r.node.Twt.ID])
	}
	if s, ok := a.cache[key]; ok {
		return s
	}
	st := a.st
	railS := st.faint
	g := "  "
	if sel {
		g = st.accent.Render("▌") + " "
	} else if hashFocus {
		g = st.accent.Render("┃") + " "
	}
	railW := ansi.StringWidth(r.rails)
	avW := 0
	if r.kind == rowTwt && a.avatarsOn() && width-gutterW-railW >= 44 {
		avW = avatarCols + 1
	}
	cw := max(width-gutterW-railW-avW-1, 12)
	var lines []string
	switch r.kind {
	case rowFolded:
		lines = []string{st.muted.Render(fmt.Sprintf("▸ %d %s folded", r.hidden, plural(r.hidden, "reply", "replies")))}
	case rowDeeper:
		lines = []string{st.accent.Render(fmt.Sprintf("▸ %d deeper %s", r.hidden, plural(r.hidden, "reply", "replies"))) + st.faint.Render(" ("+a.keys.First(ActOpen)+" to zoom in)")}
	case rowMissing:
		lines = []string{st.faint.Render("⋯ twt #" + r.node.Hash + " isn't in any feed you know")}
	default:
		t := r.node.Twt
		f := a.ix.Feed(t)
		nick := t.Nick
		if f != nil {
			nick = f.DisplayNick()
		}
		ts := a.timeLabel(t.Created)
		if sel {
			ts = absTime(t.Created)
		}
		suffix := st.faint.Render("· "+ts) + a.heldTwtNote(t.Hash)
		if r.node.Depth > maxIndent || len(p.zoom) > 0 && r.node.Depth > 0 {
			suffix += " " + st.faint.Render(fmt.Sprintf("┇depth %d", r.node.Depth))
		}
		if !t.Present && !t.Archived {
			suffix += " " + st.warn.Render("· deleted")
		}
		if t.FeedKind == store.KindPeek {
			suffix += " " + st.faint.Render("· not followed")
		}
		var right []string
		if t.Marked {
			right = append(right, st.accent.Render("★"))
		}
		if !t.Read {
			right = append(right, st.unread.Render("●"))
		}
		rs := strings.Join(right, " ")
		left := a.nameHeader(nick, t.FeedURL, st.author(t.FeedURL), suffix, cw-ansi.StringWidth(rs)-1)
		lines = append(lines, headerLine(left, rs, cw))
		if r.quote != "" {
			if pt := a.ix.Lookup(r.quote); pt != nil {
				pn := pt.Nick
				if pf := a.ix.Feed(pt); pf != nil {
					pn = pf.DisplayNick()
				}
				q := st.faint.Render("↳ re: ") + a.inlineName(pn, pt.FeedURL, st.author(pt.FeedURL).Faint(true)) + st.faint.Render(" · "+a.snippet(pt))
				lines = append(lines, ansi.Truncate(q, cw, "…"))
			}
		}
		body := a.renderBody(t, bodyOpts{width: cw, raw: a.raw[t.ID], media: a.cfg.Images.InlineMedia, maxImg: 14, maxImgW: 72})
		lines = append(lines, body.lines...)
	}
	// The avatar sits left of the text; below it, the rail to this twt's
	// replies continues so the tree stays connected.
	var av []string
	if avW > 0 {
		av = strings.Split(a.avatar(r.node.Twt.FeedURL, a.ix.Feed(r.node.Twt), avatarCols, avatarRows), "\n")
	}
	hasKids := len(r.node.Children) > 0 && !p.folded[r.node.Hash] && !p.flat && r.rel < maxIndent
	var out []string
	for j, l := range lines {
		rails := r.cont
		if j == 0 {
			rails = r.rails
		}
		lead := ""
		switch {
		case avW == 0:
		case j < len(av):
			lead = pad(av[j], avatarCols) + " "
		case hasKids:
			lead = railS.Render("│") + strings.Repeat(" ", avW-1)
		default:
			lead = strings.Repeat(" ", avW)
		}
		line := pad(g+railS.Render(rails)+lead+l, width)
		if sel {
			line = withBackground(line, st.selBg, width)
		}
		out = append(out, line)
	}
	// spacing line carrying the rails down
	if r.kind == rowTwt || r.kind == rowMissing {
		spacer := r.cont
		if len(r.node.Children) > 0 && !p.folded[r.node.Hash] && !p.flat && r.rel < maxIndent {
			spacer += "│"
		}
		out = append(out, pad("  "+railS.Render(spacer), width))
	}
	s := strings.Join(out, "\n")
	a.cache[key] = s
	return s
}

func (p *threadPane) hit(y int) (int, bool) {
	for _, r := range p.ranges {
		if y >= r.y0 && y < r.y1 {
			return r.idx, true
		}
	}
	return 0, false
}
