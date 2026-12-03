package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"

	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// The composer has a fixed shape so it never jumps while you type: the text
// area scrolls internally, and @-suggestions borrow the preview's slot.
const (
	composerTextRows    = 8
	composerPreviewRows = 4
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
	sugg    []mentionCand
	suggSel int
	confirm bool // edit: waiting for the orphan confirmation

	// prefix is the reply addressing — "(#hash) @<nick url> " — kept out of
	// the text box and prepended when sending.
	prefix string
	// quote is the quote of the twt replied to that the box started with
	// (see core.ReplyQuote): a reply that is still only that is empty.
	quote string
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
// reply addressing) is hidden and prepended on send.
func (a *App) openComposer(mode composeMode, to *store.Twt, body, prefix string) tea.Cmd {
	c := &composer{mode: mode, to: to, prefix: prefix, mentions: map[string]string{}}
	text := c.shortenMentions(body)
	if mode == composeReply {
		c.quote = strings.TrimSpace(text)
	}
	w := min(84, a.width-6)
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.SetWidth(w - 4)
	ta.SetHeight(composerTextRows)
	ta.SetVirtualCursor(true)
	ta.KeyMap.LineEnd = key.NewBinding(key.WithKeys("end"))
	ta.KeyMap.LinePrevious = key.NewBinding(key.WithKeys("up"))
	ta.KeyMap.LineNext = key.NewBinding(key.WithKeys("down"))
	ta.SetStyles(a.st.textareaStyles(a.dark))
	ta.Placeholder = "What's on your mind? (Markdown works: **bold**, _italic_, `code`, [links](https://…))"
	if mode == composeReply || mode == composeBranch {
		ta.Placeholder = "Write your reply…"
	}
	ta.SetValue(text)
	ta.MoveToEnd()
	ta.Focus()
	c.ta, c.width = ta, w
	a.overlays = append(a.overlays, c)
	return nil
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

func (c *composer) updateSuggestions(a *App) {
	c.sugg = nil
	w := c.currentWord()
	if !strings.HasPrefix(w, "@") || strings.ContainsAny(w, "<>") {
		return
	}
	q := strings.TrimPrefix(w, "@")
	var cands []mentionCand
	for _, f := range a.ix.Feeds {
		if f.Kind == store.KindFollow || f.Kind == store.KindPeek && f.MetaNick != "" {
			cands = append(cands, mentionCand{f.DisplayNick(), f.URL})
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].nick < cands[j].nick })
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
	if len(cands) > composerPreviewRows {
		cands = cands[:composerPreviewRows]
	}
	c.sugg = cands
	c.suggSel = min(c.suggSel, max(len(cands)-1, 0))
}

// acceptSuggestion replaces "@prefix" before the cursor with a mention.
func (c *composer) acceptSuggestion() {
	cand := c.sugg[c.suggSel]
	w := []rune(c.currentWord())
	lines := strings.Split(c.ta.Value(), "\n")
	row := c.ta.Line()
	r := []rune(lines[row])
	col := min(c.ta.Column(), len(r))
	ins := []rune("@<" + cand.nick + " " + cand.url + "> ")
	if shortNickRe.MatchString(cand.nick) {
		if prev, ok := c.mentions[strings.ToLower(cand.nick)]; !ok || prev == cand.url {
			c.mentions[strings.ToLower(cand.nick)] = cand.url
			ins = []rune("@" + cand.nick + " ")
		}
	}
	newLine := string(r[:col-len(w)]) + string(ins) + string(r[col:])
	lines[row] = newLine
	c.ta.SetValue(strings.Join(lines, "\n"))
	// Restore the cursor after the inserted mention.
	c.ta.MoveToBegin()
	for i := 0; i < row; i++ {
		c.ta.CursorDown()
	}
	c.ta.SetCursorColumn(col - len(w) + len(ins))
	c.sugg = nil
}

func (c *composer) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	switch m := msg.(type) {
	case editorMsg:
		if m.err != nil {
			return false, a.toast(toastErr, "Editor: "+m.err.Error())
		}
		c.ta.SetValue(strings.TrimRight(m.text, "\n"))
		c.ta.MoveToEnd()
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
		if len(c.sugg) > 0 {
			switch m.String() {
			case "up":
				c.suggSel = (c.suggSel - 1 + len(c.sugg)) % len(c.sugg)
				return false, nil
			case "down":
				c.suggSel = (c.suggSel + 1) % len(c.sugg)
				return false, nil
			case "tab", "enter":
				c.acceptSuggestion()
				return false, nil
			case "esc":
				c.sugg = nil
				return false, nil
			}
		}
		switch m.String() {
		case "esc":
			if c.mode == composeNew {
				// Keep mentions in full: the nick-to-URL mapping of this
				// composer is gone when the draft is reopened.
				a.draft = a.expandMentions(c.ta.Value(), c.mentions)
			}
			return true, nil
		case "ctrl+s", "ctrl+enter", "alt+enter":
			if c.quote != "" && strings.TrimSpace(c.ta.Value()) == c.quote {
				return false, a.toast(toastInfo, "Write your reply below the quote")
			}
			if c.mode == composeEdit && a.ix.ReplyCount(c.to.Hash) > 0 {
				c.confirm = true
				return false, nil
			}
			return true, c.submit(a, false)
		case "ctrl+e":
			return false, c.editor()
		}
	}
	var cmd tea.Cmd
	c.ta, cmd = c.ta.Update(msg)
	c.updateSuggestions(a)
	return false, cmd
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

func (c *composer) finalText(a *App) string {
	prefix, body := c.prefix, a.expandMentions(c.ta.Value(), c.mentions)
	// A quote only counts at the start of a line: right after the
	// addressing, it would be plain text.
	if prefix != "" && strings.HasPrefix(strings.TrimLeft(body, " "), ">") {
		prefix = strings.TrimRight(prefix, " ") + "\n"
	}
	return twtxt.SanitizeText(prefix + body)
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
		return a.runChange(func(ctx context.Context) (core.Change, error) { return svc.Edit(ctx, hash, text, true) })
	default:
		a.draft = ""
		return a.runChange(func(ctx context.Context) (core.Change, error) { return svc.Post(ctx, text) })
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
		ctx := twtxt.PlainText(a.ix.Doc(c.to).Tokens, a.ix.NickFor)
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
	parts = append(parts, c.ta.View())

	// A fixed-height slot below the text area shows either the @-mention
	// suggestions or the live preview, so the box never changes size.
	text := c.finalText(a)
	var slot []string
	switch {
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
		if len(lines) > composerPreviewRows {
			lines = append(lines[:composerPreviewRows-1], st.faint.Render("…"))
		}
		for _, l := range lines {
			slot = append(slot, "  "+l)
		}
	default:
		parts = append(parts, st.faint.Render(strings.Repeat("─", inner)))
		slot = append(slot, "  "+st.faint.Render("A preview of your twt appears here as you type."))
	}
	for len(slot) < composerPreviewRows {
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
	}
	if c.confirm {
		keys = st.warn.Render("Orphan the replies? y to save · any key to go back")
	}
	foot := headerLine(st.faint.Render(keys), count, inner)
	return a.modal(title, strings.Join(parts, "\n"), foot, w)
}

func (c *composer) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/4, 1)
}
