package twtxt

import (
	"strings"
	"unicode/utf8"
)

// A quotePiece is one token of an excerpt as written into the quote.
type quotePiece struct {
	text   string // as written
	width  int    // characters it shows as
	atomic bool   // a link, mention, image or bullet: never cut
	code   bool   // inline code: cut inside its backticks
}

// QuoteLines excerpts raw twt text for quoting at the top of a reply: its
// first maxLines lines, about maxChars characters in all, cut at a word with
// "…" where more follows. The addressing (the mentions around the subject,
// and a QuoteIntro) and lines that are themselves quotes are left out. A code block stands in
// as its first line of code, an image as "[image]" or "[image: alt]", so the
// excerpt reads well in any client. It returns nothing when the twt holds
// nothing else to quote.
func QuoteLines(raw string, maxLines, maxChars int) []string {
	doc := ParseText(raw)
	toks := doc.Tokens
	if doc.Subject != nil {
		for len(toks) > 0 && (toks[0].Kind == KMention || toks[0].Kind == KBreak || IsAddressingText(toks[0])) {
			toks = toks[1:]
		}
	}

	var lines [][]quotePiece
	var cur []quotePiece
	flush := func() {
		for len(cur) > 0 && !cur[len(cur)-1].atomic && !cur[len(cur)-1].code {
			last := &cur[len(cur)-1]
			last.text = strings.TrimRight(last.text, " \t")
			if last.text != "" {
				last.width = utf8.RuneCountInString(last.text)
				break
			}
			cur = cur[:len(cur)-1]
		}
		if len(cur) > 0 {
			lines = append(lines, cur)
		}
		cur = nil
	}
	add := func(p quotePiece) {
		if len(cur) == 0 && !p.atomic && !p.code {
			p.text = strings.TrimLeft(p.text, " \t")
			if p.text == "" {
				return
			}
		}
		if p.width == 0 {
			p.width = utf8.RuneCountInString(p.text)
		}
		cur = append(cur, p)
	}
	for _, t := range toks {
		if t.Kind == KBreak {
			flush()
			continue
		}
		if t.Quote {
			continue
		}
		switch t.Kind {
		case KText:
			add(quotePiece{text: t.Text})
		case KCode:
			add(codePiece(t.Text))
		case KCodeBlock:
			first := ""
			for _, l := range strings.Split(t.Text, "\n") {
				if l = strings.TrimSpace(l); l != "" {
					first = l
					break
				}
			}
			if first != "" {
				flush()
				add(codePiece(first))
				flush()
			}
		case KBullet:
			add(quotePiece{text: "- ", width: 2, atomic: true})
		case KMention:
			if t.URL == "" {
				add(quotePiece{text: "@" + t.Nick, atomic: true})
			} else {
				add(quotePiece{text: "@<" + t.Nick + " " + t.URL + ">", width: 1 + utf8.RuneCountInString(t.Nick), atomic: true})
			}
		case KHashtag:
			add(quotePiece{text: "#" + t.Text, atomic: true})
		case KLink:
			if t.Text == t.URL {
				add(quotePiece{text: t.URL, atomic: true})
			} else {
				add(quotePiece{text: "[" + t.Text + "](" + t.URL + ")", width: utf8.RuneCountInString(t.Text), atomic: true})
			}
		case KImage:
			label := "[image]"
			if alt := strings.Join(strings.Fields(t.Text), " "); alt != "" {
				label = "[image: " + alt + "]"
			}
			add(quotePiece{text: label, atomic: true})
		}
	}
	flush()
	if len(lines) == 0 {
		return nil
	}

	// Fill up to maxLines lines and maxChars characters.
	var out []string
	budget := maxChars
	cut := false
	for li, line := range lines {
		if li == maxLines || budget <= 0 {
			cut = true
			break
		}
		var b strings.Builder
		for _, p := range line {
			if p.width <= budget {
				b.WriteString(p.text)
				budget -= p.width
				continue
			}
			// p doesn't fit: shorten it, or end the excerpt before it. The
			// excerpt's very first piece is always kept, shortened if it
			// can be, so a long twt still gets a quote.
			nothingYet := len(out) == 0 && b.Len() == 0
			if p.atomic && nothingYet {
				// Whole, however long: only what follows is cut.
				b.WriteString(p.text)
				budget = 0
				continue
			}
			cut = true
			switch {
			case p.code:
				if nothingYet {
					inner := strings.TrimSuffix(strings.TrimPrefix(p.text, "`"), "`")
					b.WriteString("`" + cutRunes(inner, max(budget-2, 1)) + "`")
				}
			case p.atomic:
			default:
				part := cutRunes(p.text, budget)
				// Cut at a word: drop a word cut short.
				if next, _ := utf8.DecodeRuneInString(p.text[len(part):]); next != ' ' && next != '\t' {
					if i := strings.LastIndexAny(part, " \t"); i >= 0 {
						part = part[:i]
					} else if !nothingYet {
						part = ""
					}
				}
				b.WriteString(part)
			}
			break
		}
		if s := strings.TrimRight(b.String(), " \t"); s != "" {
			out = append(out, s)
		}
		if cut {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	if cut {
		// A space keeps "…" from becoming part of a URL the excerpt ends with.
		last := &out[len(out)-1]
		if f := strings.Fields(*last); looksLikeURL(f[len(f)-1]) {
			*last += " …"
		} else {
			*last += "…"
		}
	}
	return out
}

// IsAddressingText reports whether a text token can be part of a reply's
// addressing: blank, or a QuoteIntro.
func IsAddressingText(t Token) bool {
	if t.Kind != KText {
		return false
	}
	s := strings.TrimSpace(t.Text)
	return s == "" || s == strings.TrimSpace(QuoteIntro)
}

func codePiece(s string) quotePiece {
	if strings.ContainsRune(s, '`') {
		return quotePiece{text: "[code]", atomic: true}
	}
	return quotePiece{text: "`" + s + "`", width: utf8.RuneCountInString(s) + 2, code: true}
}

// cutRunes returns the first n runes of s.
func cutRunes(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}
