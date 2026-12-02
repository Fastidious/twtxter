package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// stableWidths rewrites the grapheme clusters of a rendered frame whose
// width depends on how it is measured into text of the same width that
// every method agrees on. Those clusters are emoji joined with ZWJ (👨‍💻),
// skin tones (👍🏽), emoji variation selectors (❤️), keycaps, some Indic and
// Hangul sequences and a few lone combining marks.
//
// twtxter's layout and lipgloss's compositor count by grapheme cluster
// (👨‍💻 is 2 cells), but Bubble Tea's renderer counts runes (4 cells) until
// the terminal confirms Unicode core mode (2027), which tmux, kitty, iTerm2
// and others don't. Left alone, each such cluster would push the rest of
// its line, pane border included, to the right.
//
// The replacement keeps the cluster's first character when it fits
// (👨‍💻 → 👨, ❤️ → "❤ "), so every line keeps the width the layout gave it.
// Escape sequences, hyperlink targets included, are copied untouched.
func stableWidths(s string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ansi.ESC || c < 0x20 || c == 0x7f || c >= 0x80 && c < 0xC0:
			// An escape sequence or a control: copied as is.
			_, _, n, _ := ansi.DecodeSequence(s[i:], ansi.NormalState, nil)
			i += max(n, 1)
			continue
		case c < utf8.RuneSelf && (i+1 == len(s) || s[i+1] < utf8.RuneSelf):
			// ASCII not followed by a combining character ("1️⃣" is).
			i++
			continue
		}
		// A printable cluster, split the way lipgloss's compositor splits it.
		cl, w := ansi.FirstGraphemeCluster(s[i:], ansi.GraphemeWidth)
		if cl == "" {
			i++
			continue
		}
		if ansi.StringWidthWc(cl) != w {
			if last == 0 {
				b.Grow(len(s))
			}
			b.WriteString(s[last:i])
			b.WriteString(stableCluster(cl, w))
			last = i + len(cl)
		}
		i += len(cl)
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// stableCluster stands in for a disputed cluster with text w cells wide
// under both width methods.
func stableCluster(c string, w int) string {
	_, size := utf8.DecodeRuneInString(c)
	first := c[:size]
	if fw := ansi.StringWidth(first); fw > 0 && fw <= w && fw == ansi.StringWidthWc(first) {
		return first + strings.Repeat(" ", w-fw)
	}
	return strings.Repeat("�", w)
}
