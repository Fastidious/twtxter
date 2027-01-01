package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"

	"git.mills.io/fastidious/twtxter/emoji"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// The composer has a fixed shape so it never jumps while you type: the text
// area scrolls internally, and @-mention and :emoji suggestions borrow the
// preview's slot. ctrl+o switches between this size and most of the window.
const (
	composerWidth       = 84
	composerTextRows    = 8
	composerPreviewRows = 4
	composerMaxWidth    = 120 // maximized: longer lines are hard to read
)

type composeMode int

const (
	composeNew composeMode = iota
	composeReply
	composeBranch
	composeEdit
)

type composer struct {
	mode    composeMode
	to      *store.Twt
	ta      textarea.Model
	width   int
	slot    int // rows of the preview and the suggestions
	textY   int // the row of the box where the text starts, as last drawn
	sp      spelling
	sugg    []mentionCand
	emo     []emoji.Match // emoji for the :shortcode being typed
	emoQ    string        // the shortcode emo was found for
	suggSel int
	suggTop int    // the first emoji shown: the slot scrolls through them
	hushed  string // the word whose suggestions esc dismissed
	confirm bool   // edit: waiting for the orphan confirmation
	unsent  bool   // the pod didn't get it (see App.send)
	replace bool   // unsent: waiting to hear if it may replace the draft there is

	// prefix is the subject of a reply or an edit — "(#hash)" — kept out
	// of the text box and put back when sending (see twtxt.JoinEdit). The
	// box shows the mentions, so a reply can start "@nick, …".
	prefix string
	// start is what a reply's box started with, trimmed: the mention of
	// whom it answers and any quote of the twt (see openReply). A reply
	// that is still only that is empty.
	start string
	// mentions maps the short "@nick" forms shown in the box to feed URLs,
	// so they expand to "@<nick url>" on send even when nicks are ambiguous.
	mentions map[string]string
}

type mentionCand struct {
	nick, url string
}

type editorMsg struct {
	text string
	err  error
}

// newTwtText is what a new twt starts with: the draft, mentioning the
// profile selected in the list or its preview (unless it's yours or the
// draft already mentions it).
func (a *App) newTwtText() string {
	if a.focus != paneList && !a.previewFocused() {
		return a.draft
	}
	f := a.listProfile()
	if f == nil || f.Kind == store.KindOwn || strings.Contains(a.draft, " "+f.URL+">") {
		return a.draft
	}
	return "@<" + f.DisplayNick() + " " + f.URL + "> " + a.draft
}

// openComposer opens the composer with body in the text box. prefix (the
// reply addressing, or an edit's subject) is hidden and prepended on send.
func (a *App) openComposer(mode composeMode, to *store.Twt, body, prefix string) tea.Cmd {
	c := &composer{mode: mode, to: to, prefix: prefix, mentions: map[string]string{}}
	text := c.shortenMentions(body)
	if mode == composeReply || mode == composeBranch {
		c.start = strings.TrimSpace(text)
	}
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.SetVirtualCursor(true)
	ta.KeyMap.LineEnd = key.NewBinding(key.WithKeys("end"))
	ta.KeyMap.LinePrevious = key.NewBinding(key.WithKeys("up"))
	ta.KeyMap.LineNext = key.NewBinding(key.WithKeys("down"))
	ta.SetStyles(a.st.textareaStyles(a.dark))
	ta.Placeholder = "What's on your mind? (Markdown works: **bold**, _italic_, `code`, [links](https://…))"
	if mode == composeReply || mode == composeBranch {
		ta.Placeholder = "Write your reply…"
	}
	c.ta = ta
	c.layout(a)
	c.ta.SetValue(text)
	c.ta.MoveToEnd()
	c.ta.Focus()
	c.sp = newSpelling(a, to)
	a.overlays = append(a.overlays, c)
	return a.loadSpeller()
}

// layout sizes the box for the window: the usual size, or when maximized
// most of the window, a third of the added rows going to the preview.
func (c *composer) layout(a *App) {
	width, rows, slot := composerWidth, composerTextRows, composerPreviewRows
	if a.composerMax {
		// Around the text and the preview: the border, the title, the rule
		// and the footer, and what a reply or an edit says above the text.
		around := 7
		switch c.mode {
		case composeReply, composeBranch:
			around += 2
		case composeEdit:
			around += 3
		}
		extra := max(a.height-3-around-rows-slot, 0)
		width, rows, slot = composerMaxWidth, rows+extra-extra/3, slot+extra/3
	}
	c.width, c.slot = min(width, a.width-6), slot
	c.ta.SetWidth(c.width - 4)
	c.reveal(rows)
}

// reveal makes the text box rows high and scrolls it to the cursor.
func (c *composer) reveal(rows int) {
	_ = c.ta.View() // wraps the text anew, which the scrolling goes by
	c.ta.SetHeight(rows)
}

// resize lays the box out again once it's open.
func (c *composer) resize(a *App) {
	c.layout(a)
	c.updateSuggestions(a)
}

// openReply opens the composer for a reply to t, in its conversation or
// (branch) nested under it. The box starts with the mention of t's author,
// so the reply reads on from it ("@nick, that looks great!") or below it,
// and, in conversation, with a quote of t on the next lines (see
// core.ReplyQuote); the subject is hidden and put back on send. A branch
// nests under t in every client, so it needs no quote.
func (a *App) openReply(t *store.Twt, branch bool) tea.Cmd {
	subject, mention := twtxt.SplitEdit(core.ReplyText(a.ix, t, branch))
	mode, quote := composeReply, core.ReplyQuote(a.ix, t)
	if branch {
		mode, quote = composeBranch, ""
	}
	body := strings.TrimRight(mention, " ")
	if quote != "" && body != "" {
		body += "\n" + quote
	} else if quote != "" {
		body = quote
	}
	return a.openComposer(mode, t, body, subject)
}

// untouched reports whether a reply's box still holds only what it started
// with: there's nothing of the reply in it yet.
func (c *composer) untouched() bool {
	return c.start != "" && strings.TrimSpace(c.ta.Value()) == c.start
}

var (
	shortNickRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	fullMention = regexp.MustCompile(`@<([^\s<>]+)\s+([^\s<>]+)>`)
)

// shortenMentions shows "@<nick url>" as "@nick" (remembering the URL).
func (c *composer) shortenMentions(text string) string {
	return fullMention.ReplaceAllStringFunc(text, func(m string) string {
		sub := fullMention.FindStringSubmatch(m)
		nick, u := sub[1], sub[2]
		if !shortNickRe.MatchString(nick) {
			return m
		}
		if prev, ok := c.mentions[strings.ToLower(nick)]; ok && prev != u {
			return m // two feeds share this nick: keep it explicit
		}
		c.mentions[strings.ToLower(nick)] = u
		return "@" + nick
	})
}

var plainMentionRe = regexp.MustCompile(`(^|[\s(])@([A-Za-z0-9_][A-Za-z0-9_.-]*)\b([^@<]|$)`)

// expandMentions turns @nick into @<nick url>: first for nicks the
// composer knows (picked from autocomplete or shortened), then for nicks you
// follow.
func (a *App) expandMentions(text string, picked map[string]string) string {
	known := map[string]string{}
	for _, f := range a.ix.Feeds {
		if f.Kind == store.KindFollow || f.Kind == store.KindOwn {
			if len(a.ix.SameNick(f.DisplayNick(), f.URL)) > 0 {
				continue // ambiguous: only expand when picked from autocomplete
			}
			known[strings.ToLower(f.DisplayNick())] = f.URL
		}
	}
	for n, u := range picked {
		known[n] = u
	}
	return plainMentionRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := plainMentionRe.FindStringSubmatch(m)
		u, ok := known[strings.ToLower(sub[2])]
		if !ok {
			return m
		}
		return sub[1] + "@<" + sub[2] + " " + u + ">" + sub[3]
	})
}

// currentWord returns the text between the last space and the cursor.
func (c *composer) currentWord() string {
	lines := strings.Split(c.ta.Value(), "\n")
	row := c.ta.Line()
	if row >= len(lines) {
		return ""
	}
	r := []rune(lines[row])
	col := min(c.ta.Column(), len(r))
	start := col
	for start > 0 && r[start-1] != ' ' && r[start-1] != '\t' {
		start--
	}
	return string(r[start:col])
}

// emojiQuery returns the shortcode being typed at the end of word w: two or
// more of a-z, 0-9, "_", "+" and "-" after a ":" that starts the word or
// follows something other than a letter or digit, as in ":gri" or "(:+1".
// "re:", "12:30", ":)" and ":D" are not.
func emojiQuery(w string) (string, bool) {
	i := strings.LastIndexByte(w, ':')
	if i < 0 || len(w)-i-1 < 2 {
		return "", false
	}
	if prev, _ := utf8.DecodeLastRuneInString(w[:i]); i > 0 && (unicode.IsLetter(prev) || unicode.IsDigit(prev)) {
		return "", false
	}
	q := w[i+1:]
	for _, r := range q {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '+' || r == '-') {
			return "", false
		}
	}
	return q, true
}

// suggCount is how many suggestions there are to pick from.
func (c *composer) suggCount() int { return len(c.sugg) + len(c.emo) }

// scrollToSel scrolls the emoji suggestions, which can outnumber the rows
// of the slot, to show the selected one.
func (c *composer) scrollToSel() {
	c.suggTop = max(min(c.suggTop, c.suggSel, max(len(c.emo)-c.slot, 0)), c.suggSel-c.slot+1)
}

func (c *composer) updateSuggestions(a *App) {
	c.sugg, c.emo = nil, nil
	w := c.currentWord()
	if c.hushed != "" && w == c.hushed {
		return
	}
	c.hushed = ""
	if q, ok := emojiQuery(w); ok {
		if q != c.emoQ {
			c.emoQ, c.suggSel, c.suggTop = q, 0, 0
		}
		c.emo = emoji.Search(q)
		c.suggSel = min(c.suggSel, max(len(c.emo)-1, 0))
		c.scrollToSel()
		return
	}
	c.emoQ = ""
	if !strings.HasPrefix(w, "@") || strings.ContainsAny(w, "<>") {
		return
	}
	q := strings.TrimPrefix(w, "@")
	var cands []mentionCand
	for _, f := range a.ix.Feeds {
		if (f.Kind == store.KindFollow || f.Kind == store.KindPeek && f.MetaNick != "") && a.ix.IsMain(f) {
			cands = append(cands, mentionCand{f.DisplayNick(), f.URL})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].nick != cands[j].nick {
			return cands[i].nick < cands[j].nick
		}
		return store.AddressLess(cands[i].url, cands[j].url)
	})
	if q != "" {
		names := make([]string, len(cands))
		for i, cd := range cands {
			names[i] = cd.nick + " " + feedLabel(cd.url)
		}
		var out []mentionCand
		for _, m := range fuzzy.Find(q, names) {
			out = append(out, cands[m.Index])
		}
		cands = out
	}
	if len(cands) > c.slot {
		cands = cands[:c.slot]
	}
	c.sugg = cands
	c.suggSel = min(c.suggSel, max(len(cands)-1, 0))
}

// acceptSuggestion puts the selected suggestion in place of what it
// completes: a mention for "@prefix", an emoji for ":shortcode".
func (c *composer) acceptSuggestion() {
	if len(c.emo) > 0 {
		e := c.emo[c.suggSel]
		c.replaceBeforeCursor(utf8.RuneCountInString(c.emoQ)+1, e.Char)
		c.emo, c.emoQ = nil, ""
		return
	}
	cand := c.sugg[c.suggSel]
	ins := "@<" + cand.nick + " " + cand.url + "> "
	if shortNickRe.MatchString(cand.nick) {
		if prev, ok := c.mentions[strings.ToLower(cand.nick)]; !ok || prev == cand.url {
			c.mentions[strings.ToLower(cand.nick)] = cand.url
			ins = "@" + cand.nick + " "
		}
	}
	c.replaceBeforeCursor(utf8.RuneCountInString(c.currentWord()), ins)
	c.sugg = nil
}

// replaceBeforeCursor replaces the n characters before the cursor with ins
// and leaves the cursor after it.
func (c *composer) replaceBeforeCursor(n int, ins string) {
	lines := strings.Split(c.ta.Value(), "\n")
	row := c.ta.Line()
	r := []rune(lines[row])
	col := min(c.ta.Column(), len(r))
	n = min(n, col)
	lines[row] = string(r[:col-n]) + ins + string(r[col:])
	c.ta.SetValue(strings.Join(lines, "\n"))
	c.moveTo(row, col-n+utf8.RuneCountInString(ins))
}

// moveTo puts the cursor at a character of a line, and in view.
func (c *composer) moveTo(row, col int) {
	// CursorDown steps through the rows of a wrapped line first, so step
	// until the line is reached.
	c.ta.MoveToBegin()
	for c.ta.Line() < row {
		l, cl := c.ta.Line(), c.ta.Column()
		c.ta.CursorDown()
		if c.ta.Line() == l && c.ta.Column() == cl {
			break
		}
	}
	c.ta.SetCursorColumn(col)
	c.reveal(c.ta.Height())
}

func (c *composer) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	switch m := msg.(type) {
	case editorMsg:
		if m.err != nil {
			return false, a.toast(toastErr, "Editor: "+m.err.Error())
		}
		c.ta.SetValue(strings.TrimRight(m.text, "\n"))
		c.ta.MoveToEnd()
		c.sp.menu, c.sp.typing = nil, false
		return false, nil
	case spellIdleMsg:
		if m.c == c && m.seq == c.sp.seq {
			c.sp.typing = false
		}
		return false, nil
	case tea.KeyPressMsg:
		if c.confirm {
			switch m.String() {
			case "y", "enter":
				return true, c.submit(a, true)
			default:
				c.confirm = false
				return false, nil
			}
		}
		if c.replace {
			c.replace = false
			if m.String() != "y" {
				return false, nil
			}
			a.draft = c.draftText(a)
			return true, nil
		}
		if c.sp.menu != nil {
			if done, cmd := c.updateMenu(a, m.String()); done {
				return false, cmd
			}
		}
		if n := c.suggCount(); n > 0 {
			switch m.String() {
			case "up":
				c.suggSel = (c.suggSel - 1 + n) % n
				c.scrollToSel()
				return false, nil
			case "down":
				c.suggSel = (c.suggSel + 1) % n
				c.scrollToSel()
				return false, nil
			case "tab", "enter":
				c.acceptSuggestion()
				return false, nil
			case "esc":
				c.sugg, c.emo, c.emoQ = nil, nil, ""
				c.hushed = c.currentWord()
				return false, nil
			}
		}
		switch m.String() {
		case "esc":
			switch {
			case c.unsent && c.mode != composeEdit:
				// The draft there is now is of another twt.
				text := c.draftText(a)
				if text == "" {
					return true, nil
				}
				if a.draft != "" && a.draft != text {
					c.replace = true
					return false, nil
				}
				a.draft = text
			case c.mode == composeNew:
				a.draft = c.draftText(a)
			}
			return true, nil
		case "ctrl+s", "ctrl+enter", "alt+enter":
			if c.untouched() {
				if strings.Contains("\n"+c.start, "\n>") {
					return false, a.toast(toastInfo, "Write your reply below the quote")
				}
				return false, a.toast(toastInfo, "Nothing to post")
			}
			if c.mode == composeEdit && a.ix.ReplyCount(c.to.Hash) > 0 {
				c.confirm = true
				return false, nil
			}
			return true, c.submit(a, false)
		case "ctrl+e":
			return false, c.editor()
		case "ctrl+o":
			a.composerMax = !a.composerMax
			c.resize(a)
			return false, nil
		case "ctrl+l", "f7":
			return false, c.nextTypo(a)
		}
	}
	var cmd tea.Cmd
	before := c.ta.Value()
	c.ta, cmd = c.ta.Update(msg)
	if k, ok := msg.(tea.KeyPressMsg); ok && k.Text == ":" {
		c.closeShortcode()
	}
	c.updateSuggestions(a)
	if c.ta.Value() != before {
		c.sp.menu, c.sp.typing = nil, true
		c.sp.seq++
		idle := spellIdleMsg{c, c.sp.seq}
		cmd = tea.Batch(cmd, tea.Tick(spellIdle, func(time.Time) tea.Msg { return idle }))
	} else if _, ok := msg.(tea.KeyPressMsg); ok {
		c.sp.typing = false
	}
	return false, cmd
}

// closeShortcode turns a shortcode just closed with a typed ":" into its
// emoji: ":tada:" becomes 🎉. It takes a shortcode that would open the
// suggestions and that names an emoji, so "re:x:", "12:30:" and ":nope:"
// stay as they are.
func (c *composer) closeShortcode() {
	w, ok := strings.CutSuffix(c.currentWord(), ":")
	if !ok {
		return
	}
	q, ok := emojiQuery(w)
	if !ok {
		return
	}
	if e, ok := emoji.Lookup(q); ok {
		c.replaceBeforeCursor(utf8.RuneCountInString(q)+2, e.Char)
	}
}

func (c *composer) editor() tea.Cmd {
	ed := os.Getenv("VISUAL")
	if ed == "" {
		ed = os.Getenv("EDITOR")
	}
	if ed == "" {
		ed = "vi"
	}
	f, err := os.CreateTemp("", "twtxter-*.md")
	if err != nil {
		return func() tea.Msg { return editorMsg{err: err} }
	}
	f.WriteString(c.ta.Value())
	f.Close()
	path := f.Name()
	parts := strings.Fields(ed)
	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		defer os.Remove(path)
		if err != nil {
			return editorMsg{err: err}
		}
		b, err := os.ReadFile(path)
		return editorMsg{text: string(b), err: err}
	})
}

// finalText is the twt the box makes: the box shows all of it but the
// subject, a reply's mentions included.
func (c *composer) finalText(a *App) string {
	text := a.expandMentions(c.ta.Value(), c.mentions)
	return twtxt.SanitizeText(twtxt.JoinEdit(c.prefix, text))
}

// draftText is what's kept as a draft, or nothing when the box is empty.
// Mentions are in full, since this composer's nick-to-URL mapping is gone
// when the draft is reopened. A reply comes with what it answers: sent as
// a new twt, it's the reply.
func (c *composer) draftText(a *App) string {
	switch {
	case c.mode == composeNew:
		return a.expandMentions(c.ta.Value(), c.mentions)
	case strings.TrimSpace(c.ta.Value()) == "", c.untouched():
		return ""
	}
	return c.finalText(a)
}

func (c *composer) submit(a *App, confirmed bool) tea.Cmd {
	text := c.finalText(a)
	if strings.TrimSpace(c.ta.Value()) == "" {
		return a.toast(toastInfo, "Nothing to post")
	}
	svc := a.svc
	switch c.mode {
	case composeEdit:
		hash := c.to.Hash
		return a.send(c, func(ctx context.Context) (core.Change, error) { return svc.Edit(ctx, hash, text, true) })
	default:
		if c.mode == composeNew && !c.unsent {
			a.draft = "" // it's what this twt started as
		}
		return a.send(c, func(ctx context.Context) (core.Change, error) { return svc.Post(ctx, text) })
	}
}

func (c *composer) View(a *App) string {
	st := a.st
	w := c.width
	inner := w - 4
	var title string
	var parts []string
	switch c.mode {
	case composeNew:
		title = "New twt"
	case composeReply, composeBranch, composeEdit:
		nick := c.to.Nick
		if f := a.ix.Feed(c.to); f != nil {
			nick = f.DisplayNick()
		}
		switch c.mode {
		case composeReply:
			title = "Reply in conversation"
		case composeBranch:
			title = "Branch reply to " + nick
		case composeEdit:
			title = "Edit twt"
		}
		ctx := a.snippet(c.to)
		who := a.nameHeader(nick, c.to.FeedURL, st.author(c.to.FeedURL), "", inner/2)
		q := st.faint.Render("▎ ") + who + st.faint.Render(" · "+ansi.Truncate(ctx, max(inner-ansi.StringWidth(who)-6, 8), "…"))
		parts = append(parts, q)
		if c.mode == composeEdit {
			if n := a.ix.ReplyCount(c.to.Hash); n > 0 {
				parts = append(parts, st.warn.Render(fmt.Sprintf("⚠ Editing changes this twt's hash: %d %s will be orphaned.", n, plural(n, "reply", "replies"))))
			} else if a.svc.Held(c.to.Hash) {
				parts = append(parts, st.faint.Render("Not published yet: nobody has seen it, so you can change it freely."))
			} else {
				parts = append(parts, st.faint.Render("Editing changes the twt's hash; the original timestamp is kept."))
			}
		}
		parts = append(parts, "")
	}
	// Above the text: the border, the title and a blank row, and parts,
	// which wrap in a narrow window.
	c.textY = 3
	for _, p := range parts {
		c.textY += lipgloss.Height(ansi.Wrap(p, inner, ""))
	}
	parts = append(parts, c.boxView(a))

	// A fixed-height slot below the text area shows either the @-mention or
	// :emoji suggestions or the live preview, so the box never changes size.
	text := c.finalText(a)
	var slot []string
	switch {
	case len(c.emo) > 0:
		rule := strings.Repeat("┄", inner)
		if n := len(c.emo); n > c.slot {
			pos := fmt.Sprintf(" %d/%d", c.suggSel+1, n)
			rule = strings.Repeat("┄", max(inner-ansi.StringWidth(pos), 0)) + pos
		}
		parts = append(parts, st.faint.Render(rule))
		for i := c.suggTop; i < min(c.suggTop+c.slot, len(c.emo)); i++ {
			e := c.emo[i]
			pad := strings.Repeat(" ", max(3-ansi.StringWidth(e.Char), 1))
			code, mark := st.muted.Render(":"+e.Code+":"), "  "
			if i == c.suggSel {
				code, mark = st.text.Bold(true).Render(":"+e.Code+":"), st.accent.Render("› ")
			}
			slot = append(slot, ansi.Truncate(mark+e.Char+pad+code+" "+st.faint.Render(e.Name), inner, "…"))
		}
	case len(c.sugg) > 0:
		parts = append(parts, st.faint.Render(strings.Repeat("┄", inner)))
		for i, s := range c.sugg {
			if i == c.suggSel {
				slot = append(slot, st.accent.Render("› ")+st.author(s.url).Render("@"+s.nick)+" "+st.faint.Render(feedLabel(s.url)))
			} else {
				slot = append(slot, "  "+st.muted.Render("@"+s.nick)+" "+st.faint.Render(feedLabel(s.url)))
			}
		}
	case strings.TrimSpace(c.ta.Value()) != "":
		parts = append(parts, st.faint.Render(strings.Repeat("─", inner)))
		doc := twtxt.ParseText(text)
		lines := a.renderDoc(&doc, bodyOpts{width: inner - 2}).lines
		if len(lines) > c.slot {
			lines = append(lines[:c.slot-1], st.faint.Render("…"))
		}
		for _, l := range lines {
			slot = append(slot, "  "+l)
		}
	default:
		parts = append(parts, st.faint.Render(strings.Repeat("─", inner)))
		slot = append(slot, "  "+st.faint.Render("A preview of your twt appears here as you type."))
	}
	for len(slot) < c.slot {
		slot = append(slot, "")
	}
	parts = append(parts, slot...)

	// Footer: length and keys.
	plain := twtxt.PlainText(twtxt.ParseText(text).Tokens, a.ix.NickFor)
	n := len([]rune(plain))
	count := st.faint.Render(fmt.Sprintf("%d", n))
	if lim := a.cfg.UI.SoftLimit; lim > 0 {
		cs := st.faint
		switch {
		case n > lim:
			cs = st.err
		case n > lim*4/5:
			cs = st.warn
		}
		count = cs.Render(fmt.Sprintf("%d/%d", n, lim))
	}
	keys := "ctrl+s send · ctrl+e editor · esc close"
	if c.mode == composeNew {
		keys = "ctrl+s send · ctrl+e editor · esc keep draft"
	} else if c.unsent && c.mode != composeEdit {
		keys = "ctrl+s send again · ctrl+e editor · esc keep as a draft"
	}
	size := " · ctrl+o bigger"
	if a.composerMax {
		size = " · ctrl+o smaller"
	}
	hints := []string{size}
	if len(c.findTypos(a)) > 0 {
		hints = []string{" · ctrl+l spelling", size}
	}
	for _, h := range hints {
		if ansi.StringWidth(keys+h)+ansi.StringWidth(count)+1 <= inner {
			keys += h
		}
	}
	if c.sp.menu != nil {
		keys = "⏎ choose · ctrl+l next word · esc close"
	}
	if c.confirm {
		keys = st.warn.Render("Orphan the replies? y to save · any key to go back")
	}
	if c.replace {
		keys = st.warn.Render("Replace your other draft? y · any key to go back")
	}
	foot := headerLine(st.faint.Render(keys), count, inner)
	if a.namesAccount() {
		title += " · " + a.who()
	}
	title = ansi.Truncate(title, inner, "…")
	return a.modal(title, strings.Join(parts, "\n"), foot, w)
}

func (c *composer) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/4, 1)
}
