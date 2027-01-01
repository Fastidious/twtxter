// Package spell checks the spelling of words and suggests others, with
// dictionaries in the format of Hunspell. British English comes with it.
package spell

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// The bundled dictionary is SCOWL's en_GB-ise, and common its most used
// words. Its licence is in README_en_GB-ise.txt, which comes with every
// release.
//
//go:generate go run ../tools/dictgen

var (
	//go:embed en_GB.aff
	bundledAff []byte
	//go:embed en_GB.dic.gz
	bundledDic []byte
	//go:embed en_GB.common.gz
	bundledCommon []byte
)

// Bundled is the language of the dictionary that comes with the package.
const Bundled = "en_GB"

// personalFile is the list of the words the user added, in the folder of
// their dictionaries.
const personalFile = "personal.txt"

// systemDirs is where systems keep the dictionaries they have packages of.
var systemDirs = []string{"/usr/share/hunspell", "/usr/local/share/hunspell", "/usr/share/myspell"}

// ours are words of twtxt and of everyday talk on the net that dictionaries
// lack.
var ours = strings.Fields(`twt twts twtxt twtxter
	afaik app apps async btw changelog config configs dev devs e-mail e-mails
	fwiw haha hehe imho imo lol ok repo repos tbh url urls wifi wiki wikis`)

// Speller checks words against one or more dictionaries: a word is right if
// it's in any of them. It's not safe for concurrent use.
type Speller struct {
	dicts    []*dict
	personal map[string]string // the user's words, by their lower case
	file     string            // the user's words
	checked  map[string]bool
}

// Load opens the dictionaries of languages, such as "en_GB" and "de_DE".
// Each is a pair of files, de_DE.aff and de_DE.dic, in dir; else it's the
// bundled one or the system's. The .aff can be missing, for a plain list of
// words. Those that can't be used are reported, and the rest still work.
func Load(dir string, languages []string) (*Speller, error) {
	s := &Speller{personal: map[string]string{}, checked: map[string]bool{}, file: filepath.Join(dir, personalFile)}
	for _, w := range ours {
		s.personal[w] = w
	}
	var errs []error
	for _, l := range languages {
		d, err := open(dir, l)
		if err != nil {
			errs = append(errs, fmt.Errorf("dictionary %q: %w", l, err))
			continue
		}
		s.dicts = append(s.dicts, d)
	}
	b, err := os.ReadFile(s.file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && l[0] != '#' {
			s.personal[strings.ToLower(plain(l))] = plain(l)
		}
	}
	return s, errors.Join(errs...)
}

var languageName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_.@-]*$`)

func open(dir, name string) (*dict, error) {
	if !languageName.MatchString(name) {
		return nil, errors.New("not the name of a language")
	}
	read := func(dir string) (*dict, error) {
		dic, err := os.ReadFile(filepath.Join(dir, name+".dic"))
		if err != nil {
			return nil, err
		}
		aff, err := os.ReadFile(filepath.Join(dir, name+".aff"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return parseDict(aff, dic)
	}
	d, err := read(dir)
	if !errors.Is(err, os.ErrNotExist) {
		return d, err
	}
	if name == Bundled {
		return openBundled()
	}
	for _, sys := range systemDirs {
		if d, err := read(sys); !errors.Is(err, os.ErrNotExist) {
			return d, err
		}
	}
	return nil, fmt.Errorf("there's no %s.dic in %s", name, dir)
}

func openBundled() (*dict, error) {
	dic, err := gunzip(bundledDic)
	if err != nil {
		return nil, err
	}
	common, err := gunzip(bundledCommon)
	if err != nil {
		return nil, err
	}
	d, err := parseDict(bundledAff, dic)
	if err != nil {
		return nil, err
	}
	// The most used words, an empty line and the next most used.
	d.common = map[string]int{}
	most, more, _ := strings.Cut(string(common), "\n\n")
	for _, w := range strings.Fields(more) {
		d.common[w] = 2
	}
	for _, w := range strings.Fields(most) {
		d.common[w] = 1
	}
	return d, nil
}

func gunzip(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// plain writes a word with the apostrophe dictionaries use.
func plain(w string) string { return strings.ReplaceAll(w, "’", "'") }

// Check reports whether word is spelled right, as far as the dictionaries
// can tell: a word in letters none of them has passes.
func (s *Speller) Check(word string) bool {
	word = plain(word)
	ok, seen := s.checked[word]
	if !seen {
		ok = s.check(word)
		s.checked[word] = ok
	}
	return ok
}

func (s *Speller) check(word string) bool {
	if s.isPersonal(word) {
		return true
	}
	known := false
	for _, d := range s.dicts {
		if !d.writes(word) {
			continue
		}
		known = true
		if d.check(word) {
			return true
		}
	}
	return !known
}

// isPersonal reports whether word is one the user added, in any case, or its
// possessive.
func (s *Speller) isPersonal(word string) bool {
	word = strings.ToLower(word)
	return s.personal[word] != "" || s.personal[strings.TrimSuffix(word, "'s")] != ""
}

// Suggest returns up to n words that may have been meant, the likeliest
// first, with a capital or in capitals if word is.
func (s *Speller) Suggest(word string, n int) []string {
	curly := strings.Contains(word, "’")
	word = plain(word)
	best := map[string]float64{}
	for _, d := range s.dicts {
		if !d.writes(word) {
			continue
		}
		for _, sg := range d.suggest(word) {
			if c, ok := best[sg.word]; !ok || sg.cost < c {
				best[sg.word] = sg.cost
			}
		}
	}
	lower := strings.ToLower(word)
	for l, w := range s.personal {
		if c := distance([]rune(lower), []rune(l)); c <= 1.1 {
			if old, ok := best[w]; !ok || c < old {
				best[w] = c
			}
		}
	}
	all := make([]suggestion, 0, len(best))
	for w, c := range best {
		all = append(all, suggestion{w, c})
	}
	sortSuggestions(all)

	first, rest := splitFirst(word)
	var out []string
	seen := map[string]bool{word: true}
	for _, sg := range all {
		w := sg.word
		if unicode.IsUpper(first) {
			if rest != "" && rest == strings.ToUpper(rest) {
				w = strings.ToUpper(w)
			} else {
				w = title(w)
			}
		}
		if curly {
			w = strings.ReplaceAll(w, "'", "’")
		}
		if seen[w] {
			continue
		}
		seen[w] = true
		if out = append(out, w); len(out) == n {
			break
		}
	}
	return out
}

// Add adds a word to the user's own, for good. It's right from then on even
// if it can't be written down, which is the error.
func (s *Speller) Add(word string) error {
	word = plain(word)
	s.personal[strings.ToLower(word)] = word
	s.checked = map[string]bool{}
	if err := os.MkdirAll(filepath.Dir(s.file), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.file, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	line := word + "\n"
	// The file may have been edited, and left without a newline at its end.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		end := make([]byte, 1)
		if _, err := f.ReadAt(end, st.Size()-1); err == nil && end[0] != '\n' {
			line = "\n" + line
		}
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}
