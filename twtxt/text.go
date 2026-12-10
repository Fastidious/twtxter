package twtxt

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// LineSeparator is the Multiline extension's line break inside a twt.
const LineSeparator = '\u2028'

// Kind classifies a text token.
type Kind uint8

const (
	KText      Kind = iota
	KBreak          // U+2028 line separator
	KMention        // @<nick url>, @<url>, or an unresolved @nick / @nick@domain
	KHashtag        // #tag, or the deprecated #<tag url>
	KLink           // [text](url), <url> or a naked URL
	KImage          // ![alt](url "title")
	KCode           // `inline code`
	KCodeBlock      // ```fenced code``` (U+2028 inside becomes '\n')
	KBullet         // "- " or "* " at the start of a line
)

// Style is a set of inline text styles.
type Style uint8

const (
	Bold Style = 1 << iota
	Italic
	Strike
)

// Token is one element of a tokenized twt.
type Token struct {
	Kind  Kind
	Text  string // display text (link text, image alt, tag, code, plain text)
	URL   string // link/image/mention/hashtag target
	Nick  string // mention nick (may be empty for @<url>)
	Title string // image title
	Style Style
	Quote bool // token is on a "> " quoted line
}

// Mention is a reference to another feed.
type Mention struct {
	Nick string
	URL  string
}

// Subject is a Twt Subject: "(#hash)", the legacy "(#<hash url>)", or an
// old-style free text subject.
type Subject struct {
	Raw  string // as written, including the parentheses
	Hash string // twt hash, empty for free text subjects
	URL  string // legacy form only
	Text string // free text subjects only
}

// Doc is a tokenized twt.
type Doc struct {
	Subject  *Subject
	Tokens   []Token   // everything except the subject
	Mentions []Mention // every resolvable mention (@<...>), in order
}

// ParseText tokenizes raw twt text.
func ParseText(raw string) Doc {
	var d Doc
	body := raw
	if s, start, end, ok := findSubject(raw); ok {
		d.Subject = &s
		body = raw[:start] + raw[end:]
		// Collapse the double blank left where the subject was.
		if start > 0 && start < len(body) && body[start-1] == ' ' && body[start] == ' ' {
			body = body[:start] + body[start+1:]
		}
	}
	p := inlineParser{src: body}
	p.run()
	d.Tokens = p.toks
	for _, t := range d.Tokens {
		if t.Kind == KMention && t.URL != "" {
			d.Mentions = append(d.Mentions, Mention{Nick: t.Nick, URL: t.URL})
		}
	}
	trimSpaceTokens(&d.Tokens)
	return d
}

// SubjectOf returns just the subject of raw twt text.
func SubjectOf(raw string) *Subject {
	if s, _, _, ok := findSubject(raw); ok {
		return &s
	}
	return nil
}

// QuoteIntro follows the mention of a reply that starts with a quote, which
// begins on the next line: "@<lyse https://…>, re:".
const QuoteIntro = ", re:"

// SplitAddressing separates a reply's addressing — the subject and the
// @-mentions around it at the start of the text, with the QuoteIntro and
// line break of a reply that starts with a quote — from its body. Twts
// without a subject have no addressing: prefix is empty and body is raw.
// prefix+body always equals raw.
//
// A mention written onto what follows it, as in "@<prologic …>, can you…",
// is the body's first word, not addressing: only one that space, the end
// of the text or a QuoteIntro and its line break follows counts.
func SplitAddressing(raw string) (prefix, body string) {
	_, _, end, ok := findSubject(raw)
	if !ok {
		return "", raw
	}
	i := end
scan:
	for i < len(raw) {
		switch {
		case raw[i] == ' ' || raw[i] == '\t':
			i++
		case strings.HasPrefix(raw[i:], "@<"):
			j := strings.IndexByte(raw[i:], '>')
			if j < 0 || !endsAddressing(raw[i+j+1:]) {
				break scan
			}
			i += j + 1
		default:
			break scan
		}
	}
	if rest, ok := strings.CutPrefix(raw[i:], QuoteIntro); ok {
		if rest = strings.TrimLeft(rest, " \t"); strings.HasPrefix(rest, string(LineSeparator)) {
			i = len(raw) - len(rest) + len(string(LineSeparator))
		}
	}
	return raw[:i], raw[i:]
}

// endsAddressing reports whether what follows a mention leaves it standing
// alone, as addressing: nothing, a space or line break, or a QuoteIntro and
// its line break.
func endsAddressing(rest string) bool {
	if r, ok := strings.CutPrefix(rest, QuoteIntro); ok {
		return strings.HasPrefix(strings.TrimLeft(r, " \t"), string(LineSeparator))
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return rest == "" || unicode.IsSpace(r)
}

// SplitEdit separates what an edit box leaves out of a twt, its subject
// (with any mention written before it), from what the box shows: the
// rest, the mentions that address a reply included, so that what's saved
// is what was shown. The QuoteIntro of a reply that starts with a quote is
// left out too, keeping its line break; JoinEdit writes it back. A twt
// without a subject is all body.
func SplitEdit(raw string) (subject, body string) {
	_, _, end, ok := findSubject(raw)
	if !ok {
		return "", raw
	}
	prefix, rest := SplitAddressing(raw)
	mentions := strings.TrimLeft(prefix[end:], " \t")
	if m, ok := strings.CutSuffix(mentions, string(LineSeparator)); ok {
		m = strings.TrimSuffix(strings.TrimRight(m, " \t"), QuoteIntro)
		mentions = strings.TrimRight(m, " \t") + string(LineSeparator)
	}
	return raw[:end], strings.TrimLeft(mentions+rest, " \t"+string(LineSeparator))
}

// JoinEdit puts a subject, as SplitEdit gives it, back before the text of
// an edit box. The mentions the text starts with address the reply again,
// and a quote after them goes on its own line, after a QuoteIntro, as
// JoinAddressing lays out a new reply.
func JoinEdit(subject, body string) string {
	if subject == "" {
		return body
	}
	prefix, rest := SplitAddressing(subject + " " + body)
	if r := strings.TrimLeft(rest, " \t\n"+string(LineSeparator)); strings.HasPrefix(r, ">") {
		rest = r
	}
	return JoinAddressing(prefix, rest)
}

// JoinAddressing puts a reply's addressing (as SplitAddressing or
// core.ReplyText give it) before its body. A quote only counts at the start
// of a line, so a body that starts with one goes on the next line, after a
// QuoteIntro when the addressing ends with a mention. An intro the body no
// longer needs (its quote was deleted) is dropped.
func JoinAddressing(prefix, body string) string {
	if prefix == "" {
		return body
	}
	base := strings.TrimRight(prefix, " \t")
	if b, ok := strings.CutSuffix(base, string(LineSeparator)); ok {
		base = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(b, " \t"), QuoteIntro), " \t")
	}
	if !strings.HasPrefix(strings.TrimLeft(body, " "), ">") {
		if base == strings.TrimRight(prefix, " \t") {
			return prefix + body // as it was
		}
		return base + " " + body
	}
	if strings.HasSuffix(base, ">") {
		base += QuoteIntro
	}
	return base + string(LineSeparator) + body
}

// MentionsOf returns the resolvable mentions in raw twt text.
func MentionsOf(raw string) []Mention {
	return ParseText(raw).Mentions
}

// findSubject locates the subject: the first parenthesized group that only
// whitespace and mentions precede.
func findSubject(raw string) (Subject, int, int, bool) {
	i := 0
	for i < len(raw) {
		c := raw[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case strings.HasPrefix(raw[i:], "@<"):
			end := strings.IndexByte(raw[i:], '>')
			if end < 0 {
				return Subject{}, 0, 0, false
			}
			i += end + 1
		case c == '(':
			end := strings.IndexByte(raw[i:], ')')
			if end < 0 {
				return Subject{}, 0, 0, false
			}
			inner := raw[i+1 : i+end]
			if strings.ContainsRune(inner, LineSeparator) || strings.TrimSpace(inner) == "" {
				return Subject{}, 0, 0, false
			}
			s := Subject{Raw: raw[i : i+end+1]}
			inner = strings.TrimSpace(inner)
			if strings.HasPrefix(inner, "#") {
				h := strings.TrimSpace(inner[1:])
				if strings.HasPrefix(h, "<") && strings.HasSuffix(h, ">") {
					parts := strings.Fields(h[1 : len(h)-1])
					if len(parts) > 0 {
						s.Hash = parts[0]
					}
					if len(parts) > 1 {
						s.URL = parts[len(parts)-1]
					}
				} else if f := strings.Fields(h); len(f) > 0 {
					s.Hash = f[0]
				}
			}
			if s.Hash == "" {
				s.Text = inner
			}
			return s, i, i + end + 1, true
		default:
			return Subject{}, 0, 0, false
		}
	}
	return Subject{}, 0, 0, false
}

type inlineParser struct {
	src       string
	i         int
	buf       strings.Builder
	style     Style
	quote     bool
	lineStart bool
	toks      []Token
}

func (p *inlineParser) flush() {
	if p.buf.Len() == 0 {
		return
	}
	p.toks = append(p.toks, Token{Kind: KText, Text: p.buf.String(), Style: p.style, Quote: p.quote})
	p.buf.Reset()
}

func (p *inlineParser) emit(t Token) {
	p.flush()
	t.Quote = p.quote
	if t.Kind == KText || t.Kind == KLink || t.Kind == KMention || t.Kind == KHashtag {
		t.Style |= p.style
	}
	p.toks = append(p.toks, t)
}

func (p *inlineParser) prevRune() rune {
	if p.i == 0 {
		return 0
	}
	r, _ := utf8.DecodeLastRuneInString(p.src[:p.i])
	return r
}

func (p *inlineParser) run() {
	p.lineStart = true
	for p.i < len(p.src) {
		if p.lineStart {
			p.lineStart = false
			p.quote = false
			rest := p.src[p.i:]
			trimmed := strings.TrimLeft(rest, " ")
			if strings.HasPrefix(trimmed, "> ") || trimmed == ">" || strings.HasPrefix(trimmed, ">\u2028") {
				p.quote = true
				p.i += len(rest) - len(trimmed) + 1
				if p.i < len(p.src) && p.src[p.i] == ' ' {
					p.i++
				}
				continue
			}
			if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
				p.emit(Token{Kind: KBullet})
				p.i += len(rest) - len(trimmed) + 2
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(p.src[p.i:])
		rest := p.src[p.i:]
		switch {
		case r == LineSeparator:
			p.emit(Token{Kind: KBreak})
			p.i += size
			p.lineStart = true
			p.style = 0 // styles never span lines
			continue
		case strings.HasPrefix(rest, "```"):
			if p.codeBlock() {
				continue
			}
		case r == '`':
			if p.inlineCode() {
				continue
			}
		case strings.HasPrefix(rest, "@<"):
			if p.angleMention() {
				continue
			}
		case r == '@' && boundaryBefore(p.prevRune()):
			if p.plainMention() {
				continue
			}
		case strings.HasPrefix(rest, "#<"):
			if p.angleHashtag() {
				continue
			}
		case r == '#' && boundaryBefore(p.prevRune()):
			if p.hashtag() {
				continue
			}
		case strings.HasPrefix(rest, "!["):
			if p.mdLink(true) {
				continue
			}
		case r == '[':
			if p.mdLink(false) {
				continue
			}
		case r == '<':
			if p.angleLink() {
				continue
			}
		case r == '*' || r == '_' || r == '~':
			if p.emphasis() {
				continue
			}
		default:
			if boundaryBefore(p.prevRune()) && startsURL(rest) {
				if p.nakedURL() {
					continue
				}
			}
		}
		p.buf.WriteString(rest[:size])
		p.i += size
	}
	p.flush()
}

func (p *inlineParser) codeBlock() bool {
	rest := p.src[p.i+3:]
	end := strings.Index(rest, "```")
	if end < 0 {
		return false
	}
	code := rest[:end]
	// Drop an optional language tag on the opening line.
	if j := strings.IndexRune(code, LineSeparator); j >= 0 && !strings.ContainsAny(code[:j], " \t") {
		code = code[j+len(string(LineSeparator)):]
	}
	code = strings.Trim(strings.ReplaceAll(code, string(LineSeparator), "\n"), "\n")
	p.emit(Token{Kind: KCodeBlock, Text: code})
	p.i += 3 + end + 3
	return true
}

func (p *inlineParser) inlineCode() bool {
	rest := p.src[p.i+1:]
	end := strings.IndexByte(rest, '`')
	if end <= 0 || strings.ContainsRune(rest[:end], LineSeparator) {
		return false
	}
	p.emit(Token{Kind: KCode, Text: rest[:end]})
	p.i += end + 2
	return true
}

func (p *inlineParser) angleMention() bool {
	rest := p.src[p.i+2:]
	end := strings.IndexByte(rest, '>')
	if end <= 0 || strings.ContainsRune(rest[:end], LineSeparator) {
		return false
	}
	parts := strings.Fields(rest[:end])
	var m Token
	switch len(parts) {
	case 0:
		return false
	case 1:
		if !looksLikeURL(parts[0]) {
			return false
		}
		m = Token{Kind: KMention, URL: parts[0]}
	default:
		u := parts[len(parts)-1]
		if !looksLikeURL(u) {
			return false
		}
		m = Token{Kind: KMention, Nick: parts[0], URL: u}
	}
	m.Text = "@" + m.Nick
	p.emit(m)
	p.i += 2 + end + 1
	return true
}

func (p *inlineParser) plainMention() bool {
	rest := p.src[p.i+1:]
	n := 0
	for n < len(rest) && isNickChar(rest[n]) {
		n++
	}
	if n == 0 {
		return false
	}
	nick := rest[:n]
	// @nick@domain (webfinger style)
	if n < len(rest) && rest[n] == '@' {
		m := n + 1
		for m < len(rest) && (isNickChar(rest[m])) {
			m++
		}
		if m > n+1 && strings.Contains(rest[n+1:m], ".") {
			nick = rest[:m]
			n = m
		}
	}
	nick = strings.TrimRight(nick, ".-")
	if nick == "" {
		return false
	}
	p.emit(Token{Kind: KMention, Nick: nick, Text: "@" + nick})
	p.i += 1 + len(nick)
	return true
}

func (p *inlineParser) angleHashtag() bool {
	rest := p.src[p.i+2:]
	end := strings.IndexByte(rest, '>')
	if end <= 0 || strings.ContainsRune(rest[:end], LineSeparator) {
		return false
	}
	parts := strings.Fields(rest[:end])
	if len(parts) != 2 {
		return false
	}
	p.emit(Token{Kind: KHashtag, Text: parts[0], URL: parts[1]})
	p.i += 2 + end + 1
	return true
}

func (p *inlineParser) hashtag() bool {
	rest := p.src[p.i+1:]
	n := 0
	for n < len(rest) {
		r, size := utf8.DecodeRuneInString(rest[n:])
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
			break
		}
		n += size
	}
	tag := strings.TrimRight(rest[:n], "-")
	if tag == "" {
		return false
	}
	p.emit(Token{Kind: KHashtag, Text: tag})
	p.i += 1 + len(tag)
	return true
}

// mdLink parses [text](url) and ![alt](url "title").
func (p *inlineParser) mdLink(image bool) bool {
	start := p.i + 1
	if image {
		start++
	}
	rest := p.src[start:]
	closeText := strings.Index(rest, "](")
	if closeText < 0 || strings.ContainsRune(rest[:closeText], LineSeparator) {
		return false
	}
	text := rest[:closeText]
	after := rest[closeText+2:]
	end := strings.IndexByte(after, ')')
	if end < 0 || strings.ContainsRune(after[:end], LineSeparator) {
		return false
	}
	target := strings.TrimSpace(after[:end])
	// Balanced parentheses inside URLs, e.g. Wikipedia links.
	if strings.Count(target, "(") > strings.Count(target, ")") {
		if more := strings.IndexByte(after[end+1:], ')'); more >= 0 {
			end += 1 + more
			target = strings.TrimSpace(after[:end])
		}
	}
	u, title := target, ""
	if j := strings.IndexAny(target, " \t"); j >= 0 {
		u = target[:j]
		title = strings.Trim(strings.TrimSpace(target[j:]), `"'`)
	}
	u = strings.TrimSuffix(strings.TrimPrefix(u, "<"), ">")
	if u == "" {
		return false
	}
	consumed := (start - p.i) + closeText + 2 + end + 1
	if image {
		p.emit(Token{Kind: KImage, Text: text, URL: u, Title: title})
	} else {
		if text == "" {
			text = u
		}
		p.emit(Token{Kind: KLink, Text: text, URL: u})
	}
	p.i += consumed
	return true
}

func (p *inlineParser) angleLink() bool {
	rest := p.src[p.i+1:]
	end := strings.IndexByte(rest, '>')
	if end <= 0 || strings.ContainsAny(rest[:end], " \t\u2028") || !looksLikeURL(rest[:end]) {
		return false
	}
	p.emit(Token{Kind: KLink, Text: rest[:end], URL: rest[:end]})
	p.i += end + 2
	return true
}

func (p *inlineParser) nakedURL() bool {
	rest := p.src[p.i:]
	n := 0
	for n < len(rest) {
		r, size := utf8.DecodeRuneInString(rest[n:])
		if unicode.IsSpace(r) || r == LineSeparator || r == '<' || r == '>' || r == '"' {
			break
		}
		n += size
	}
	u := rest[:n]
	// Strip trailing punctuation, keeping balanced parentheses.
	for len(u) > 0 {
		last := u[len(u)-1]
		if strings.IndexByte(".,;:!?'*_", last) >= 0 {
			u = u[:len(u)-1]
			continue
		}
		if last == ')' && strings.Count(u, "(") < strings.Count(u, ")") {
			u = u[:len(u)-1]
			continue
		}
		break
	}
	if !looksLikeURL(u) {
		return false
	}
	p.emit(Token{Kind: KLink, Text: u, URL: u})
	p.i += len(u)
	return true
}

// emphasis toggles bold (**, __), italic (*, _) and strike (~~) using
// CommonMark-like flanking rules, and only when a matching closer exists.
func (p *inlineParser) emphasis() bool {
	rest := p.src[p.i:]
	var marker string
	var st Style
	switch {
	case strings.HasPrefix(rest, "**"):
		marker, st = "**", Bold
	case strings.HasPrefix(rest, "__"):
		marker, st = "__", Bold
	case strings.HasPrefix(rest, "~~"):
		marker, st = "~~", Strike
	case rest[0] == '*':
		marker, st = "*", Italic
	case rest[0] == '_':
		marker, st = "_", Italic
	default:
		return false
	}
	prev := p.prevRune()
	next, _ := utf8.DecodeRuneInString(rest[len(marker):])
	nextAfter := func(i int) rune {
		r, _ := utf8.DecodeRuneInString(p.src[i:])
		return r
	}
	if p.style&st != 0 {
		// Closing: must follow non-space and precede a boundary.
		if prev == 0 || unicode.IsSpace(prev) {
			return false
		}
		if after := p.i + len(marker); after < len(p.src) && !boundaryAfter(nextAfter(after)) {
			return false
		}
		p.flush()
		p.style &^= st
		p.i += len(marker)
		return true
	}
	// Opening: must precede non-space and follow a boundary.
	if next == 0 || next == utf8.RuneError || unicode.IsSpace(next) || next == LineSeparator {
		return false
	}
	if !boundaryBefore(prev) {
		return false
	}
	// Look for a valid closer on the same line.
	line := rest[len(marker):]
	if j := strings.IndexRune(line, LineSeparator); j >= 0 {
		line = line[:j]
	}
	found := false
	for off := 0; off < len(line); {
		j := strings.Index(line[off:], marker)
		if j < 0 {
			break
		}
		pos := off + j
		before, _ := utf8.DecodeLastRuneInString(line[:pos])
		var after rune
		if pos+len(marker) < len(line) {
			after, _ = utf8.DecodeRuneInString(line[pos+len(marker):])
		}
		if pos > 0 && !unicode.IsSpace(before) && (after == 0 || boundaryAfter(after)) {
			found = true
			break
		}
		off = pos + len(marker)
	}
	if !found {
		return false
	}
	p.flush()
	p.style |= st
	p.i += len(marker)
	return true
}

func boundaryBefore(r rune) bool {
	return r == 0 || unicode.IsSpace(r) || r == LineSeparator || (unicode.IsPunct(r) && r != '_' && r != '*') || unicode.IsSymbol(r)
}

func boundaryAfter(r rune) bool {
	return r == 0 || unicode.IsSpace(r) || r == LineSeparator || unicode.IsPunct(r) || unicode.IsSymbol(r)
}

func isNickChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.'
}

var urlSchemes = []string{"https://", "http://", "gemini://", "gopher://", "ftp://", "mailto:"}

func startsURL(s string) bool {
	for _, sch := range urlSchemes {
		if len(s) > len(sch) && strings.EqualFold(s[:len(sch)], sch) {
			return true
		}
	}
	return false
}

func trimSpaceTokens(toks *[]Token) {
	t := *toks
	for len(t) > 0 && t[0].Kind == KText && strings.TrimSpace(t[0].Text) == "" {
		t = t[1:]
	}
	if len(t) > 0 && t[0].Kind == KText {
		t[0].Text = strings.TrimLeft(t[0].Text, " \t")
	}
	for len(t) > 0 && t[len(t)-1].Kind == KText && strings.TrimSpace(t[len(t)-1].Text) == "" {
		t = t[:len(t)-1]
	}
	if n := len(t); n > 0 && t[n-1].Kind == KText {
		t[n-1].Text = strings.TrimRight(t[n-1].Text, " \t")
	}
	*toks = t
}

// PlainText renders tokens as plain single-line text, for snippets and
// search. nickFor resolves mention display names (may be nil).
func PlainText(toks []Token, nickFor func(Mention) string) string {
	var b strings.Builder
	for _, t := range toks {
		switch t.Kind {
		case KText, KCode:
			b.WriteString(t.Text)
		case KCodeBlock:
			b.WriteString(strings.ReplaceAll(t.Text, "\n", " "))
		case KBreak:
			b.WriteByte(' ')
		case KBullet:
			b.WriteString("• ")
		case KMention:
			name := t.Nick
			if nickFor != nil && t.URL != "" {
				name = nickFor(Mention{Nick: t.Nick, URL: t.URL})
			}
			b.WriteString("@" + name)
		case KHashtag:
			b.WriteString("#" + t.Text)
		case KLink:
			b.WriteString(t.Text)
		case KImage:
			if t.Text != "" {
				b.WriteString("▣ " + t.Text)
			} else {
				b.WriteString("▣ image")
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
