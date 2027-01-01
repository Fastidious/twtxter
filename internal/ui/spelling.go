package ui

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/spell"
)

// Spell checking in the composer: misspelled words are underlined, and
// ctrl+l goes through them with a menu of what may have been meant.

// spellerMsg brings the dictionaries, read the first time a composer opens.
type spellerMsg struct {
	sp  *spell.Speller
	err error
}

// spellIdleMsg says nothing was typed for a moment since the key numbered
// seq: the word at the cursor may be finished.
type spellIdleMsg struct {
	c   *composer
	seq int
}

const spellIdle = 800 * time.Millisecond

func (a *App) loadSpeller() tea.Cmd {
	if !a.cfg.Spelling.Enabled || a.speller != nil || a.spellLoading {
		return nil
	}
	a.spellLoading = true
	dir, langs := a.paths.DictDir, a.cfg.Spelling.Languages
	return func() tea.Msg {
		sp, err := spell.Load(dir, langs)
		return spellerMsg{sp, err}
	}
}

func (a *App) onSpeller(msg spellerMsg) tea.Cmd {
	a.speller, a.spellLoading = msg.sp, false
	a.spellGen++
	if msg.err != nil {
		return a.toast(toastWarn, "Spell checking: "+msg.err.Error())
	}
	return nil
}

// typo is a misspelled word of a text: where it is in its line, in
// characters.
type typo struct {
	line, start, end int
	word             string
}

// notProse is what isn't checked in a line: code, markup, links, mentions,
// hashtags, :emoji:, file names and paths, options and variables.
var notProse = []*regexp.Regexp{
	regexp.MustCompile("`[^`]*`"),
	regexp.MustCompile(`<[^<>\s][^<>]*>`),
	regexp.MustCompile(`\]\([^()\s]*\)?`),
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+|\bmailto:\S+`),
	regexp.MustCompile(`\S*@\S+`),
	regexp.MustCompile(`#\S+`),
	regexp.MustCompile(`:[A-Za-z0-9_+-]+:`),
	regexp.MustCompile(`&#?\w+;`),
	regexp.MustCompile(`\$\w+`),
	regexp.MustCompile(`\S*[\p{L}\p{N}]\.[\p{L}\p{N}]\S*`),
	regexp.MustCompile(`(?:^|[\s("'])(?:~|\.{1,2})?/\S+`),
	regexp.MustCompile(`(?:^|\s)--?\p{L}\S*`),
}

var wordRe = regexp.MustCompile(`\p{L}[\p{L}\p{M}]*(?:['’-]\p{L}[\p{L}\p{M}]*)*`)

// findTypos returns the words of text that ok turns down. Quoted lines are
// someone else's words, and code isn't words.
func findTypos(text string, ok func(string) bool) []typo {
	var out []typo
	fence := false
	for n, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			fence = !fence
			continue
		}
		if fence || strings.HasPrefix(t, ">") {
			continue
		}
		prose := l
		for _, re := range notProse {
			prose = re.ReplaceAllStringFunc(prose, func(m string) string { return strings.Repeat(" ", len(m)) })
		}
		for _, at := range wordRe.FindAllStringIndex(prose, -1) {
			if inName(prose, at[0], at[1]) {
				continue
			}
			for _, p := range badParts(prose[at[0]:at[1]], ok) {
				start := utf8.RuneCountInString(l[:at[0]+p[0]])
				w := prose[at[0]+p[0] : at[0]+p[1]]
				out = append(out, typo{n, start, start + utf8.RuneCountInString(w), w})
			}
		}
	}
	return out
}

// inName reports whether the word at l[from:to] is part of something like
// "utf8", "3rd" or "snake_case". "_emphasis_" is a word.
func inName(l string, from, to int) bool {
	joins := func(r, beyond rune) bool {
		part := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
		return unicode.IsDigit(r) || r == '\\' || r == '_' && part(beyond)
	}
	r, n := utf8.DecodeLastRuneInString(l[:from])
	b, _ := utf8.DecodeLastRuneInString(l[:from-n])
	if joins(r, b) {
		return true
	}
	r, n = utf8.DecodeRuneInString(l[to:])
	b, _ = utf8.DecodeRuneInString(l[to+n:])
	return joins(r, b)
}

// badParts returns where the misspelled parts of a word are: all of it, or
// those of a word with hyphens.
func badParts(w string, ok func(string) bool) [][2]int {
	parts := strings.Split(w, "-")
	if len(parts) > 1 && ok(w) {
		return nil
	}
	var out [][2]int
	at := 0
	for i, p := range parts {
		// "pre-", "un-" and the like aren't words, and say little when wrong.
		prefix := i < len(parts)-1 && utf8.RuneCountInString(p) <= 3
		if !prefix && utf8.RuneCountInString(p) > 1 && !isAcronym(p) && !ok(p) {
			out = append(out, [2]int{at, at + len(p)})
		}
		at += len(p) + 1
	}
	return out
}

// isAcronym reports whether a word has capitals beyond its first letter, as
// in "HTTP", "URLs" and "GitHub".
func isAcronym(w string) bool {
	_, n := utf8.DecodeRuneInString(w)
	return strings.ContainsFunc(w[n:], unicode.IsUpper)
}

// boxRow is a row of the text box: the characters of a line it shows.
type boxRow struct{ line, start, end int }

// spelling is what the composer knows about its words.
type spelling struct {
	nicks   map[string]bool // whom you follow: right without an "@" too
	ignored map[string]bool // right in this twt
	menu    *spellMenu
	typing  bool // the word at the cursor isn't finished
	seq     int  // counts the changes, for spellIdleMsg

	// What was found last, and for which text.
	text    string
	gen     int
	typos   []typo
	rows    []boxRow
	rowText string
	rowW    int
}

// spellMenu is open on a misspelled word. Below the suggestions are "Add to
// dictionary" and "Ignore in this message".
type spellMenu struct {
	typo
	items []string
	sel   int
}

// spellSuggestions is how many words the menu suggests at most.
const spellSuggestions = 5

func newSpelling(a *App, to *store.Twt) spelling {
	s := spelling{nicks: map[string]bool{}, ignored: map[string]bool{}, gen: -1, rowW: -1}
	for _, f := range a.ix.Feeds {
		if f.Kind == store.KindFollow || f.Kind == store.KindOwn || to != nil && f.URL == to.FeedURL {
			s.nicks[strings.ToLower(f.DisplayNick())] = true
		}
	}
	return s
}

// findTypos returns the misspelled words of the box.
func (c *composer) findTypos(a *App) []typo {
	if a.speller == nil {
		return nil
	}
	text, gen := c.ta.Value(), a.spellGen+len(c.sp.ignored)
	if text != c.sp.text || gen != c.sp.gen {
		c.sp.text, c.sp.gen = text, gen
		c.sp.typos = findTypos(text, func(w string) bool {
			l := strings.ToLower(w)
			return c.sp.ignored[l] || c.sp.nicks[l] || a.speller.Check(w)
		})
	}
	return c.sp.typos
}

// boxRows works out which characters each row of the text box shows, all
// rows, in view or not. Another text box, with a line at a time, tells how
// this one wraps it.
func (c *composer) boxRows() []boxRow {
	text, w := c.ta.Value(), c.ta.Width()
	if text == c.sp.rowText && w == c.sp.rowW {
		return c.sp.rows
	}
	probe := textarea.New()
	probe.ShowLineNumbers = false
	probe.Prompt = ""
	probe.CharLimit = 0
	probe.MaxHeight = 0
	probe.SetWidth(w)
	var rows []boxRow
	for n, l := range strings.Split(text, "\n") {
		size := utf8.RuneCountInString(l)
		probe.SetValue(l)
		for col, row := 0, 0; ; row++ {
			probe.SetCursorColumn(col)
			li := probe.LineInfo()
			end := min(li.StartColumn+li.Width, size)
			if li.RowOffset != row || row >= li.Height-1 {
				rows = append(rows, boxRow{n, col, size})
				break
			}
			rows = append(rows, boxRow{n, col, end})
			col = end
		}
	}
	c.sp.rowText, c.sp.rowW, c.sp.rows = text, w, rows
	return rows
}

// span is part of a row of the text box, in cells.
type span struct{ row, from, to int }

// spans returns where the characters from start to end of a line are. A
// word longer than the box is on more than one row.
func (c *composer) spans(line, start, end int) []span {
	r := []rune(strings.Split(c.ta.Value(), "\n")[line])
	var out []span
	for i, row := range c.boxRows() {
		from, to := max(start, row.start), min(end, row.end)
		if row.line != line || from >= to {
			continue
		}
		x := ansi.StringWidth(string(r[row.start:from]))
		out = append(out, span{i, x, x + ansi.StringWidth(string(r[from:to]))})
	}
	return out
}

// boxView is the text box with the misspelled words underlined.
func (c *composer) boxView(a *App) string {
	view := c.ta.View()
	typos := c.findTypos(a)
	if len(typos) == 0 || c.ta.HasSelection() {
		return view
	}
	line, col := c.ta.Line(), c.ta.Column()
	cursor := c.spans(line, col, col+1)
	marks := map[int][]lipgloss.Range{}
	for _, t := range typos {
		style := a.st.err.Underline(true)
		if m := c.sp.menu; m != nil && m.typo == t {
			style = a.st.bold.Underline(true)
			if a.st.p.SurfaceSel != nil {
				style = style.Background(a.st.p.SurfaceSel)
			} else {
				style = style.Reverse(true)
			}
		} else if c.sp.typing && t.line == line && t.start <= col && col <= t.end {
			continue
		}
		for _, s := range c.spans(t.line, t.start, t.end) {
			// The cursor keeps its look.
			if len(cursor) == 1 && cursor[0].row == s.row && cursor[0].from >= s.from && cursor[0].from < s.to {
				if cursor[0].from > s.from {
					marks[s.row] = append(marks[s.row], lipgloss.NewRange(s.from, cursor[0].from, style))
				}
				s.from = cursor[0].to
			}
			if s.from < s.to {
				marks[s.row] = append(marks[s.row], lipgloss.NewRange(s.from, s.to, style))
			}
		}
	}
	lines := strings.Split(view, "\n")
	top := c.ta.ScrollYOffset()
	for row, rs := range marks {
		if i := row - top; i >= 0 && i < len(lines) {
			lines[i] = lipgloss.StyleRanges(lines[i], rs...)
		}
	}
	return strings.Join(lines, "\n")
}

// nextTypo opens the menu on the misspelled word at the cursor or the next
// one, and then on those after it.
func (c *composer) nextTypo(a *App) tea.Cmd {
	typos := c.findTypos(a)
	if len(typos) == 0 {
		c.sp.menu = nil
		switch {
		case !a.cfg.Spelling.Enabled:
			return a.toast(toastInfo, "Spell checking is off: spelling.enabled in the config")
		case a.speller == nil:
			return a.toast(toastInfo, "Still reading the dictionary")
		}
		return a.toast(toastOK, "No misspelled words")
	}
	line, col := c.ta.Line(), c.ta.Column()
	if c.sp.menu != nil {
		col++ // it's at the end of this one: on to the next
	}
	next := typos[0]
	for _, t := range typos {
		if t.line > line || t.line == line && t.end >= col {
			next = t
			break
		}
	}
	c.sugg, c.emo, c.emoQ = nil, nil, ""
	c.moveTo(next.line, next.end)
	c.sp.menu = &spellMenu{typo: next, items: a.speller.Suggest(next.word, spellSuggestions)}
	return nil
}

// updateMenu handles a key while the menu is open. Keys that aren't the
// menu's close it and do what they do in the text box: done is false.
func (c *composer) updateMenu(a *App, key string) (done bool, cmd tea.Cmd) {
	m := c.sp.menu
	n := len(m.items) + 2
	switch key {
	case "up":
		m.sel = (m.sel - 1 + n) % n
		return true, nil
	case "down":
		m.sel = (m.sel + 1) % n
		return true, nil
	case "esc":
		c.sp.menu = nil
		return true, nil
	case "ctrl+l", "f7":
		return true, c.nextTypo(a)
	case "enter", "tab":
		c.sp.menu = nil
		switch m.sel {
		case len(m.items):
			a.spellGen++
			if err := a.speller.Add(m.word); err != nil {
				return true, a.toast(toastErr, "Adding “"+m.word+"” to your dictionary: "+err.Error())
			}
			return true, a.toast(toastOK, "“"+m.word+"” is in your dictionary")
		case len(m.items) + 1:
			c.sp.ignored[strings.ToLower(m.word)] = true
		default:
			c.replaceBeforeCursor(m.end-m.start, m.items[m.sel])
		}
		return true, nil
	}
	c.sp.menu = nil
	return false, nil
}

// popup draws the menu under its word, or above it where there's no room,
// for a composer at x, y.
func (c *composer) popup(a *App, x, y int) (string, int, int) {
	m := c.sp.menu
	if m == nil {
		return "", 0, 0
	}
	at := c.spans(m.line, m.start, m.end)
	if len(at) == 0 {
		return "", 0, 0
	}
	st := a.st
	labels := append(append([]string{}, m.items...), "Add to dictionary", "Ignore in this message")
	w := 0
	for _, l := range labels {
		w = max(w, ansi.StringWidth(l)+2)
	}
	w = min(w, a.width-4)
	lines := make([]string, len(labels))
	for i, l := range labels {
		style := st.muted
		if i >= len(m.items) {
			style = st.faint
		}
		mark := "  "
		if i == m.sel {
			mark, style = st.accent.Render("› "), st.bold
		}
		lines[i] = pad(mark+style.Render(l), w)
		if i == m.sel {
			lines[i] = withBackground(lines[i], st.selBg, w)
		}
	}
	b := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1)
	if c := st.p.BorderFocus; c != nil {
		b = b.BorderForeground(c)
	}
	box := b.Render(strings.Join(lines, "\n"))
	bw, bh := lipgloss.Size(box)
	// The words line up: the menu's border, padding and mark take 4 cells,
	// the composer's border and padding 2.
	px := max(min(x+2+at[0].from-4, a.width-bw), 0)
	row := y + c.textY + at[len(at)-1].row - c.ta.ScrollYOffset()
	py := row + 1
	if py+bh > a.height {
		py = max(y+c.textY+at[0].row-c.ta.ScrollYOffset()-bh, 0)
	}
	return box, px, py
}
