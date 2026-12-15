package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Inbox rows: the list shows compact summaries (who, when, a short preview);
// the full twt and its conversation open in the reading pane on the right.

func (a *App) rowAvatarW(width int) int {
	if a.avatarsOn() && width >= 36 {
		return avatarCols + 1
	}
	return 0
}

// snippet is the plain-text preview of a twt. Replies start with the
// conventional @-mention of whoever they answer, which the row header
// already shows ("re nick"), so their addressing is dropped, and so are
// quoted lines, which are someone else's words: the preview shows the
// twt's own, unless it holds nothing else.
func (a *App) snippet(t *store.Twt) string {
	toks := a.ix.Doc(t).Tokens
	if t.Subject != "" {
		if i := twtxt.LeadingAddressing(toks); i < len(toks) {
			toks = toks[i:]
		}
	}
	own := make([]twtxt.Token, 0, len(toks))
	for _, tk := range toks {
		if !tk.Quote {
			own = append(own, tk)
		}
	}
	s := twtxt.PlainText(own, a.ix.NickFor)
	if s == "" {
		s = twtxt.PlainText(toks, a.ix.NickFor)
	}
	if s == "" {
		s = "(empty twt)"
	}
	return s
}

// previewLines wraps text into at most n lines of width, ending with "…"
// when it had to cut.
func previewLines(text string, width, n int) []string {
	lines := strings.Split(ansi.Wrap(text, width, ""), "\n")
	if len(lines) <= n {
		return lines
	}
	lines = lines[:n]
	last := strings.TrimRight(lines[n-1], " ")
	if ansi.StringWidth(last) >= width {
		last = ansi.Truncate(last, width-1, "")
	}
	lines[n-1] = last + "…"
	return lines
}

// replyTo names who a reply answers: whom it addresses, else the author of
// the twt its subject names.
func (a *App) replyTo(t *store.Twt) string {
	if t.Subject == "" || t.Subject == t.Hash {
		return ""
	}
	// A reply in conversation carries the conversation's subject whoever it
	// answers: the person it addresses says more.
	if m, ok := a.ix.Addressee(t); ok {
		return a.st.faint.Render("re ") + a.inlineName(a.ix.NickFor(m), m.URL, a.st.author(m.URL).Bold(false))
	}
	p := a.ix.Parent(t)
	if p == nil {
		// The parent isn't in any known feed. Replies conventionally
		// mention whom they answer, so name that person instead of
		// showing a meaningless hash.
		if ms := a.ix.Doc(t).Mentions; len(ms) > 0 {
			m := ms[0]
			return a.st.faint.Render("re ") + a.inlineName(a.ix.NickFor(m), m.URL, a.st.author(m.URL).Bold(false))
		}
		return a.st.faint.Render("re …")
	}
	nick := p.Nick
	if f := a.ix.Feed(p); f != nil {
		nick = f.DisplayNick()
	}
	return a.st.faint.Render("re ") + a.inlineName(nick, p.FeedURL, a.st.author(p.FeedURL).Bold(false))
}

// twtRow renders a twt as an inbox row.
func (a *App) twtRow(t *store.Twt, width int, sel, dim bool) string {
	st := a.st
	f := a.ix.Feed(t)
	avW := a.rowAvatarW(width)
	cw := max(width-gutterW-avW-1, 10)

	nick := t.Nick
	if f != nil {
		nick = f.DisplayNick()
	}
	ns := st.author(t.FeedURL)
	if t.Read {
		ns = ns.Bold(false)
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
	if a.ix.IsOwn(t) && a.svc.Held(t.Hash) {
		right = append(right, st.accent.Render("◷")) // not published yet
	}
	right = append(right, st.faint.Render(a.timeLabel(t.Created)))
	if !t.Read {
		right = append(right, st.unread.Render("●"))
	}
	rs := strings.Join(right, " ")
	var suffix []string
	if re := a.replyTo(t); re != "" {
		suffix = append(suffix, re)
	}
	if !t.Present && !t.Archived {
		suffix = append(suffix, st.warn.Render("deleted"))
	}
	left := a.nameHeader(nick, t.FeedURL, ns, strings.Join(suffix, " "), cw-ansi.StringWidth(rs)-1)
	lines := []string{headerLine(left, rs, cw)}

	textStyle := st.text
	switch {
	case dim:
		textStyle = st.faint
	case t.Read:
		textStyle = st.muted
	}
	for _, l := range previewLines(a.snippet(t), cw, a.cfg.UI.PreviewLines) {
		lines = append(lines, textStyle.Render(l))
	}
	var av string
	if avW > 0 {
		av = a.avatar(t.FeedURL, f, avatarCols, avatarRows)
	}
	return a.compose(sel, av, avW, lines, width) + "\n"
}

// convRow renders a conversation as an inbox row: who started it, how many
// joined, its first line and the latest reply.
func (a *App) convRow(c *core.Conversation, width int, sel bool) string {
	st := a.st
	avW := a.rowAvatarW(width)
	cw := max(width-gutterW-avW-1, 10)
	head := c.RootTwt
	if head == nil {
		head = c.Latest
	}
	f := a.ix.Feed(head)
	nick := head.Nick
	if f != nil {
		nick = f.DisplayNick()
	}
	ns := st.author(head.FeedURL)
	unread := c.Unread()
	if unread == 0 {
		ns = ns.Bold(false)
	}
	var right []string
	if unread > 0 {
		right = append(right, st.unread.Render(fmt.Sprintf("%d new", unread)))
	}
	right = append(right, st.faint.Render(a.timeLabel(c.Latest.Created)))
	rs := strings.Join(right, " ")
	others := ""
	if n := len(c.Participants) - 1; n > 0 {
		others = st.faint.Render(fmt.Sprintf("+%d", n))
	}
	left := a.nameHeader(nick, head.FeedURL, ns, others, cw-ansi.StringWidth(rs)-1)
	lines := []string{headerLine(left, rs, cw)}

	textStyle := st.text
	if unread == 0 {
		textStyle = st.muted
	}
	if c.RootTwt == nil {
		lines = append(lines, st.faint.Render(ansi.Truncate("(start of conversation not in your feeds)", cw, "…")))
	} else {
		lines = append(lines, textStyle.Render(previewLines(a.snippet(c.RootTwt), cw, 1)[0]))
	}
	if replies := a.ix.ReplyCount(c.Root); c.Latest != c.RootTwt && (replies > 0 || c.RootTwt == nil) {
		ln := c.Latest.Nick
		if lf := a.ix.Feed(c.Latest); lf != nil {
			ln = lf.DisplayNick()
		}
		latest := st.faint.Render("↳ ") + a.inlineName(ln, c.Latest.FeedURL, st.author(c.Latest.FeedURL).Bold(false)) + st.faint.Render(": "+a.snippet(c.Latest))
		count := st.muted.Render(fmt.Sprintf("↲ %d", replies))
		lines = append(lines, headerLine(latest, count, cw))
	}
	var av string
	if avW > 0 {
		av = a.avatar(head.FeedURL, f, avatarCols, avatarRows)
	}
	return a.compose(sel, av, avW, lines, width) + "\n"
}

// feedRow renders a followed feed and its health in two lines.
func (a *App) feedRow(f *store.Feed, width int, sel bool) string {
	st := a.st
	avW := a.rowAvatarW(width)
	cw := max(width-gutterW-avW-1, 10)
	var status string
	switch {
	case f.Error != "":
		status = st.err.Render("✗")
	case f.LastOK.IsZero():
		status = st.faint.Render("…")
	default:
		status = st.success.Render("✓")
	}
	var right []string
	if f.Unread > 0 {
		right = append(right, st.unread.Render(fmt.Sprintf("%d new", f.Unread)))
	}
	right = append(right, status)
	left := st.author(f.URL).Render(f.DisplayNick()) + " " + st.faint.Render(feedLabel(f.URL))
	lines := []string{headerLine(left, strings.Join(right, " "), cw)}
	var second string
	switch {
	case f.NickChange != "":
		second = st.warn.Render(fmt.Sprintf("⚠ now calls themselves %q · ⏎ to review", f.NickChange))
	case f.PendingRedirect != "":
		second = st.warn.Render("⚠ moved permanently · ⏎ to review")
	case f.CertChange != "":
		second = st.warn.Render("⚠ certificate changed · ⏎ to review")
	case f.Error != "":
		second = st.err.Render("✗ " + f.Error)
	case f.Meta.Description() != "":
		second = st.muted.Render(strings.ReplaceAll(f.Meta.Description(), " ", " "))
	default:
		facts := fmt.Sprintf("%d %s", f.TwtCount, plural(f.TwtCount, "twt", "twts"))
		if !f.LastTwt.IsZero() {
			facts += " · last " + relTime(f.LastTwt, a.now)
		}
		second = st.muted.Render(facts)
	}
	lines = append(lines, ansi.Truncate(second, cw, "…"))
	var av string
	if avW > 0 {
		av = a.avatar(f.URL, f, avatarCols, avatarRows)
	}
	return a.compose(sel, av, avW, lines, width) + "\n"
}

// suggestedWhy says why a feed is suggested: "followed by ann, bob",
// "on example.com", or both.
func (a *App) suggestedWhy(sg *core.Suggestion) string {
	var why []string
	if len(sg.FollowedBy) > 0 {
		why = append(why, "followed by "+strings.Join(sg.FollowedBy, ", "))
	}
	if sg.Local {
		why = append(why, "on "+a.ix.LocalHost)
	}
	return strings.Join(why, " · ")
}

// suggRow renders a follow suggestion in two lines.
func (a *App) suggRow(sg *core.Suggestion, width int, sel bool) string {
	st := a.st
	avW := a.rowAvatarW(width)
	cw := max(width-gutterW-avW-1, 10)
	n := len(sg.FollowedBy)
	left := st.author(sg.URL).Render(sg.Nick) + " " + st.faint.Render(feedLabel(sg.URL))
	right := fmt.Sprintf("%d %s", n, plural(n, "follow", "follows"))
	if n == 0 && sg.Local {
		right = "local"
	}
	lines := []string{headerLine(left, st.muted.Render(right), cw)}
	second := a.suggestedWhy(sg)
	if sg.Feed != nil && sg.Feed.Meta.Description() != "" {
		second = strings.ReplaceAll(sg.Feed.Meta.Description(), " ", " ")
	}
	lines = append(lines, st.muted.Render(ansi.Truncate(second, cw, "…")))
	var av string
	if avW > 0 {
		av = a.avatar(sg.URL, sg.Feed, avatarCols, avatarRows)
	}
	return a.compose(sel, av, avW, lines, width) + "\n"
}

// profileRow is the compact header of a feed's twt list; selecting it shows
// the full profile in the reading pane.
func (a *App) profileRow(f *store.Feed, width int, sel bool) string {
	st := a.st
	avW := a.rowAvatarW(width)
	cw := max(width-gutterW-avW-1, 10)
	var badge string
	switch f.Kind {
	case store.KindOwn:
		badge = st.badge.Render("you")
	case store.KindFollow:
		badge = st.success.Render("following")
	default:
		badge = st.faint.Render("not followed")
	}
	lines := []string{
		headerLine(st.author(f.URL).Render(f.DisplayNick()), badge, cw),
		st.faint.Render(ansi.Truncate(feedLabel(f.URL)+" · profile", cw, "…")),
	}
	var av string
	if avW > 0 {
		av = a.avatar(f.URL, f, avatarCols, avatarRows)
	}
	return a.compose(sel, av, avW, lines, width) + "\n" + st.faint.Render(strings.Repeat("─", width)) + "\n"
}
