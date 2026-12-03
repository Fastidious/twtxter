package ui

import (
	"fmt"
	"image/color"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/theme"
)

// styles are the lipgloss styles derived from the active palette.
type styles struct {
	p theme.Palette

	text, muted, faint, accent, bold, italic lipgloss.Style
	nick                                     lipgloss.Style
	link, hashtag, code, codeBlock, quote    lipgloss.Style
	mention, mentionMe                       lipgloss.Style
	warn, err, success                       lipgloss.Style
	unread, badge, badgeAccent               lipgloss.Style
	pill, pillMuted                          lipgloss.Style
	key, keyDesc                             lipgloss.Style
	title, titleFocus                        lipgloss.Style

	selBg string // SGR for the selected surface ("" when none)
}

func newStyles(p theme.Palette) *styles {
	n := lipgloss.NewStyle()
	fg := func(c color.Color) lipgloss.Style {
		if c == nil {
			return n
		}
		return n.Foreground(c)
	}
	s := &styles{p: p}
	s.text = fg(p.Text)
	s.muted = fg(p.Muted)
	s.faint = fg(p.Faint)
	if p.Faint == nil {
		// A theme without a faint color (faint = "none") still dims.
		s.faint = n.Faint(true)
	}
	s.accent = fg(p.Accent)
	s.bold = s.text.Bold(true)
	s.italic = s.muted.Italic(true)
	s.nick = n.Bold(true)
	s.link = fg(p.Link).Underline(true).UnderlineSpaces(true)
	s.hashtag = fg(p.Link)
	s.code = fg(p.Code)
	if p.CodeBg != nil {
		s.code = s.code.Background(p.CodeBg)
	}
	s.codeBlock = fg(p.Code)
	s.quote = fg(p.Muted).Italic(true)
	s.mention = n.Bold(true)
	s.mentionMe = fg(p.Mention).Bold(true)
	s.warn = fg(p.Warn)
	s.err = fg(p.Error)
	s.success = fg(p.Success)
	s.unread = fg(p.Unread)
	s.badge = fg(p.Muted)
	s.badgeAccent = fg(p.Accent)
	s.pill = n.Bold(true).Padding(0, 1)
	if p.Accent != nil {
		s.pill = s.pill.Background(p.Accent).Foreground(p.OnAccent)
	} else {
		s.pill = s.pill.Reverse(true)
	}
	s.pillMuted = fg(p.Muted).Padding(0, 1)
	s.key = fg(p.Accent).Bold(true)
	s.keyDesc = fg(p.Muted)
	s.title = fg(p.Muted).Bold(true)
	s.titleFocus = fg(p.Accent).Bold(true)
	if p.SurfaceSel != nil {
		s.selBg = bgSGR(p.SurfaceSel)
	}
	return s
}

// textareaStyles themes a bubbles textarea. The line holding the cursor is
// drawn with CursorLine (inheriting Base), not Text, so Base must carry the
// text color too — otherwise that line shows in the terminal's default
// foreground.
func (s *styles) textareaStyles(dark bool) textarea.Styles {
	ts := textarea.DefaultStyles(dark)
	for i, st := range []*textarea.StyleState{&ts.Focused, &ts.Blurred} {
		text := s.text
		if i == 1 {
			text = s.muted
		}
		st.Base = text
		st.Text = text
		st.CursorLine = lipgloss.NewStyle()
		st.Placeholder = s.faint
		st.EndOfBuffer = s.faint
	}
	if s.p.Accent != nil {
		ts.Cursor.Color = s.p.Accent
	}
	return ts
}

func (s *styles) author(url string) lipgloss.Style {
	return s.nick.Foreground(s.p.Author(url))
}

// bgSGR returns the truecolor background sequence for c (the renderer
// downsamples it for terminals with fewer colors).
func bgSGR(c color.Color) string {
	switch v := c.(type) {
	case ansi.IndexedColor:
		return fmt.Sprintf("\x1b[48;5;%dm", uint8(v))
	case ansi.BasicColor:
		if v < 8 {
			return fmt.Sprintf("\x1b[%dm", 40+int(v))
		}
		return fmt.Sprintf("\x1b[%dm", 100+int(v)-8)
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r>>8, g>>8, b>>8)
}

// withBackground paints a full-width background behind an already styled
// line: the background is re-applied after every reset and the line is
// padded to width.
func withBackground(line, bg string, width int) string {
	if bg == "" {
		return line
	}
	w := ansi.StringWidth(line)
	if w < width {
		line += strings.Repeat(" ", width-w)
	}
	line = strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+bg)
	line = strings.ReplaceAll(line, "\x1b[m", "\x1b[m"+bg)
	line = strings.ReplaceAll(line, "\x1b[49m", "\x1b[49m"+bg)
	return bg + line + "\x1b[m"
}

// wrapStyled wraps plain text to width and styles each resulting line on its
// own. Wrapping an already styled string would leave the style's opening
// sequence on the first line only, so later lines would show in the
// terminal's default foreground.
func wrapStyled(s lipgloss.Style, text string, width int) []string {
	lines := strings.Split(ansi.Wrap(text, width, ""), "\n")
	for i, l := range lines {
		lines[i] = s.Render(l)
	}
	return lines
}

// pad pads or truncates a styled string to exactly width cells.
func pad(s string, width int) string {
	w := ansi.StringWidth(s)
	switch {
	case w == width:
		return s
	case w < width:
		return s + strings.Repeat(" ", width-w)
	}
	return ansi.Truncate(s, width, "…")
}

// fitLines makes a block exactly width x height.
func fitLines(s string, width, height int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i := range lines {
		lines[i] = pad(lines[i], width)
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return strings.Join(lines, "\n")
}

// box draws a rounded box with a title (left) and a note (right) embedded
// in the top border. The focused box uses the focus border color.
func (s *styles) box(title, right, content string, width, height int, focused bool) string {
	if width < 4 || height < 2 {
		return fitLines("", max(width, 0), max(height, 0))
	}
	bc, ts := s.p.Border, s.title
	if focused {
		bc, ts = s.p.BorderFocus, s.titleFocus
	}
	b := s.faint
	if bc != nil {
		b = lipgloss.NewStyle().Foreground(bc)
	}
	inner := width - 2
	title = ansi.Truncate(title, max(inner-6, 1), "…")
	var top strings.Builder
	top.WriteString(b.Render("╭"))
	used := 0
	if title != "" {
		top.WriteString(b.Render("─ ") + ts.Render(title) + " ")
		used = 3 + ansi.StringWidth(title)
	}
	rw := 0
	if right != "" {
		rw = ansi.StringWidth(right) + 3
	}
	if used+rw > inner {
		right, rw = "", 0
	}
	top.WriteString(b.Render(strings.Repeat("─", inner-used-rw)))
	if right != "" {
		top.WriteString(" " + right + " " + b.Render("─"))
	}
	top.WriteString(b.Render("╮"))

	body := fitLines(content, inner, height-2)
	var out strings.Builder
	out.WriteString(top.String())
	side := b.Render("│")
	for _, l := range strings.Split(body, "\n") {
		out.WriteString("\n" + side + l + side)
	}
	out.WriteString("\n" + b.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return out.String()
}

// superscript renders n with superscript digits (link references).
func superscript(n int) string {
	const digits = "⁰¹²³⁴⁵⁶⁷⁸⁹"
	d := []rune(digits)
	s := fmt.Sprint(n)
	var b strings.Builder
	for _, c := range s {
		b.WriteRune(d[c-'0'])
	}
	return b.String()
}
