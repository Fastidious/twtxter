// Package search reads a search as typed: words and "phrases" to find in
// twts' text, #tags they carry, from:nick, and dates, which narrow it to
// when the twts were posted. twtxter and twtxterd both read searches with
// it, so the two understand the same things.
//
// Dates read in English, by day, month or year: "7 December 2025",
// "Dec 7, 2025", "7th of Dec 2025", "2025-12-07", "07-12-2025",
// "12/07/2025", "07.12.2025", "Nov 2024", "2024-11", "11/2024", "2024".
// A day and month without a year ("7 Dec", "Dec 7") are the latest such
// day by now. since, after, before and until (or till) put a date at one
// end of a range, and "X to Y" (or "from X to Y", "X - Y", "X through Y",
// "between X and Y") covers both. A date in quotes is words to find.
// Month names alone ("May", "March") are words too.
package search

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"git.mills.io/fastidious/twtxter/twtxt"
)

// Options say how to read dates.
type Options struct {
	// Loc is the time zone whose days the dates are: a day starts at its
	// midnight there. nil is UTC.
	Loc *time.Location
	// DayFirst reads 03-04-2025 as 3 April, not March 4, as DayFirst of
	// the reader's locale says. A date whose first number is over 12 reads
	// the one way it can, either way.
	DayFirst bool
	// Now is when the search runs: a date without a year is the latest
	// such day by then. Zero is time.Now().
	Now time.Time
}

// Query is a search as read.
type Query struct {
	// Words are the words and "phrases" a twt's text must contain, as typed.
	Words string
	// Tags are the #tags a twt must carry, as Tag keys them.
	Tags []string
	// From is the nick after from:, the feed the twts must be from.
	From string
	// Since and Until bound when a twt was posted: at or after Since and
	// before Until. A zero time leaves that end open.
	Since, Until time.Time
	// Match is the search but for its dates, as typed: what the twts
	// match. Dates is how the dates read ("on 7 December 2025", "since
	// November 2024 and before 2025"), "" for a search without any.
	Match, Dates string
}

// Dated says the search has dates.
func (q Query) Dated() bool { return q.Dates != "" }

// Empty says the search asks for nothing at all.
func (q Query) Empty() bool {
	return q.Words == "" && len(q.Tags) == 0 && q.From == "" && !q.Dated()
}

// Tag is how a #tag is kept and found: without its #, in lower case, so
// #Go and #go are one tag.
func Tag(tag string) string { return strings.ToLower(strings.TrimPrefix(tag, "#")) }

// TagsOf are the #tags a twt's text carries, as Tag keys them, each once,
// in order. A #tag in code is code, and a twt's subject, "(#hash)", isn't
// a tag either.
func TagsOf(text string) []string {
	if !strings.ContainsRune(text, '#') {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, t := range twtxt.ParseText(text).Tokens {
		if t.Kind != twtxt.KHashtag {
			continue
		}
		if k := Tag(t.Text); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// DayFirst says whether a locale writes the day before the month in dates
// with numbers: true for en_GB.UTF-8 or de-DE, false for en_US.UTF-8, en,
// C or "". It takes POSIX names (LC_TIME and LANG) and BCP 47 tags (a
// browser's).
func DayFirst(locale string) bool {
	if i := strings.IndexAny(locale, ".@"); i >= 0 {
		locale = locale[:i]
	}
	parts := strings.FieldsFunc(locale, func(r rune) bool { return r == '_' || r == '-' })
	if len(parts) == 0 {
		return false
	}
	lang := strings.ToLower(parts[0])
	region := ""
	for _, p := range parts[1:] {
		if len(p) == 2 || len(p) == 3 && p[0] >= '0' && p[0] <= '9' {
			region = strings.ToUpper(p)
			break
		}
	}
	switch region {
	case "US", "PR", "GU", "VI", "AS", "MP", "UM", "PH", "FM", "MH", "PW":
		return false
	case "CA":
		return lang != "en"
	case "":
		switch lang {
		case "en", "c", "posix":
			return false
		}
	}
	switch lang {
	case "ja", "zh", "ko", "hu", "lt", "mn":
		return false // year, month, day
	}
	return true
}

// Parse reads a search.
func Parse(q string, o Options) Query {
	if o.Loc == nil {
		o.Loc = time.UTC
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	o.Now = o.Now.In(o.Loc)
	toks := lex(q)
	var out Query
	var words, match, dates []string
	for i := 0; i < len(toks); {
		t := toks[i]
		if !t.quoted {
			if c, n := clause(toks[i:], o); n > 0 {
				if !c.since.IsZero() && (out.Since.IsZero() || c.since.After(out.Since)) {
					out.Since = c.since
				}
				if !c.until.IsZero() && (out.Until.IsZero() || c.until.Before(out.Until)) {
					out.Until = c.until
				}
				dates = append(dates, c.label)
				i += n
				continue
			}
			if nick, ok := cutFold(t.raw, "from:"); ok && nick != "" {
				out.From = nick
				match = append(match, t.raw)
				i++
				continue
			}
			if tag, rest, ok := hashtag(t.raw); ok {
				if k := Tag(tag); !contains(out.Tags, k) {
					out.Tags = append(out.Tags, k)
				}
				if strings.ContainsFunc(rest, isWordRune) {
					words = append(words, rest)
				}
				match = append(match, t.raw)
				i++
				continue
			}
		}
		words = append(words, t.raw)
		match = append(match, t.raw)
		i++
	}
	out.Words = strings.Join(words, " ")
	out.Match = strings.Join(match, " ")
	out.Dates = strings.Join(dates, " and ")
	return out
}

// token is a word of the search, or a "quoted phrase" with its quotes.
type token struct {
	raw    string
	quoted bool
}

func lex(q string) []token {
	var out []token
	for {
		q = strings.TrimLeftFunc(q, unicode.IsSpace)
		if q == "" {
			return out
		}
		if strings.HasPrefix(q, `"`) {
			end := strings.IndexByte(q[1:], '"')
			if end < 0 {
				return append(out, token{raw: q, quoted: true})
			}
			out = append(out, token{raw: q[:end+2], quoted: true})
			q = q[end+2:]
			continue
		}
		i := strings.IndexFunc(q, unicode.IsSpace)
		if i < 0 {
			i = len(q)
		}
		out = append(out, token{raw: q[:i]})
		q = q[i:]
	}
}

// word is a token as dates read it: lower case, without the comma or
// full stop after it.
func (t token) word() string {
	if t.quoted {
		return ""
	}
	return strings.ToLower(strings.TrimRight(t.raw, ",.;"))
}

// hashtag reads a #tag by twtxt's rules: letters, digits, _ and -, not
// ending in -. rest is what follows it in the token.
func hashtag(s string) (tag, rest string, ok bool) {
	if !strings.HasPrefix(s, "#") {
		return "", "", false
	}
	n := 1
	for n < len(s) {
		r, size := utf8.DecodeRuneInString(s[n:])
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
			break
		}
		n += size
	}
	tag = strings.TrimRight(s[1:n], "-")
	if tag == "" {
		return "", "", false
	}
	return tag, s[1+len(tag):], true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

func cutFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return "", false
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// Dates.

// span is a day, month or year: from start up to end.
type span struct {
	start, end time.Time
	label      string // "7 December 2025", "November 2024", "2024"
	day        bool
}

// dateClause is what one date of the search says: twts at or after since
// and before until (zero for open), read as label.
type dateClause struct {
	since, until time.Time
	label        string
}

// clause reads the date clause toks start with, and how many tokens it
// took: 0 if they don't start with one.
func clause(toks []token, o Options) (dateClause, int) {
	w := toks[0].word()
	switch w {
	case "since", "after", "before", "until", "till":
		s, n := date(toks[1:], o)
		if n == 0 {
			return dateClause{}, 0
		}
		c := dateClause{label: w + " " + s.label}
		switch w {
		case "since":
			c.since = s.start
		case "after":
			c.since = s.end
		case "before":
			c.until = s.start
		default:
			c.until, c.label = s.end, "until "+s.label
		}
		return c, 1 + n
	case "between":
		a, n := date(toks[1:], o)
		if n == 0 || 1+n >= len(toks) || toks[1+n].word() != "and" {
			return dateClause{}, 0
		}
		b, m := date(toks[2+n:], o)
		if m == 0 {
			return dateClause{}, 0
		}
		return between(a, b), 2 + n + m
	case "from", "on", "in", "during":
		if c, n := bare(toks[1:], o); n > 0 {
			return c, 1 + n
		}
		return dateClause{}, 0
	}
	return bare(toks, o)
}

// bare reads a date, or a range from one date to another.
func bare(toks []token, o Options) (dateClause, int) {
	a, n := date(toks, o)
	if n == 0 {
		return dateClause{}, 0
	}
	if n < len(toks) {
		switch toks[n].word() {
		case "to", "until", "till", "through", "thru", "-", "–", "—":
			if b, m := date(toks[n+1:], o); m > 0 {
				return between(a, b), n + 1 + m
			}
		}
	}
	on := "in "
	if a.day {
		on = "on "
	}
	return dateClause{since: a.start, until: a.end, label: on + a.label}, n
}

func between(a, b span) dateClause {
	if b.start.Before(a.start) {
		a, b = b, a
	}
	return dateClause{since: a.start, until: b.end, label: "from " + a.label + " to " + b.label}
}

var months = map[string]time.Month{
	"jan": 1, "january": 1, "feb": 2, "february": 2, "mar": 3, "march": 3,
	"apr": 4, "april": 4, "may": 5, "jun": 6, "june": 6, "jul": 7, "july": 7,
	"aug": 8, "august": 8, "sep": 9, "sept": 9, "september": 9,
	"oct": 10, "october": 10, "nov": 11, "november": 11, "dec": 12, "december": 12,
}

func month(w string) (time.Month, bool) {
	m, ok := months[strings.TrimSuffix(w, ".")]
	return m, ok
}

// dayOf reads a day of the month: 7 or 7th.
func dayOf(w string) (int, bool) {
	for _, suf := range []string{"st", "nd", "rd", "th"} {
		if s, ok := strings.CutSuffix(w, suf); ok {
			w = s
			break
		}
	}
	if len(w) == 0 || len(w) > 2 {
		return 0, false
	}
	d, err := strconv.Atoi(w)
	return d, err == nil && d >= 1 && d <= 31
}

// yearOf reads a year with four digits, from 1970 to 2099.
func yearOf(w string) (int, bool) {
	if len(w) != 4 {
		return 0, false
	}
	y, err := strconv.Atoi(w)
	return y, err == nil && y >= 1970 && y <= 2099
}

// date reads the date toks start with, and how many tokens it took: 0 if
// they don't start with one.
func date(toks []token, o Options) (span, int) {
	w := make([]string, 0, 4)
	for _, t := range toks {
		if len(w) == 4 || t.quoted {
			break
		}
		w = append(w, t.word())
	}
	at := func(i int) string {
		if i < len(w) {
			return w[i]
		}
		return ""
	}
	// The longest reading first, so "7 Dec 2025" is one date, not "7 Dec"
	// and a year.
	if d, ok := dayOf(at(0)); ok && at(1) == "of" {
		if m, ok := month(at(2)); ok {
			if y, ok := yearOf(at(3)); ok {
				return dayIn(y, m, d, o, 4)
			}
			return yearless(m, d, o, 3)
		}
	}
	if d, ok := dayOf(at(0)); ok {
		if m, ok := month(at(1)); ok {
			if y, ok := yearOf(at(2)); ok {
				return dayIn(y, m, d, o, 3)
			}
			return yearless(m, d, o, 2)
		}
	}
	if m, ok := month(at(0)); ok {
		if d, ok := dayOf(at(1)); ok {
			if y, ok := yearOf(at(2)); ok {
				return dayIn(y, m, d, o, 3)
			}
			return yearless(m, d, o, 2)
		}
		if y, ok := yearOf(at(1)); ok {
			return monthIn(y, m, o), 2
		}
	}
	if s, ok := oneWord(at(0), o); ok {
		return s, 1
	}
	return span{}, 0
}

// oneWord reads a date written as one word: 2024, 2025-12-07, 2024-11,
// 07-12-2025, 12/07/2025, 07.12.2025, 11/2024, 7-Dec-2025 or Dec-2025.
func oneWord(w string, o Options) (span, bool) {
	if w == "" {
		return span{}, false
	}
	if y, ok := yearOf(w); ok {
		start := time.Date(y, 1, 1, 0, 0, 0, 0, o.Loc)
		return span{start: start, end: time.Date(y+1, 1, 1, 0, 0, 0, 0, o.Loc), label: strconv.Itoa(y)}, true
	}
	parts := strings.FieldsFunc(w, func(r rune) bool { return r == '-' || r == '/' || r == '.' })
	if len(parts) < 2 || len(parts) > 3 {
		return span{}, false
	}
	dots := strings.Contains(w, ".")
	num := func(s string) (int, bool) {
		if len(s) == 0 || len(s) > 2 {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		return n, err == nil
	}
	if len(parts) == 3 {
		if y, ok := yearOf(parts[0]); ok { // 2025-12-07
			m, okm := num(parts[1])
			d, okd := num(parts[2])
			if okm && okd && m >= 1 && m <= 12 {
				s, n := dayIn(y, time.Month(m), d, o, 1)
				return s, n > 0
			}
			return span{}, false
		}
		y, ok := yearOf(parts[2])
		if !ok {
			return span{}, false
		}
		if m, ok := month(parts[1]); ok { // 7-Dec-2025
			if d, ok := num(parts[0]); ok {
				s, n := dayIn(y, m, d, o, 1)
				return s, n > 0
			}
			return span{}, false
		}
		a, oka := num(parts[0])
		b, okb := num(parts[1])
		if !oka || !okb {
			return span{}, false
		}
		d, m := b, a // 12/07/2025: month first
		if a > 12 || b <= 12 && o.DayFirst {
			d, m = a, b
		}
		if m < 1 || m > 12 {
			return span{}, false
		}
		s, n := dayIn(y, time.Month(m), d, o, 1)
		return s, n > 0
	}
	if dots {
		return span{}, false // 2024.11 and 11.2024 are more often versions
	}
	if y, ok := yearOf(parts[0]); ok { // 2024-11
		if m, ok := num(parts[1]); ok && m >= 1 && m <= 12 {
			return monthIn(y, time.Month(m), o), true
		}
		return span{}, false
	}
	y, ok := yearOf(parts[1])
	if !ok {
		return span{}, false
	}
	if m, ok := month(parts[0]); ok { // Dec-2025
		return monthIn(y, m, o), true
	}
	if m, ok := num(parts[0]); ok && m >= 1 && m <= 12 { // 11/2024
		return monthIn(y, time.Month(m), o), true
	}
	return span{}, false
}

// dayIn is a day, if the month has it, as n tokens.
func dayIn(y int, m time.Month, d int, o Options, n int) (span, int) {
	start := time.Date(y, m, d, 0, 0, 0, 0, o.Loc)
	if start.Day() != d || start.Month() != m {
		return span{}, 0 // 31 April
	}
	label := fmt.Sprintf("%s %d, %d", m, d, y)
	if o.DayFirst {
		label = fmt.Sprintf("%d %s %d", d, m, y)
	}
	return span{start: start, end: time.Date(y, m, d+1, 0, 0, 0, 0, o.Loc), label: label, day: true}, n
}

// yearless is the latest day of a month and day by now, as n tokens.
func yearless(m time.Month, d int, o Options, n int) (span, int) {
	for y := o.Now.Year(); y > o.Now.Year()-8; y-- {
		if s, k := dayIn(y, m, d, o, n); k > 0 && !s.start.After(o.Now) {
			return s, k
		}
	}
	return span{}, 0
}

func monthIn(y int, m time.Month, o Options) span {
	start := time.Date(y, m, 1, 0, 0, 0, 0, o.Loc)
	return span{start: start, end: time.Date(y, m+1, 1, 0, 0, 0, 0, o.Loc), label: fmt.Sprintf("%s %d", m, y)}
}
