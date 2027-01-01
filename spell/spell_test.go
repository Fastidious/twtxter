package spell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func load(t *testing.T, dir string, languages ...string) *Speller {
	t.Helper()
	s, err := Load(dir, languages)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// checkWords tests words that are right and words that aren't.
func checkWords(t *testing.T, s *Speller, right, wrong string) {
	t.Helper()
	for _, w := range strings.Fields(right) {
		if !s.Check(w) {
			t.Errorf("%q should be right", w)
		}
	}
	for _, w := range strings.Fields(wrong) {
		if s.Check(w) {
			t.Errorf("%q should be wrong", w)
		}
	}
}

func TestBritishEnglish(t *testing.T) {
	s := load(t, t.TempDir(), Bundled)
	checkWords(t, s,
		"colour Colour COLOUR organise realised unhappily don't don’t John's London LONDON café emoji twts Twtxt I'm repo naïve",
		"color organize realizd dont london Messagess teh paris wich")
	// Letters English doesn't use: it can't tell.
	checkWords(t, s, "привет 你好 γειά", "")
}

func TestSuggest(t *testing.T) {
	s := load(t, t.TempDir(), Bundled)
	for _, tc := range []struct{ word, want string }{
		{"Messagess", "Messages"},
		{"teh", "the"},
		{"Teh", "The"},
		{"TEH", "THE"},
		{"wich", "which"},
		{"recieve", "receive"},
		{"definately", "definitely"},
		{"color", "colour"},
		{"london", "London"},
		{"didnt", "didn't"},
		{"wouldn’", "wouldn’t"},
		{"alot", "a lot"},
		{"reccomend", "recommend"}, // "re" and "commend" in the dictionary
		{"langauge", "language"},
	} {
		got := s.Suggest(tc.word, 5)
		if len(got) == 0 || got[0] != tc.want {
			t.Errorf("suggestions for %q = %q, want %q first", tc.word, got, tc.want)
		}
		if len(got) > 5 || slices.Contains(got, tc.word) {
			t.Errorf("suggestions for %q = %q", tc.word, got)
		}
	}
	if got := s.Suggest("xqzvkjqx", 5); len(got) != 0 {
		t.Errorf("suggestions for nonsense = %q", got)
	}
	for _, w := range []string{"", "x", "'", strings.Repeat("ab", 500)} {
		s.Check(w)
		s.Suggest(w, 5)
	}
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The user's own dictionaries: with rules, in an old encoding, with
// compounds and as a plain list of words.
func TestOwnDictionaries(t *testing.T) {
	dir := t.TempDir()
	latin1, err := charmap.ISO8859_1.NewEncoder().String(`SET ISO8859-1
TRY esianrtolcdugmphbyfvkwäüö
FLAG num
NEEDAFFIX 1
CIRCUMFIX 2
FORBIDDENWORD 3
COMPOUNDBEGIN 10
COMPOUNDEND 11
ONLYINCOMPOUND 12
COMPOUNDPERMITFLAG 13
COMPOUNDMIN 2

PFX 20 Y 1
PFX 20 0 ge/2 .

SFX 20 Y 1
SFX 20 en t/2 en

SFX 21 Y 2
SFX 21 0 er/22,13 [^e]
SFX 21 0 r/22 e

SFX 22 Y 1
SFX 22 0 n .
`)
	if err != nil {
		t.Fatal(err)
	}
	dic, _ := charmap.ISO8859_1.NewEncoder().String("9\nspielen/20\nKind/21,10\ngarten/11,12\nTür/10\nGarten\nStamm/1,21\nschloss/11,12\nSchloss\nTürgarten/3\n")
	write(t, dir, "xx_XX.aff", latin1)
	write(t, dir, "xx_XX.dic", dic)
	write(t, dir, "plain.dic", "foo\nbar\n")

	s := load(t, dir, "xx_XX")
	checkWords(t, s,
		"spielen gespielt Kind Kinder Kindern Kindergarten Stammer Türschloss TÜRSCHLOSS Garten",
		"spielt gespielen Stamm garten Gartenkind Türgarten kindergarten Tuerschloss foo")
	if got := s.Suggest("Turschloss", 5); !slices.Contains(got, "Türschloss") {
		t.Errorf("suggestions for a compound = %q", got)
	}

	// Two at once: a word is right if either has it.
	s = load(t, dir, Bundled, "plain")
	checkWords(t, s, "foo colour Bar", "fooo Kindern")

	// A dictionary of the user's stands in for the bundled one.
	write(t, dir, "en_GB.dic", "only\n")
	checkWords(t, load(t, dir, "en_GB"), "only", "colour")
}

func TestMissingDictionary(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "bad.aff", "SET EBCDIC\n")
	write(t, dir, "bad.dic", "foo\n")
	s, err := Load(dir, []string{"tlh_QO", "../en_GB", "bad", Bundled})
	if err == nil {
		t.Fatal("no error for missing dictionaries")
	}
	for _, want := range []string{"no tlh_QO.dic in " + dir, `"../en_GB": not the name`, "EBCDIC"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error doesn't say %q: %v", want, err)
		}
	}
	checkWords(t, s, "colour", "teh")
	// With none at all, nothing is wrong.
	s, _ = Load(dir, []string{"tlh_QO"})
	checkWords(t, s, "teh", "")
}

func TestAdd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dictionaries")
	s := load(t, dir, Bundled)
	checkWords(t, s, "", "Yarnd yarnd’s")
	if err := s.Add("Yarnd"); err != nil {
		t.Fatal(err)
	}
	checkWords(t, s, "Yarnd yarnd yarnd’s", "yarnds")
	if got := s.Suggest("yarnnd", 5); len(got) == 0 || got[0] != "Yarnd" {
		t.Errorf("an added word isn't suggested: %q", got)
	}
	// Edited by hand, without a newline at the end.
	write(t, dir, personalFile, "# mine\nYarnd\nfrobnicate")
	s = load(t, dir, Bundled)
	if err := s.Add("zorkmid"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, personalFile))
	if string(b) != "# mine\nYarnd\nfrobnicate\nzorkmid\n" {
		t.Errorf("the file is %q", b)
	}
	checkWords(t, load(t, dir, Bundled), "Yarnd frobnicate zorkmid", "")
}

func BenchmarkSuggest(b *testing.B) {
	s, err := Load(b.TempDir(), []string{Bundled})
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		s.Suggest("definately", 5)
	}
}

func FuzzCheck(f *testing.F) {
	s, err := Load(f.TempDir(), []string{Bundled})
	if err != nil {
		f.Fatal(err)
	}
	f.Add("Messagess")
	f.Add("wouldn’t-ve")
	f.Fuzz(func(t *testing.T, w string) {
		if !s.Check(w) {
			s.Suggest(w, 5)
		}
	})
}
