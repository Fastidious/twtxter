package spell

import (
	"bufio"
	"bytes"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// entry is a word of a dictionary. Words with the same spelling, each with
// flags of its own, are linked by next (an index, or -1).
type entry struct {
	word  string
	flags []flag
	next  int32
}

// dict is a dictionary in Hunspell's format: an .aff file of rules and a
// .dic file of words.
type dict struct {
	*affixes
	entries []entry
	index   map[string]int32
	byStart map[rune][]int32 // entries by their first letter, for suggestions
	letters map[rune]bool    // the letters its words are written in
	common  map[string]int   // the most used words: 1, or 2 for the rest of them
}

// parseDict reads a dictionary. Without an .aff file the .dic is a plain
// list of words, in UTF-8.
func parseDict(aff, dic []byte) (*dict, error) {
	a := newAffixes()
	if aff != nil {
		var err error
		if a, err = parseAffixes(aff); err != nil {
			return nil, err
		}
	}
	d := &dict{affixes: a, index: map[string]int32{}, byStart: map[rune][]int32{}, letters: map[rune]bool{}}
	known := map[string][]flag{} // most flag sets are shared by many words
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(dic, []byte("\xef\xbb\xbf"))))
	sc.Buffer(nil, 1<<20)
	for first := true; sc.Scan(); first = false {
		l := strings.TrimRight(a.decode(sc.Bytes()), " \r")
		if first && strings.Trim(l, "0123456789 \t") == "" {
			continue // how many words there are
		}
		if l == "" || l[0] == '#' || l[0] == '\t' {
			continue
		}
		// What follows a tab, or a space and "po:" or the like, describes
		// the word.
		l, _, _ = strings.Cut(l, "\t")
		if i := strings.IndexByte(l, ' '); i > 0 && len(l) > i+3 && l[i+3] == ':' {
			l = l[:i]
		}
		word, fl := cutFlags(l)
		word = a.drop(word)
		if word == "" {
			continue
		}
		fs, ok := known[fl]
		if !ok {
			fs = a.flags(fl)
			known[fl] = fs
		}
		n := int32(len(d.entries))
		next := int32(-1)
		if at, ok := d.index[word]; ok {
			next = at
		}
		d.entries = append(d.entries, entry{word, fs, next})
		d.index[word] = n
		for i, r := range word {
			if unicode.IsLetter(r) {
				r = unicode.ToLower(r)
				d.letters[r] = true
				if i == 0 {
					d.byStart[r] = append(d.byStart[r], n)
				}
			}
		}
	}
	// A short list may not have every letter of the alphabet it's written in.
	for r := range d.letters {
		if r <= 'z' {
			for l := 'a'; l <= 'z'; l++ {
				d.letters[l] = true
			}
			break
		}
	}
	return d, sc.Err()
}

// cutFlags splits "word/FLAGS"; "\/" is a slash in the word.
func cutFlags(l string) (word, flags string) {
	for i := 1; i < len(l); i++ {
		if l[i] == '/' && l[i-1] != '\\' {
			return strings.ReplaceAll(l[:i], `\/`, "/"), strings.TrimSpace(l[i+1:])
		}
	}
	return strings.ReplaceAll(l, `\/`, "/"), ""
}

func has(fs []flag, f flag) bool { return f != 0 && slices.Contains(fs, f) }

// form is a way a word comes from the dictionary: an entry and the affixes
// it takes. inner is the suffix below suf, when there are two.
type form struct {
	e               *entry
	pre, suf, inner *affix
}

// has reports whether the entry or one of its affixes carries a flag.
func (f form) has(fl flag) bool {
	if has(f.e.flags, fl) {
		return true
	}
	for _, x := range []*affix{f.pre, f.suf, f.inner} {
		if x != nil && has(x.cont, fl) {
			return true
		}
	}
	return false
}

// takes reports whether the entry or the other affixes of the form allow x.
func takes(x *affix, e *entry, others ...*affix) bool {
	if has(e.flags, x.flag) {
		return true
	}
	for _, o := range others {
		if o != nil && has(o.cont, x.flag) {
			return true
		}
	}
	return false
}

// forms finds the ways word comes from the dictionary, until ok takes one.
func (d *dict) forms(word string, ok func(form) bool) bool {
	each := func(stem string, fn func(*entry) bool) bool {
		i, found := d.index[stem]
		if !found {
			return false
		}
		for ; i >= 0; i = d.entries[i].next {
			if fn(&d.entries[i]) {
				return true
			}
		}
		return false
	}
	try := func(f form) bool {
		// The two halves of a circumfix ("ge…t") only go together.
		if d.circumfix != 0 {
			p := f.pre != nil && has(f.pre.cont, d.circumfix)
			s := f.suf != nil && has(f.suf.cont, d.circumfix) || f.inner != nil && has(f.inner.cont, d.circumfix)
			if p != s {
				return false
			}
		}
		if d.needAffix != 0 && d.needsMore(f) {
			return false
		}
		return ok(f)
	}
	// withSuffixes tries stem, which has lost the prefix pre (or none).
	withSuffixes := func(stem string, pre *affix) bool {
		if pre != nil && each(stem, func(e *entry) bool {
			return takes(pre, e) && try(form{e: e, pre: pre})
		}) {
			return true
		}
		return d.unsuffix(stem, func(s1 string, suf *affix) bool {
			if pre != nil && !(pre.cross && suf.cross) {
				return false
			}
			if each(s1, func(e *entry) bool {
				return takes(suf, e, pre) && (pre == nil || takes(pre, e, suf)) &&
					try(form{e: e, pre: pre, suf: suf})
			}) {
				return true
			}
			return d.unsuffix(s1, func(s2 string, inner *affix) bool {
				return has(inner.cont, suf.flag) && (pre == nil || inner.cross) && each(s2, func(e *entry) bool {
					return takes(inner, e, pre) && (pre == nil || takes(pre, e, suf, inner)) &&
						try(form{e: e, pre: pre, suf: suf, inner: inner})
				})
			})
		})
	}
	if each(word, func(e *entry) bool { return try(form{e: e}) }) || withSuffixes(word, nil) {
		return true
	}
	for n := 0; n <= min(d.maxPre, len(word)); n++ {
		for _, p := range d.prefixes[word[:n]] {
			rest := word[n:]
			if rest == "" && !d.fullStrip {
				continue
			}
			if stem := p.strip + rest; matchStart(stem, p.cond) && withSuffixes(stem, p) {
				return true
			}
		}
	}
	return false
}

// needsMore reports whether a form isn't a word yet: its entry, or its
// outermost affix, needs another affix.
func (d *dict) needsMore(f form) bool {
	if f.pre == nil && f.suf == nil {
		return has(f.e.flags, d.needAffix)
	}
	p := f.pre == nil || has(f.pre.cont, d.needAffix)
	s := f.suf == nil || has(f.suf.cont, d.needAffix)
	return p && s
}

// unsuffix takes each suffix that word can end with off it.
func (d *dict) unsuffix(word string, fn func(stem string, x *affix) bool) bool {
	for n := 0; n <= min(d.maxSuf, len(word)); n++ {
		rest := word[:len(word)-n]
		if rest == "" && !d.fullStrip {
			break
		}
		for _, x := range d.suffixes[word[len(rest):]] {
			if stem := rest + x.strip; matchEnd(stem, x.cond) && fn(stem, x) {
				return true
			}
		}
	}
	return false
}

// verdict is what a dictionary makes of a spelling.
type verdict int

const (
	wrong verdict = iota
	right
	unmentionable // right, but not to be suggested
)

// exact looks up word as it's written, upper and lower case included.
// varied: the text has it in another case. compounds: also as one.
func (d *dict) exact(word string, varied, compounds bool) verdict {
	// A forbidden word is wrong even when its parts make a right one.
	for i, ok := d.index[word]; ok && i >= 0; i = d.entries[i].next {
		if has(d.entries[i].flags, d.forbidden) {
			return wrong
		}
	}
	v := wrong
	d.forms(word, func(f form) bool {
		if f.has(d.onlyInCompound) || f.has(d.forbidden) || varied && f.has(d.keepCase) {
			return false
		}
		v = right
		if f.has(d.noSuggest) {
			v = unmentionable
		}
		return true
	})
	if v == wrong && compounds && d.compounds() && d.isCompound(word) {
		v = right
	}
	return v
}

// compounds reports whether the dictionary's words join up into others.
func (d *dict) compounds() bool {
	return d.compound != 0 || d.compoundBegin != 0 || d.compoundEnd != 0 || len(d.compoundRules) > 0
}

// maxCompound is the longest word, in bytes, to take apart.
const maxCompound = 100

func (d *dict) isCompound(word string) bool {
	if len(word) > maxCompound {
		return false
	}
	if d.compound != 0 || d.compoundBegin != 0 || d.compoundEnd != 0 {
		if d.joins(word, "", map[string]bool{}) {
			return true
		}
	}
	for _, rule := range d.compoundRules {
		if d.follows(word, rule, 0) {
			return true
		}
	}
	return false
}

// joins reports whether rest, which follows the part prev of a compound
// (none at the start), is made of parts that go there. failed remembers
// what was tried: a compound can be taken apart in many ways.
func (d *dict) joins(rest, prev string, failed map[string]bool) bool {
	key := prev + "\x00" + rest
	if failed[key] {
		return false
	}
	if prev != "" && utf8.RuneCountInString(rest) >= d.compoundMin && d.fits(prev, rest) && d.part(rest, d.compoundEnd, false, true) {
		return true
	}
	here := d.compoundMiddle
	if prev == "" {
		here = d.compoundBegin
	}
	n := 0
	for i := range rest {
		if n >= d.compoundMin && utf8.RuneCountInString(rest[i:]) >= d.compoundMin {
			if p := rest[:i]; (prev == "" || d.fits(prev, p)) && d.part(p, here, prev == "", false) && d.joins(rest[i:], p, failed) {
				return true
			}
		}
		n++
	}
	failed[key] = true
	return false
}

// part reports whether p can be a part of a compound in the place at stands
// for. Affixes belong at its two ends, unless they say otherwise.
func (d *dict) part(p string, at flag, first, last bool) bool {
	return d.forms(p, func(f form) bool {
		if f.has(d.forbidden) || !f.has(d.compound) && !f.has(at) {
			return false
		}
		inside := func(x *affix) bool {
			return x == nil || has(x.cont, d.compoundPermit) || has(x.cont, d.compound) || has(x.cont, at)
		}
		return (first || inside(f.pre)) && (last || inside(f.suf))
	})
}

// fits reports whether two parts of a compound may meet.
func (d *dict) fits(a, b string) bool {
	if d.checkDup && a == b {
		return false
	}
	l, n := utf8.DecodeLastRuneInString(a)
	r, m := utf8.DecodeRuneInString(b)
	if d.checkCase && (unicode.IsUpper(l) || unicode.IsUpper(r)) && l != '-' && r != '-' {
		return false
	}
	if d.checkTriple && l == r {
		l2, _ := utf8.DecodeLastRuneInString(a[:len(a)-n])
		r2, _ := utf8.DecodeRuneInString(b[m:])
		if l2 == l || r2 == r {
			return false
		}
	}
	return true
}

// follows reports whether rest is made of words with the flags of rule, one
// after another. parts is how many came before.
func (d *dict) follows(rest string, rule []ruleItem, parts int) bool {
	if rest == "" {
		for _, it := range rule {
			if it.op == 0 {
				return false
			}
		}
		return parts > 1
	}
	if len(rule) == 0 {
		return false
	}
	it := rule[0]
	if it.op != 0 && d.follows(rest, rule[1:], parts) {
		return true
	}
	next := rule[1:]
	if it.op == '*' {
		next = rule
	}
	for end := 1; end <= len(rest); end++ {
		for i, ok := d.index[rest[:end]]; ok && i >= 0; i = d.entries[i].next {
			if has(d.entries[i].flags, it.flag) && d.follows(rest[end:], next, parts+1) {
				return true
			}
		}
	}
	return false
}

// check looks up a word of a text: a dictionary's "word" is also "Word" at
// the start of a sentence, and either is "WORD" in capitals.
func (d *dict) check(word string) bool {
	if d.iconv != nil {
		word = d.iconv.Replace(word)
	}
	word = d.drop(word)
	if d.exact(word, false, true) != wrong {
		return true
	}
	first, rest := splitFirst(word)
	if !unicode.IsUpper(first) {
		return false
	}
	lower := strings.ToLower(word)
	switch {
	case rest == strings.ToLower(rest):
		return d.exact(lower, true, true) != wrong
	case rest == strings.ToUpper(rest):
		return d.exact(lower, true, true) != wrong || d.exact(title(lower), true, true) != wrong
	}
	return false
}

// writes reports whether the dictionary's language has all the letters of
// word. One without has nothing to say about it.
func (d *dict) writes(word string) bool {
	for _, r := range word {
		if unicode.IsLetter(r) && !d.letters[unicode.ToLower(r)] {
			return false
		}
	}
	return true
}

func splitFirst(s string) (rune, string) {
	r, n := utf8.DecodeRuneInString(s)
	return r, s[n:]
}

// title writes a word with a capital.
func title(s string) string {
	r, rest := splitFirst(s)
	return string(unicode.ToTitle(r)) + rest
}
