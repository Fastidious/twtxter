package ui

import (
	"fmt"
	"image"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/avatar"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

const (
	avatarCols = 4
	avatarRows = 2
	gutterW    = 2
)

func (a *App) mediaOn() bool {
	return a.media != nil && a.media.Caps.Inline != media.ProtoNone
}

func (a *App) avatarsOn() bool { return a.cfg.Images.Avatars && a.mediaOn() }

// avatarURL returns a feed's avatar URL, if any.
func avatarURL(f *store.Feed) string {
	if f == nil {
		return ""
	}
	return f.Meta.Avatar(f.URL)
}

// avatar renders a cols x rows avatar for a feed: its image when loaded,
// otherwise a generated pixel-art avatar in the author's color. Both go
// through the same renderer, so every avatar has the same size and look.
func (a *App) avatar(feedURL string, f *store.Feed, cols, rows int) string {
	if u := avatarURL(f); u != "" && a.media.Caps.Inline != media.ProtoIdenticon {
		if s, ok := a.media.Avatar(u, cols, rows); ok {
			return s
		}
	}
	key := fmt.Sprintf("default:%s:%t:%s", a.theme.Name, a.dark, twtxt.NormalizeFeedURL(feedURL))
	c := a.st.p.Author(feedURL)
	a.media.Register(key, func() image.Image { return avatar.DefaultAvatar(twtxt.NormalizeFeedURL(feedURL), c) })
	s, _ := a.media.Avatar(key, cols, rows)
	return s
}

// gutter returns the left selection marker.
func (a *App) gutter(sel bool) string {
	switch {
	case sel && a.inactiveSel:
		return a.st.muted.Render("▌") + " "
	case sel:
		return a.st.accent.Render("▌") + " "
	}
	return "  "
}

// compose places an avatar block left of content lines, with the gutter.
func (a *App) compose(sel bool, avatar string, avW int, lines []string, width int) string {
	// Each entry must be one screen line: a wrapped entry would start its
	// second line at column 0, leaving the gutter and avatar column behind.
	for i, l := range lines {
		if strings.Contains(l, "\n") {
			flat := append([]string(nil), lines[:i]...)
			for _, l := range lines[i:] {
				flat = append(flat, strings.Split(l, "\n")...)
			}
			lines = flat
			break
		}
	}
	var av []string
	if avatar != "" {
		av = strings.Split(avatar, "\n")
	}
	rows := max(len(lines), len(av))
	var out []string
	for i := 0; i < rows; i++ {
		var b strings.Builder
		b.WriteString(a.gutter(sel))
		if avW > 0 {
			if i < len(av) {
				b.WriteString(pad(av[i], avW-1) + " ")
			} else {
				b.WriteString(strings.Repeat(" ", avW))
			}
		}
		if i < len(lines) {
			b.WriteString(lines[i])
		}
		line := pad(b.String(), width)
		if sel && !a.inactiveSel {
			line = withBackground(line, a.st.selBg, width)
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// headerLine lays out left and right parts on one line of width.
func headerLine(left, right string, width int) string {
	lw, rw := ansi.StringWidth(left), ansi.StringWidth(right)
	if lw+rw+1 > width {
		left = ansi.Truncate(left, max(width-rw-1, 1), "…")
		lw = ansi.StringWidth(left)
	}
	if lw+rw > width {
		return ansi.Truncate(left, width, "…")
	}
	return left + strings.Repeat(" ", width-lw-rw) + right
}

type cardOpts struct {
	context bool // show "in thread" hint for replies
	dim     bool
	compact bool // no avatar, used for narrow panes
	noMedia bool
}

// twtCard renders a twt as a card.
func (a *App) twtCard(t *store.Twt, width int, sel bool, o cardOpts) string {
	st := a.st
	f := a.ix.Feed(t)
	avW := 0
	if a.avatarsOn() && !o.compact && width >= 40 {
		avW = avatarCols + 1
	}
	cw := max(width-gutterW-avW-1, 10)

	nick := t.Nick
	if f != nil {
		nick = f.DisplayNick()
	}
	suffix := st.faint.Render("· " + a.timeLabel(t.Created))
	if a.ix.IsOwn(t) {
		suffix += " " + st.badge.Render("· you") + a.heldTwtNote(t.Hash)
	} else if t.FeedKind == store.KindPeek {
		suffix += " " + st.faint.Render("· not followed")
	}
	if f != nil {
		switch f.Meta.Type() {
		case "bot":
			suffix += " " + st.faint.Render("[bot]")
		case "rss":
			suffix += " " + st.faint.Render("[rss]")
		}
	}
	if !t.Present && !t.Archived {
		suffix += " " + st.warn.Render("· deleted")
	}
	var right []string
	if a.ix.MentionsMe(t) {
		right = append(right, st.mentionMe.Render("@"))
	}
	if t.Marked {
		right = append(right, st.accent.Render("★"))
	}
	if n := a.ix.ReplyCount(t.Hash); n > 0 {
		right = append(right, st.muted.Render(fmt.Sprintf("↲ %d", n)))
	}
	if !t.Read {
		right = append(right, st.unread.Render("●"))
	}
	rs := strings.Join(right, " ")
	left := a.nameHeader(nick, t.FeedURL, st.author(t.FeedURL), suffix, cw-ansi.StringWidth(rs)-1)
	lines := []string{headerLine(left, rs, cw)}
	body := a.renderBody(t, bodyOpts{width: cw, raw: a.raw[t.ID], dim: o.dim, media: !o.noMedia && a.cfg.Images.InlineMedia, maxImg: 8})
	lines = append(lines, body.lines...)
	if o.context && t.Subject != "" {
		if hint := a.threadHint(t, cw); hint != "" {
			lines = append(lines, hint)
		}
	}
	var av string
	if avW > 0 {
		av = a.avatar(t.FeedURL, f, avatarCols, avatarRows)
	}
	return a.compose(sel, av, avW, lines, width) + "\n"
}

// threadHint is the "↳ in thread: author · snippet" context line.
func (a *App) threadHint(t *store.Twt, width int) string {
	root := a.ix.RootOf(t)
	if root == t.Hash {
		return ""
	}
	rt := a.ix.Lookup(root)
	if rt == nil {
		// The start isn't in any known feed: name whom the reply addresses
		// rather than showing a hash.
		if ms := a.ix.Doc(t).Mentions; len(ms) > 0 {
			m := ms[0]
			s := a.st.faint.Render("↳ re ") + a.inlineName(a.ix.NickFor(m), m.URL, a.st.author(m.URL).Faint(true)) + a.st.faint.Render(" (start of conversation not in your feeds)")
			return ansi.Truncate(s, width, "…")
		}
		return a.st.faint.Render(ansi.Truncate("↳ start of conversation not in your feeds", width, "…"))
	}
	nick := rt.Nick
	if f := a.ix.Feed(rt); f != nil {
		nick = f.DisplayNick()
	}
	snippet := a.snippet(rt)
	s := a.st.faint.Render("↳ re ") + a.inlineName(nick, rt.FeedURL, a.st.author(rt.FeedURL).Faint(true)) + a.st.faint.Render(": "+snippet)
	return ansi.Truncate(s, width, "…")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// profileCard renders a feed's profile header (feed view and your own).
func (a *App) profileCard(f *store.Feed, width int, sel bool) string {
	st := a.st
	const pc, pr = 10, 5
	avW := 0
	if a.avatarsOn() && width >= 50 {
		avW = pc + 2
	}
	cw := max(width-gutterW-avW-1, 10)
	title := st.author(f.URL).Render(f.DisplayNick())
	if f.MetaNick != "" && f.MetaNick != f.DisplayNick() {
		title += st.faint.Render(" (calls themselves " + f.MetaNick + ")")
	}
	switch f.Kind {
	case store.KindOwn:
		title += " " + st.badge.Render("· you")
	case store.KindFollow:
		title += " " + st.success.Render("· following")
	case store.KindPeek:
		title += " " + st.faint.Render("· not followed")
	}
	if t := f.Meta.Type(); t != "" {
		title += " " + st.faint.Render("["+t+"]")
	}
	lines := []string{title, st.link.Hyperlink(f.URL).Render(ansi.Truncate(f.URL, cw, "…"))}
	if d := f.Meta.Description(); d != "" {
		for _, l := range strings.Split(d, "\u2028") {
			lines = append(lines, wrapStyled(st.text, l, cw)...)
		}
	}
	if links := f.Meta.Links(); len(links) > 0 {
		lines = append(lines, a.linkLines(links, cw)...)
	}
	var facts []string
	if n, ok := f.Meta.Following(); ok {
		facts = append(facts, fmt.Sprintf("following %d", n))
	} else if fl := f.Meta.Follows(); len(fl) > 0 {
		facts = append(facts, fmt.Sprintf("following %d", len(fl)))
	}
	n := len(a.ix.FeedTwts(f.ID))
	facts = append(facts, fmt.Sprintf("%d %s", n, plural(n, "twt", "twts")))
	if r, ok := f.Meta.Refresh(); ok && !a.onPod() {
		facts = append(facts, "refresh "+r.String())
	}
	if f.Kind != store.KindOwn && !f.LastFetch.IsZero() && !a.onPod() {
		facts = append(facts, "fetched "+relTime(f.LastFetch, a.now))
	}
	lines = append(lines, st.muted.Render(ansi.Truncate(strings.Join(facts, " · "), cw, "…")))
	if f.Kind != store.KindOwn {
		if f.Error != "" {
			next := ""
			if !f.NextFetch.IsZero() && f.NextFetch.After(a.now) {
				next = " · next try " + f.NextFetch.Local().Format("15:04")
			}
			lines = append(lines, st.err.Render(ansi.Truncate("✗ "+f.Error+next, cw, "…")))
		}
		if f.NickChange != "" {
			lines = append(lines, st.warn.Render(ansi.Truncate(fmt.Sprintf("⚠ now calls themselves %q", f.NickChange), cw, "…")))
		}
		if f.PendingRedirect != "" {
			lines = append(lines, st.warn.Render(ansi.Truncate("⚠ moved permanently to "+f.PendingRedirect, cw, "…")))
		}
	}
	var hints []string
	k := a.keys
	hint := func(act Action, desc string) string {
		return st.key.Render(k.Keys(act)) + " " + st.faint.Render(desc)
	}
	switch f.Kind {
	case store.KindOwn:
		hints = append(hints, hint(ActMetadata, "edit metadata"), hint(ActNew, "new twt"))
	case store.KindFollow:
		hints = append(hints, hint(ActFollow, "unfollow"), hint(ActRename, "rename"), hint(ActNew, "mention"))
	default:
		hints = append(hints, hint(ActFollow, "follow"), hint(ActNew, "mention"))
	}
	if a.svc.HasArchive(f) {
		hints = append(hints, hint(ActLoadArchive, "load archive"))
	}
	lines = append(lines, strings.Join(hints, st.faint.Render(" · ")))
	var av string
	if avW > 0 {
		av = a.avatar(f.URL, f, pc, pr)
	}
	return a.compose(sel, av, avW, lines, width) + "\n" + a.st.faint.Render(strings.Repeat("─", width)) + "\n"
}

// linkLines lays out a feed's links after a "⌁" marker. Lines break between
// links, never inside one (labels have spaces, and a hyperlink split across
// lines reads as two), and continuation lines align under the first link. A
// label too long for a line of its own is shortened with "…".
func (a *App) linkLines(links []twtxt.Link, width int) []string {
	const marker, sep = "⌁ ", " · "
	indent, sepW := ansi.StringWidth(marker), ansi.StringWidth(sep)
	avail := max(width-indent, 1)
	var out []string
	cur, used := a.st.faint.Render(marker), 0
	for _, l := range links {
		text := ansi.Truncate(l.Text, avail, "…")
		w := ansi.StringWidth(text)
		item := a.st.link.Hyperlink(l.URL).Render(text)
		switch {
		case used == 0:
			cur += item
			used = w
		case used+sepW+w <= avail:
			cur += a.st.faint.Render(sep) + item
			used += sepW + w
		default:
			out = append(out, cur)
			cur, used = strings.Repeat(" ", indent)+item, w
		}
	}
	return append(out, cur)
}

// drawItem dispatches to the renderers (with caching). List rows are
// compact inbox rows; full renders are for the reading pane.
func (a *App) drawItem(it item, width int, sel bool, full bool) string {
	key := fmt.Sprintf("%s|%d|%t|%t|%t", it.key(), width, sel, full, sel && a.inactiveSel)
	switch v := it.(type) {
	case twtItem:
		key += fmt.Sprintf("|%t|%t|%t", v.t.Read, v.t.Marked, a.raw[v.t.ID])
	case convItem: // unread counts change as twts are read
		key += fmt.Sprintf("|%d", v.c.Unread())
	case feedItem:
		key += fmt.Sprintf("|%d", v.f.Unread)
	}
	if s, ok := a.cache[key]; ok {
		return s
	}
	var s string
	switch v := it.(type) {
	case twtItem:
		if full {
			s = a.twtCard(v.t, width, sel, cardOpts{context: true, dim: v.dim})
		} else {
			s = a.twtRow(v.t, width, sel, v.dim)
		}
	case convItem:
		s = a.convRow(v.c, width, sel)
	case feedItem:
		s = a.feedRow(v.f, width, sel)
	case suggItem:
		s = a.suggRow(v.s, width, sel)
	case profileItem:
		if full {
			s = a.profileCard(v.f, width, sel)
		} else {
			s = a.profileRow(v.f, width, sel)
		}
	case dividerItem:
		label := " " + v.text + " "
		side := max((width-ansi.StringWidth(label))/2, 1)
		s = a.st.accent.Render(strings.Repeat("─", side)+label+strings.Repeat("─", max(width-side-ansi.StringWidth(label), 0))) + "\n"
	case archiveItem:
		l := a.st.muted.Render("⟲ load older twts from the feed's archive (") + a.st.key.Render(a.keys.Keys(ActOpen)) + a.st.muted.Render(")")
		s = a.compose(sel, "", 0, []string{l}, width) + "\n"
	case emptyItem:
		var lines []string
		lines = append(lines, "", a.st.muted.Render(v.text))
		if v.hint != "" {
			lines = append(lines, a.st.faint.Render(v.hint))
		}
		s = strings.Join(lines, "\n")
	}
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	a.cache[key] = s
	return s
}
