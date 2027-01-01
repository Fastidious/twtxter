package spell

import (
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// suggestion is a word that may have been meant; the cheaper, the likelier.
type suggestion struct {
	word string
	cost float64
}

// compoundTime is how long to look for compounds like a word. Taking apart
// every spelling near a long one can take a second.
const compoundTime = 100 * time.Millisecond

// maxCost is the cost of the last word worth suggesting: two mistakes.
const maxCost = 2.3

// suggest returns words like word, which is misspelled, the likeliest
// first. They're found in two ways: every spelling one mistake away is
// looked up, and the words that start like it are compared with it, which
// finds those further off.
func (d *dict) suggest(word string) []suggestion {
	if d.iconv != nil {
		word = d.iconv.Replace(word)
	}
	word = strings.ToLower(d.drop(word))
	if utf8.RuneCountInString(word) > 40 {
		return nil
	}
	s := search{d: d, word: []rune(word), found: map[string]float64{}}
	s.nearby(word, false)
	s.alike(s.word, nil)
	// "reccomend" is like "recommend", which may be in the dictionary as
	// "commend" and its prefix "re".
	done := map[[2]string]bool{}
	for n := 1; n <= min(d.maxPre, len(word)-1); n++ {
		for _, p := range d.prefixes[word[:n]] {
			if k := [2]string{p.add, p.strip}; !done[k] {
				done[k] = true
				s.alike([]rune(p.strip+word[n:]), p)
			}
		}
	}
	if len(s.found) == 0 && d.compounds() {
		s.until = time.Now().Add(compoundTime)
		s.nearby(word, true)
	}
	out := make([]suggestion, 0, len(s.found))
	for w, c := range s.found {
		out = append(out, suggestion{w, c})
	}
	sortSuggestions(out)
	return out
}

func sortSuggestions(s []suggestion) {
	sort.Slice(s, func(i, j int) bool {
		if s[i].cost != s[j].cost {
			return s[i].cost < s[j].cost
		}
		return s[i].word < s[j].word
	})
}

type search struct {
	d     *dict
	word  []rune // in lower case
	found map[string]float64
	until time.Time // when to stop looking for compounds
}

// add keeps a word of the dictionary, at the cost it was found at. Of
// equally near words the more used one is likelier.
func (s *search) add(w string, cost float64) {
	switch s.d.common[strings.ToLower(w)] {
	case 1:
		cost -= 0.35
	case 2:
		cost -= 0.2
	}
	if r, _ := splitFirst(w); unicode.IsUpper(r) && !strings.HasPrefix(w, "I'") {
		cost += 0.25 // a name
	}
	if cost > maxCost {
		return
	}
	if old, ok := s.found[w]; !ok || cost < old {
		s.found[w] = cost
	}
}

// try adds the spelling w, which is in lower case, if it's a word or a name.
func (s *search) try(w string, cost float64, compounds bool) {
	if compounds && time.Now().After(s.until) {
		return
	}
	if s.d.exact(w, false, compounds) == right {
		s.add(w, cost)
	} else if t := title(w); t != w && s.d.exact(t, false, compounds) == right {
		s.add(t, cost)
	}
}

// nearby looks up the spellings one mistake away from word.
func (s *search) nearby(word string, compounds bool) {
	try := func(w string) { s.try(w, distance(s.word, []rune(w)), compounds) }
	try(word) // a name without its capital
	for _, r := range s.d.rep {
		from, start := strings.CutPrefix(r[0], "^")
		from, end := strings.CutSuffix(from, "$")
		if from == "" {
			continue
		}
		for i := 0; i+len(from) <= len(word); i++ {
			if word[i:i+len(from)] != from || start && i > 0 || end && i+len(from) < len(word) {
				continue
			}
			w := word[:i] + r[1] + word[i+len(from):]
			if a, b, two := strings.Cut(w, " "); two {
				if s.d.exact(a, false, false) == right && s.d.exact(b, false, false) == right {
					s.add(w, 0.9)
				}
				continue
			}
			s.try(w, min(distance(s.word, []rune(w)), 1), compounds)
		}
	}
	r, letters := s.word, s.d.alphabet()
	for i := 0; i <= len(r); i++ {
		head, tail := string(r[:i]), r[i:]
		if len(tail) > 0 {
			try(head + string(tail[1:]))
		}
		if len(tail) > 1 {
			try(head + string(tail[1]) + string(tail[0]) + string(tail[2:]))
		}
		for _, l := range letters {
			try(head + string(l) + string(tail))
			if len(tail) > 0 && tail[0] != l {
				try(head + string(l) + string(tail[1:]))
			}
		}
		// Two words run together. Of one letter there are only a few.
		if i > 0 && len(tail) > 0 && !strings.ContainsAny(string(r[i-1:i+1]), "'-") {
			a, b := head, string(tail)
			one := func(w string) bool { return utf8.RuneCountInString(w) > 1 || s.d.common[w] == 1 }
			if one(a) && one(b) && s.d.exact(a, false, false) == right && s.d.exact(b, false, false) == right {
				cost := 1.15
				switch {
				case s.d.common[a] == 0 || s.d.common[b] == 0:
					cost = 1.7
				case i == 1 && s.d.common[b] == 1:
					cost = 0.5 // "alot"
				}
				s.add(a+" "+b, cost)
			}
		}
	}
}

// alphabet is the letters to try in place of others.
func (d *dict) alphabet() []rune {
	var out []rune
	for _, r := range d.try {
		if r = unicode.ToLower(r); (unicode.IsLetter(r) || r == '\'' || r == '-') && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 && len(d.letters) < 100 {
		for r := range d.letters {
			out = append(out, r)
		}
	}
	return out
}

// alike compares word with those that start with the same letter, or with
// its second one, and their forms. With pre, word has lost that prefix, and
// those it's compared with get it.
func (s *search) alike(word []rune, pre *affix) {
	n := len(word)
	if n < 4 {
		return // two mistakes in so short a word make it any other
	}
	starts := []rune{word[0]}
	if word[1] != word[0] {
		starts = append(starts, word[1])
	}
	compare := func(w string) {
		l := utf8.RuneCountInString(w)
		if l < n-2 || l > n+2 {
			return
		}
		if pre != nil {
			stem, ok := strings.CutPrefix(w, pre.strip)
			if !ok || !matchStart(w, pre.cond) {
				return
			}
			w = pre.add + stem
		}
		c := distance(s.word, []rune(strings.ToLower(w)))
		if c > maxCost+0.35 {
			return
		}
		if s.d.exact(w, false, false) == right {
			s.add(w, c)
		}
	}
	var prefix [3]rune
	copy(prefix[:], word)
	for _, st := range starts {
		for _, i := range s.d.byStart[st] {
			e := &s.d.entries[i]
			// A form is its entry with another ending, so an entry that
			// already starts differently in two letters of three is out.
			if !startsLike(e.word, prefix) {
				continue
			}
			compare(e.word)
			for _, f := range e.flags {
				for _, x := range s.d.suffixesOf[f] {
					if stem, ok := strings.CutSuffix(e.word, x.strip); ok && matchEnd(e.word, x.cond) {
						compare(stem + x.add)
					}
				}
			}
		}
	}
}

// startsLike reports whether at least two of the first three letters of w
// are among those of the prefix.
func startsLike(w string, prefix [3]rune) bool {
	n, i := 0, 0
	for _, r := range w {
		if i == 3 {
			break
		}
		i++
		if r = unicode.ToLower(r); r == prefix[0] || r == prefix[1] || r == prefix[2] {
			n++
		}
	}
	return n >= min(i, 2)
}

// distance is how far b is from a, in mistakes: letters left out, added,
// mistaken or swapped. Likely ones count for less.
func distance(a, b []rune) float64 {
	// Rows of the usual table: the one before last, the last and this one.
	w := len(b) + 1
	table := make([]float64, 3*w)
	before, last, row := table[:w], table[w:2*w], table[2*w:]
	for j := 1; j < w; j++ {
		last[j] = last[j-1] + gap(b, j-1)
	}
	for i := 1; i <= len(a); i++ {
		row[0] = last[0] + gap(a, i-1)
		for j := 1; j < w; j++ {
			c := last[j-1] + mistaken(a[i-1], b[j-1], i == 1 && j == 1)
			c = min(c, last[j]+gap(a, i-1), row[j-1]+gap(b, j-1))
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] && a[i-1] != a[i-2] {
				c = min(c, before[j-2]+0.7)
			}
			row[j] = c
		}
		before, last, row = last, row, before
	}
	return last[w-1]
}

// gap is the cost of the letter at i being there in only one of two words.
func gap(w []rune, i int) float64 {
	switch {
	case w[i] == '\'' || w[i] == '-':
		return 0.4
	case i > 0 && w[i] == w[i-1]:
		return 0.6 // doubled
	case i == 0:
		return 1.3
	case w[i] == 'h':
		return 0.85 // silent, as in "what"
	}
	return 1
}

// mistaken is the cost of writing a for b. first: where the words start,
// which people get right.
func mistaken(a, b rune, first bool) float64 {
	if a == b {
		return 0
	}
	if bare(a) == bare(b) {
		return 0.3 // an accent
	}
	c := 1.1
	switch {
	case strings.ContainsRune(vowels, a) && strings.ContainsRune(vowels, b):
		c = 0.85
	case adjacent(a, b):
		c = 0.95
	}
	if first {
		c += 0.3
	}
	return c
}

const vowels = "aeiouy"

// bare is a letter without its accent.
func bare(r rune) rune {
	if r < 0x80 {
		return r
	}
	b, _ := utf8.DecodeRuneInString(norm.NFD.String(string(r)))
	return b
}

// adjacent reports whether two letters are next to each other on a QWERTY
// keyboard.
func adjacent(a, b rune) bool {
	rows := [...]string{"qwertyuiop", "asdfghjkl", "zxcvbnm"}
	at := func(r rune) (row, col int) {
		for i, l := range rows {
			if c := strings.IndexRune(l, r); c >= 0 {
				return i, c
			}
		}
		return -9, -9
	}
	ra, ca := at(a)
	rb, cb := at(b)
	if ra < 0 || rb < 0 {
		return false
	}
	return ra == rb && (ca-cb == 1 || cb-ca == 1) ||
		ra-rb == 1 && (cb == ca || cb == ca+1) || rb-ra == 1 && (ca == cb || ca == cb+1)
}
