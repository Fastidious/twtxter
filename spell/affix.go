package spell

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// flag marks what a word of a dictionary can take or do. How flags are
// written depends on the dictionary: a character, two, or a number.
type flag uint32

type flagKind int

const (
	flagChar flagKind = iota
	flagLong
	flagNum
)

// affix is one way to turn a stem into a form: take strip off its end (or
// start, for a prefix), if it matches cond there, and put add in place.
type affix struct {
	flag       flag
	strip, add string
	cond       []class
	cross      bool   // goes together with an affix at the other end
	cont       []flag // what the form can take or do in turn
}

// class is one character of a condition: "a", "." or "[^aeiou]".
type class struct {
	set string // "" is any character
	not bool
}

func (c class) match(r rune) bool {
	return c.set == "" || strings.ContainsRune(c.set, r) != c.not
}

func parseCond(s string) []class {
	if s == "." {
		return nil
	}
	var out []class
	for s != "" {
		if s[0] == '[' {
			if end := strings.IndexByte(s, ']'); end > 0 {
				set, not := strings.CutPrefix(s[1:end], "^")
				out = append(out, class{set, not})
				s = s[end+1:]
				continue
			}
		}
		r, n := utf8.DecodeRuneInString(s)
		if r == '.' {
			out = append(out, class{})
		} else {
			out = append(out, class{set: s[:n]})
		}
		s = s[n:]
	}
	return out
}

// matchEnd reports whether stem ends with what cond asks for.
func matchEnd(stem string, cond []class) bool {
	for i := len(cond) - 1; i >= 0; i-- {
		r, n := utf8.DecodeLastRuneInString(stem)
		if n == 0 || !cond[i].match(r) {
			return false
		}
		stem = stem[:len(stem)-n]
	}
	return true
}

// matchStart reports whether stem starts with what cond asks for.
func matchStart(stem string, cond []class) bool {
	for _, c := range cond {
		r, n := utf8.DecodeRuneInString(stem)
		if n == 0 || !c.match(r) {
			return false
		}
		stem = stem[n:]
	}
	return true
}

// ruleItem is a flag of a COMPOUNDRULE, followed by "*", "?" or nothing (0).
type ruleItem struct {
	flag flag
	op   byte
}

// affixes is an .aff file: the rules its .dic's flags stand for.
type affixes struct {
	decode func([]byte) string
	kind   flagKind
	alias  [][]flag // AF: numbers in the place of flags

	prefixes, suffixes map[string][]*affix // by what they add
	suffixesOf         map[flag][]*affix
	maxPre, maxSuf     int // the longest add, in bytes
	fullStrip          bool

	needAffix, forbidden, noSuggest, onlyInCompound, keepCase, circumfix flag

	compound, compoundBegin, compoundMiddle, compoundEnd, compoundPermit flag
	compoundMin                                                          int
	compoundRules                                                        [][]ruleItem
	checkCase, checkDup, checkTriple                                     bool

	rep    [][2]string // common mistakes and what was meant
	try    string      // letters to try in suggestions, the likeliest first
	iconv  *strings.Replacer
	ignore string
}

// encodings are those dictionaries are written in, by the names they use.
var encodings = map[string]*charmap.Charmap{
	"ISO8859-1": charmap.ISO8859_1, "ISO8859-2": charmap.ISO8859_2,
	"ISO8859-3": charmap.ISO8859_3, "ISO8859-4": charmap.ISO8859_4,
	"ISO8859-5": charmap.ISO8859_5, "ISO8859-6": charmap.ISO8859_6,
	"ISO8859-7": charmap.ISO8859_7, "ISO8859-8": charmap.ISO8859_8,
	"ISO8859-9": charmap.ISO8859_9, "ISO8859-10": charmap.ISO8859_10,
	"ISO8859-13": charmap.ISO8859_13, "ISO8859-14": charmap.ISO8859_14,
	"ISO8859-15": charmap.ISO8859_15, "ISO8859-16": charmap.ISO8859_16,
	"KOI8-R": charmap.KOI8R, "KOI8-U": charmap.KOI8U,
	"CP1250": charmap.Windows1250, "CP1251": charmap.Windows1251,
	"CP1252": charmap.Windows1252, "CP1253": charmap.Windows1253,
	"CP1254": charmap.Windows1254, "CP1255": charmap.Windows1255,
	"CP1256": charmap.Windows1256, "CP1257": charmap.Windows1257,
	"CP1258": charmap.Windows1258, "TIS620-2533": charmap.Windows874,
}

func decoder(name string) (func([]byte) string, error) {
	n := strings.ToUpper(name)
	n = strings.TrimPrefix(n, "MICROSOFT-")
	n = strings.Replace(n, "WINDOWS-", "CP", 1)
	n = strings.Replace(n, "ISO-8859", "ISO8859", 1)
	if n == "UTF-8" || n == "UTF8" {
		return func(b []byte) string { return string(b) }, nil
	}
	cm, ok := encodings[n]
	if !ok {
		return nil, fmt.Errorf("unknown encoding %q: convert it to UTF-8", name)
	}
	return func(b []byte) string {
		s, _ := cm.NewDecoder().Bytes(b)
		return string(s)
	}, nil
}

func newAffixes() *affixes {
	return &affixes{
		decode:      func(b []byte) string { return string(b) },
		prefixes:    map[string][]*affix{},
		suffixes:    map[string][]*affix{},
		suffixesOf:  map[flag][]*affix{},
		compoundMin: 3,
	}
}

// flags reads the flags of a word or an affix.
func (a *affixes) flags(s string) []flag {
	if s == "" {
		return nil
	}
	if a.alias != nil {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= len(a.alias) {
			return a.alias[n-1]
		}
	}
	return a.rawFlags(s)
}

func (a *affixes) rawFlags(s string) []flag {
	var out []flag
	switch a.kind {
	case flagNum:
		for _, f := range strings.Split(s, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
				out = append(out, flag(n))
			}
		}
	case flagLong:
		r := []rune(s)
		for i := 0; i+1 < len(r); i += 2 {
			out = append(out, flag(r[i])<<16|flag(r[i+1]))
		}
	default:
		for _, r := range s {
			out = append(out, flag(r))
		}
	}
	return out
}

func (a *affixes) flag(s string) flag {
	if f := a.rawFlags(s); len(f) > 0 {
		return f[0]
	}
	return 0
}

// rule reads a COMPOUNDRULE: "n*1t", or "(aa)(bb)*" with longer flags.
func (a *affixes) rule(s string) []ruleItem {
	var out []ruleItem
	for s != "" {
		var name string
		if s[0] == '(' && strings.IndexByte(s, ')') > 0 {
			end := strings.IndexByte(s, ')')
			name, s = s[1:end], s[end+1:]
		} else {
			_, n := utf8.DecodeRuneInString(s)
			name, s = s[:n], s[n:]
		}
		it := ruleItem{flag: a.flag(name)}
		if s != "" && (s[0] == '*' || s[0] == '?') {
			it.op, s = s[0], s[1:]
		}
		out = append(out, it)
	}
	return out
}

// parseAffixes reads an .aff file. What it doesn't know it leaves out: that
// only makes the dictionary stricter, or its suggestions poorer.
func parseAffixes(b []byte) (*affixes, error) {
	a := newAffixes()
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	lines := func(fn func(f []string) error) error {
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			f := strings.Fields(a.decode(sc.Bytes()))
			if len(f) < 2 && !(len(f) == 1 && isSwitch(f[0])) || f[0][0] == '#' {
				continue
			}
			if err := fn(f); err != nil {
				return err
			}
		}
		return sc.Err()
	}
	// How the rest is written comes first, wherever it stands in the file.
	err := lines(func(f []string) (err error) {
		switch f[0] {
		case "SET":
			a.decode, err = decoder(f[1])
		case "FLAG":
			switch strings.ToLower(f[1]) {
			case "long":
				a.kind = flagLong
			case "num":
				a.kind = flagNum
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}

	named := map[string]*flag{
		"NEEDAFFIX": &a.needAffix, "PSEUDOROOT": &a.needAffix,
		"FORBIDDENWORD": &a.forbidden, "NOSUGGEST": &a.noSuggest,
		"ONLYINCOMPOUND": &a.onlyInCompound, "KEEPCASE": &a.keepCase,
		"CIRCUMFIX": &a.circumfix, "COMPOUNDFLAG": &a.compound,
		"COMPOUNDBEGIN": &a.compoundBegin, "COMPOUNDMIDDLE": &a.compoundMiddle,
		"COMPOUNDEND": &a.compoundEnd, "COMPOUNDLAST": &a.compoundEnd,
		"COMPOUNDPERMITFLAG": &a.compoundPermit,
	}
	crosses := map[string]bool{} // "SFX A": whether it takes an affix at the other end
	seen := map[string]bool{}    // tables whose first line, a count, was read
	var iconv []string
	err = lines(func(f []string) error {
		if p, ok := named[f[0]]; ok {
			*p = a.flag(f[1])
			return nil
		}
		switch f[0] {
		case "AF", "REP", "ICONV", "COMPOUNDRULE":
			if !seen[f[0]] {
				seen[f[0]] = true
				return nil
			}
		}
		switch f[0] {
		case "AF":
			a.alias = append(a.alias, a.rawFlags(f[1]))
		case "TRY":
			a.try = f[1]
		case "IGNORE":
			a.ignore = f[1]
		case "FULLSTRIP":
			a.fullStrip = true
		case "CHECKCOMPOUNDCASE":
			a.checkCase = true
		case "CHECKCOMPOUNDDUP":
			a.checkDup = true
		case "CHECKCOMPOUNDTRIPLE":
			a.checkTriple = true
		case "COMPOUNDMIN":
			if n, err := strconv.Atoi(f[1]); err == nil {
				a.compoundMin = max(n, 1)
			}
		case "COMPOUNDRULE":
			a.compoundRules = append(a.compoundRules, a.rule(f[1]))
		case "REP":
			if len(f) >= 3 && f[2][0] != '#' {
				a.rep = append(a.rep, [2]string{f[1], strings.ReplaceAll(f[2], "_", " ")})
			}
		case "ICONV":
			if len(f) >= 3 {
				iconv = append(iconv, f[1], f[2])
			}
		case "PFX", "SFX":
			id := f[0] + " " + f[1]
			if _, ok := crosses[id]; !ok {
				crosses[id] = len(f) > 2 && f[2] == "Y"
				return nil
			}
			if len(f) < 4 {
				return nil
			}
			a.addAffix(f, crosses[id])
		}
		return nil
	})
	if len(iconv) > 0 {
		a.iconv = strings.NewReplacer(iconv...)
	}
	return a, err
}

// isSwitch reports whether an option of an .aff file has no value.
func isSwitch(s string) bool {
	return s == "FULLSTRIP" || strings.HasPrefix(s, "CHECKCOMPOUND")
}

// addAffix adds a line of a PFX or SFX table: "SFX D y ied/S [^aeiou]y".
func (a *affixes) addAffix(f []string, cross bool) {
	x := &affix{flag: a.flag(f[1]), strip: f[2], cross: cross}
	if x.strip == "0" {
		x.strip = ""
	}
	add, cont, _ := strings.Cut(f[3], "/")
	if add != "0" {
		x.add = a.drop(add)
	}
	x.cont = a.flags(cont)
	if len(f) > 4 && f[4][0] != '#' {
		x.cond = parseCond(f[4])
	}
	if f[0] == "PFX" {
		a.prefixes[x.add] = append(a.prefixes[x.add], x)
		a.maxPre = max(a.maxPre, len(x.add))
		return
	}
	a.suffixes[x.add] = append(a.suffixes[x.add], x)
	a.maxSuf = max(a.maxSuf, len(x.add))
	a.suffixesOf[x.flag] = append(a.suffixesOf[x.flag], x)
}

// drop leaves out the characters a dictionary ignores, such as the vowel
// marks of Arabic.
func (a *affixes) drop(s string) string {
	if a.ignore == "" {
		return s
	}
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(a.ignore, r) {
			return -1
		}
		return r
	}, s)
}
