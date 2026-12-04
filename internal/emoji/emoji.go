// Package emoji looks up emoji by shortcode (":tada:" is 🎉), using the
// shortcodes GitHub and Slack made familiar, from GitHub's gemoji.
package emoji

import (
	_ "embed"
	"strings"
	"sync"
)

//go:generate go run ../../tools/emojigen -out gemoji.txt

//go:embed gemoji.txt
var data string

// Emoji is an emoji with its name and shortcodes (without colons).
type Emoji struct {
	Char  string
	Name  string
	Codes []string
}

// Match is an emoji found by Search, with the shortcode that matched.
type Match struct {
	Emoji
	Code string
}

var all = sync.OnceValue(func() []Emoji {
	var out []Emoji
	for _, l := range strings.Split(data, "\n") {
		if l == "" || l[0] == '#' {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) != 3 {
			continue
		}
		out = append(out, Emoji{Char: f[0], Name: f[1], Codes: strings.Fields(f[2])})
	}
	return out
})

// All returns every emoji, in Unicode's order.
func All() []Emoji { return all() }

var byCode = sync.OnceValue(func() map[string]Emoji {
	m := map[string]Emoji{}
	for _, e := range all() {
		for _, c := range e.Codes {
			m[c] = e
		}
	}
	return m
})

// Lookup returns the emoji whose shortcode is code, ignoring case.
func Lookup(code string) (Emoji, bool) {
	e, ok := byCode()[strings.ToLower(code)]
	return e, ok
}

// Search returns the emoji with a shortcode that starts with q, or with a
// word in it that does (":heart" finds :broken_heart:), ignoring case. A
// shortcode equal to q comes first, then those starting with it, then those
// with a word starting with it, each in Unicode's order (faces first).
func Search(q string) []Match {
	q = strings.ToLower(q)
	if q == "" {
		return nil
	}
	const (
		exact = iota
		prefix
		word
		none
	)
	var ranked [none][]Match
	for _, e := range all() {
		best, code := none, ""
		for _, c := range e.Codes {
			r := none
			switch {
			case c == q:
				r = exact
			case strings.HasPrefix(c, q):
				r = prefix
			case wordPrefix(c, q):
				r = word
			}
			if r < best {
				best, code = r, c
			}
		}
		if best < none {
			ranked[best] = append(ranked[best], Match{Emoji: e, Code: code})
		}
	}
	return append(append(ranked[exact], ranked[prefix]...), ranked[word]...)
}

// wordPrefix reports whether a word of code after its first, words being
// separated by "_" or "-", starts with q.
func wordPrefix(code, q string) bool {
	for i := 0; i < len(code); i++ {
		if (code[i] == '_' || code[i] == '-') && strings.HasPrefix(code[i+1:], q) {
			return true
		}
	}
	return false
}
