package ui

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// relTime formats a timestamp relative to now: "now", "3m", "2h", "5d",
// "Mar 4", "2023 Mar 4".
func relTime(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < 0:
		return t.Local().Format("Jan 2 15:04")
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case t.Year() == now.Year():
		return t.Local().Format("Jan 2")
	}
	return t.Local().Format("2006 Jan 2")
}

// timeLabel is the compact timestamp shown on cards.
func (a *App) timeLabel(t time.Time) string {
	if a.cfg.UI.RelativeTime {
		return relTime(t, a.now)
	}
	if t.Year() == a.now.Year() {
		return t.Local().Format("Jan 2 15:04")
	}
	return t.Local().Format("2006 Jan 2 15:04")
}

// absTime is the full timestamp in local time plus the original offset.
func absTime(t time.Time) string {
	local := t.Local().Format("Mon Jan 2 2006 15:04")
	_, off := t.Zone()
	_, loff := t.Local().Zone()
	if off != loff {
		return local + " (" + t.Format("15:04 -07:00") + " author's time)"
	}
	return local
}

// shortURL abbreviates a URL for display.
func shortURL(u string, max int) string {
	s := u
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	s = strings.TrimPrefix(s, "www.")
	s = strings.TrimSuffix(s, "/")
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = string(r[:max-1]) + "…"
	}
	return s
}

// feedLabel is "host/path" without "/twtxt.txt".
func feedLabel(u string) string {
	s := shortURL(u, 60)
	return strings.TrimSuffix(s, "/twtxt.txt")
}

// run is a styled, unbreakable piece of text, a breakable space, or a hard
// line break.
type run struct {
	text   string
	style  lipgloss.Style
	space  bool
	styled bool // a space rendered with style (e.g. inside an underlined link)
}

// para is a paragraph: runs wrapped together, with prefixes for the first
// and continuation lines (quotes, bullets).
type para struct {
	runs        []run
	first, rest string // rendered prefixes
	prefixW     int
	block       []string // preformatted lines (code blocks, images)
}

// bodyResult is a rendered twt body.
type bodyResult struct {
	lines  []string
	links  []string // URLs in reference order (¹ ² ³…)
	images []string // image URLs, in order
}

// bodyOpts controls body rendering.
type bodyOpts struct {
	width   int
	raw     bool
	dim     bool
	media   bool // render inline images (when loaded)
	maxImg  int  // max image rows
	maxImgW int  // max image columns (default 48)
}

// renderBody renders a twt's text into wrapped, styled lines.
func (a *App) renderBody(t *store.Twt, o bodyOpts) bodyResult {
	var res bodyResult
	st := a.st
	if o.raw {
		// Each U+2028 shows as a faint "␤" ending its line. It is wrapped as
		// part of the text so it counts toward the width, then split off to
		// be styled apart from the code style.
		segs := strings.Split(t.Text, "\u2028")
		for i, seg := range segs {
			nl := i < len(segs)-1
			if nl {
				seg += "␤"
			}
			ls := strings.Split(ansi.Wrap(seg, o.width, ""), "\n")
			for j, l := range ls {
				mark := ""
				if nl && j == len(ls)-1 {
					l, mark = strings.TrimSuffix(l, "␤"), st.faint.Render("␤")
				}
				ls[j] = st.code.Render(l) + mark
			}
			res.lines = append(res.lines, ls...)
		}
		return res
	}
	return a.renderDoc(a.ix.Doc(t), o)
}

// renderDoc renders tokenized twt text.
func (a *App) renderDoc(doc *twtxt.Doc, o bodyOpts) bodyResult {
	var res bodyResult
	st := a.st
	textStyle := st.text
	if o.dim {
		textStyle = st.faint
	}
	var paras []*para
	cur := &para{}
	paras = append(paras, cur)
	newPara := func() {
		cur = &para{}
		paras = append(paras, cur)
	}
	// blockPara starts a paragraph for a block, reusing an empty one.
	blockPara := func() {
		if len(cur.runs) > 0 || cur.block != nil {
			newPara()
		}
	}
	addText := func(s string, style lipgloss.Style) {
		for len(s) > 0 {
			i := strings.IndexByte(s, ' ')
			if i < 0 {
				cur.runs = append(cur.runs, run{text: s, style: style})
				return
			}
			if i > 0 {
				cur.runs = append(cur.runs, run{text: s[:i], style: style})
			}
			cur.runs = append(cur.runs, run{space: true})
			s = s[i+1:]
		}
	}
	styleFor := func(tk twtxt.Token, base lipgloss.Style) lipgloss.Style {
		if tk.Style&twtxt.Bold != 0 {
			base = base.Bold(true)
		}
		if tk.Style&twtxt.Italic != 0 {
			base = base.Italic(true)
		}
		if tk.Style&twtxt.Strike != 0 {
			base = base.Strikethrough(true)
		}
		return base
	}
	quoteBar := st.faint.Render("▎ ")
	lineStart := true
	for _, tk := range doc.Tokens {
		if lineStart && tk.Quote && cur.first == "" && tk.Kind != twtxt.KBreak {
			cur.first, cur.rest, cur.prefixW = quoteBar, quoteBar, 2
		}
		lineStart = false
		base := textStyle
		if tk.Quote {
			base = st.quote
		}
		switch tk.Kind {
		case twtxt.KText:
			addText(tk.Text, styleFor(tk, base))
		case twtxt.KBreak:
			newPara()
			lineStart = true
		case twtxt.KBullet:
			bullet := st.accent.Render("•") + " "
			cur.first, cur.rest, cur.prefixW = bullet, "  ", 2
		case twtxt.KMention:
			name := tk.Nick
			style := st.mention.Foreground(st.p.Muted)
			if tk.URL != "" {
				name = a.ix.NickFor(twtxt.Mention{Nick: tk.Nick, URL: tk.URL})
				if a.ix.OwnURLs[twtxt.NormalizeFeedURL(tk.URL)] {
					style = st.mentionMe
				} else {
					style = st.author(tk.URL)
				}
				style = style.Hyperlink(tk.URL)
			}
			r := run{text: "@" + name, style: styleFor(tk, style)}
			if tk.URL != "" && a.showHandle(name, tk.URL, true) {
				r = run{text: styleFor(tk, style).Render("@"+name) + st.faint.Render("@"+a.handle(name, tk.URL))}
			}
			cur.runs = append(cur.runs, r)
		case twtxt.KHashtag:
			cur.runs = append(cur.runs, run{text: "#" + tk.Text, style: st.hashtag})
		case twtxt.KLink:
			res.links = append(res.links, tk.URL)
			text := tk.Text
			if text == tk.URL {
				text = shortURL(tk.URL, 40)
			}
			ref := st.faint.Render(superscript(len(res.links)))
			// Link text may contain spaces; keep words breakable.
			words := strings.Fields(text)
			for i, w := range words {
				r := run{text: w, style: styleFor(tk, st.link).Hyperlink(tk.URL)}
				if i == len(words)-1 {
					r.text = r.style.Render(w) + ref
					r.style = lipgloss.Style{}
				}
				cur.runs = append(cur.runs, r)
				if i < len(words)-1 {
					cur.runs = append(cur.runs, run{space: true, styled: true, style: st.link.Hyperlink(tk.URL)})
				}
			}
		case twtxt.KImage:
			res.links = append(res.links, tk.URL)
			res.images = append(res.images, tk.URL)
			label := tk.Text
			if label == "" {
				label = "image"
			}
			ref := st.faint.Render(superscript(len(res.links)))
			cur.runs = append(cur.runs, run{text: st.link.Hyperlink(tk.URL).Render("▣ "+label) + ref})
		case twtxt.KCode:
			cur.runs = append(cur.runs, run{text: tk.Text, style: st.code})
		case twtxt.KCodeBlock:
			blockPara()
			bar := st.faint.Render("▏ ")
			for _, l := range strings.Split(tk.Text, "\n") {
				for _, wl := range strings.Split(ansi.Hardwrap(l, max(o.width-2, 4), true), "\n") {
					cur.block = append(cur.block, bar+st.codeBlock.Render(wl))
				}
			}
			newPara()
		}
	}
	for _, p := range paras {
		if p.block != nil {
			res.lines = append(res.lines, p.block...)
			continue
		}
		res.lines = append(res.lines, wrapRuns(p, o.width)...)
	}
	// Drop leading/trailing empty lines produced by breaks.
	for len(res.lines) > 0 && strings.TrimSpace(ansi.Strip(res.lines[0])) == "" {
		res.lines = res.lines[1:]
	}
	for len(res.lines) > 0 && strings.TrimSpace(ansi.Strip(res.lines[len(res.lines)-1])) == "" {
		res.lines = res.lines[:len(res.lines)-1]
	}
	if len(res.lines) == 0 {
		res.lines = []string{""}
	}
	if o.media && a.mediaOn() {
		maxW := o.maxImgW
		if maxW <= 0 {
			maxW = 48
		}
		for _, u := range res.images {
			img, ok := a.media.Media(u, min(o.width, maxW), o.maxImg)
			if ok {
				res.lines = append(res.lines, strings.Split(img, "\n")...)
			}
		}
	}
	return res
}

// wrapRuns greedily fills lines of width with runs; overlong runs are
// hard-wrapped.
func wrapRuns(p *para, width int) []string {
	avail := max(width-p.prefixW, 4)
	var lines []string
	var b strings.Builder
	w := 0
	pendingSpace := false
	var spaceRun run
	first := true
	flush := func() {
		prefix := p.rest
		if first {
			prefix = p.first
		}
		lines = append(lines, prefix+b.String())
		b.Reset()
		w = 0
		first = false
	}
	for _, r := range p.runs {
		if r.space {
			if w > 0 {
				pendingSpace = true
				spaceRun = r
			}
			continue
		}
		rendered := r.style.Render(r.text)
		rw := ansi.StringWidth(rendered)
		sp := 0
		if pendingSpace {
			sp = 1
		}
		if w > 0 && w+sp+rw > avail {
			flush()
			sp = 0
		}
		if rw > avail { // a single overlong word (e.g. a URL): hard wrap
			parts := strings.Split(ansi.Hardwrap(rendered, avail-w-sp, false), "\n")
			if w > 0 && sp == 1 {
				b.WriteByte(' ')
			}
			for i, part := range parts {
				if i > 0 {
					flush()
				}
				b.WriteString(part)
				w += ansi.StringWidth(part)
			}
			pendingSpace = false
			continue
		}
		if sp == 1 {
			if spaceRun.styled {
				b.WriteString(spaceRun.style.Render(" "))
			} else {
				b.WriteByte(' ')
			}
			w++
		}
		b.WriteString(rendered)
		w += rw
		pendingSpace = false
	}
	if b.Len() > 0 || first {
		flush()
	}
	return lines
}

// openURLHost is a display-safe hostname for prompts.
func openURLHost(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	return p.Host
}
