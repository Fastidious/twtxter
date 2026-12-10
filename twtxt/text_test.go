package twtxt

import (
	"strings"
	"testing"
)

func TestSubject(t *testing.T) {
	cases := []struct {
		in, hash, text string
	}{
		{"(#abcdefg) hello", "abcdefg", ""},
		{"(#abcdefg) @<joe https://j/twtxt.txt> hi", "abcdefg", ""},
		{"@<joe https://j/twtxt.txt> (#myzxbwxktuvs) hi", "myzxbwxktuvs", ""},
		{"@<joe https://j/t.txt> (#2h35sba) @<ann https://a/t.txt> hi", "2h35sba", ""},
		{"(#<abcdefg https://twtxt.net/search?tag=abcdefg>) legacy", "abcdefg", ""},
		{"(re: lunch) old style", "", "re: lunch"},
		{"hello (#abcdefg) not a subject", "", ""},
		{"  (#1234567890ab) Sounds good!", "1234567890ab", ""},
	}
	for _, c := range cases {
		s := SubjectOf(c.in)
		if c.hash == "" && c.text == "" {
			if s != nil {
				t.Errorf("%q: unexpected subject %+v", c.in, s)
			}
			continue
		}
		if s == nil || s.Hash != c.hash || s.Text != c.text {
			t.Errorf("%q: subject = %+v, want hash %q text %q", c.in, s, c.hash, c.text)
		}
	}
}

func TestSplitAddressing(t *testing.T) {
	cases := []struct{ in, prefix, body string }{
		{"(#abc) @<joe https://j/t.txt> hello there", "(#abc) @<joe https://j/t.txt> ", "hello there"},
		{"@<joe https://j/t.txt> (#abc) @<ann https://a/t.txt> hi @<bob https://b/t.txt>", "@<joe https://j/t.txt> (#abc) @<ann https://a/t.txt> ", "hi @<bob https://b/t.txt>"},
		{"(#abc) plain reply", "(#abc) ", "plain reply"},
		{"@<joe https://j/t.txt> not a reply", "", "@<joe https://j/t.txt> not a reply"},
		{"no addressing at all", "", "no addressing at all"},
		{"(#abc) @<joe https://j/t.txt>, re:\u2028> quoted\u2028\u2028mine", "(#abc) @<joe https://j/t.txt>, re:\u2028", "> quoted\u2028\u2028mine"},
		// A mention written onto what follows it is the body's first word.
		{"(#abc) @<joe https://j/t.txt>, re: what you said", "(#abc) ", "@<joe https://j/t.txt>, re: what you said"},
		{"(#abc) @<joe https://j/t.txt>, can you check?", "(#abc) ", "@<joe https://j/t.txt>, can you check?"},
		{"(#abc) @<joe https://j/t.txt>: look", "(#abc) ", "@<joe https://j/t.txt>: look"},
		{"(#abc) @<joe https://j/t.txt>'s feed", "(#abc) ", "@<joe https://j/t.txt>'s feed"},
		{"(#abc) @<ann https://a/t.txt> @<joe https://j/t.txt>, you too", "(#abc) @<ann https://a/t.txt> ", "@<joe https://j/t.txt>, you too"},
		{"(#abc) @<joe https://j/t.txt>", "(#abc) @<joe https://j/t.txt>", ""},
		{"(#abc) @<joe https://j/t.txt>\u2028> quoted", "(#abc) @<joe https://j/t.txt>", "\u2028> quoted"},
		{"(#abc) @<joe https://j/t.txt> can you check?", "(#abc) @<joe https://j/t.txt> ", "can you check?"},
	}
	for _, c := range cases {
		p, b := SplitAddressing(c.in)
		if p != c.prefix || b != c.body || p+b != c.in {
			t.Errorf("%q: got (%q, %q), want (%q, %q)", c.in, p, b, c.prefix, c.body)
		}
	}
}

func TestJoinAddressing(t *testing.T) {
	const joe = "(#abc) @<joe https://j/t.txt>"
	cases := []struct{ prefix, body, want string }{
		{joe + " ", "hello", joe + " hello"},
		{joe + " ", "> quoted\n\nmine", joe + ", re:\u2028> quoted\n\nmine"},
		{"(#abc) ", "> my own words\n\nmore", "(#abc)\u2028> my own words\n\nmore"},
		// Editing a quoted reply: unchanged, then with the quote deleted.
		{joe + ", re:\u2028", "> quoted\u2028\u2028mine", joe + ", re:\u2028> quoted\u2028\u2028mine"},
		{joe + ", re:\u2028", "mine", joe + " mine"},
		// A reply quoted before the intro existed keeps its form.
		{joe, "\u2028> quoted\u2028\u2028mine", joe + "\u2028> quoted\u2028\u2028mine"},
		{"", "> no addressing", "> no addressing"},
	}
	for _, c := range cases {
		if got := JoinAddressing(c.prefix, c.body); got != c.want {
			t.Errorf("JoinAddressing(%q, %q)\n got %q\nwant %q", c.prefix, c.body, got, c.want)
		}
	}
	// Splitting a quoted reply and joining it again gives it back.
	raw := joe + ", re:\u2028> quoted\u2028\u2028mine"
	if p, b := SplitAddressing(raw); JoinAddressing(p, b) != raw {
		t.Errorf("round trip of %q gave %q", raw, JoinAddressing(p, b))
	}
}

func TestSplitEdit(t *testing.T) {
	const joe = "@<joe https://j/t.txt>"
	cases := []struct{ in, subject, body string }{
		{"(#abc) " + joe + " hello there", "(#abc)", joe + " hello there"},
		{"(#abc) " + joe + ", can you check?", "(#abc)", joe + ", can you check?"},
		{"(#abc) plain reply", "(#abc)", "plain reply"},
		{"(#abc) " + joe + ", re:\u2028> quoted\u2028\u2028mine", "(#abc)", joe + "\u2028> quoted\u2028\u2028mine"},
		{"(#abc)\u2028> my own words\u2028\u2028more", "(#abc)", "> my own words\u2028\u2028more"},
		{"(#abc) " + joe + "\u2028> quoted", "(#abc)", joe + "\u2028> quoted"},
		{joe + " not a reply", "", joe + " not a reply"},
	}
	for _, c := range cases {
		s, b := SplitEdit(c.in)
		if s != c.subject || b != c.body {
			t.Errorf("SplitEdit(%q) = (%q, %q), want (%q, %q)", c.in, s, b, c.subject, c.body)
		}
		// Saved unchanged, a twt comes back as it was, but for the form of
		// a quoting reply written before QuoteIntro, which gains it.
		want := c.in
		if c.in == "(#abc) "+joe+"\u2028> quoted" {
			want = "(#abc) " + joe + QuoteIntro + "\u2028> quoted"
		}
		if got := JoinEdit(s, b); got != want {
			t.Errorf("JoinEdit(SplitEdit(%q)) = %q, want %q", c.in, got, want)
		}
	}
}

func TestJoinEdit(t *testing.T) {
	const joe = "@<joe https://j/t.txt>"
	cases := []struct{ subject, body, want string }{
		// The box's text as typed: newlines, before SanitizeText.
		{"(#abc)", joe + "\n> quoted\n\nmine", "(#abc) " + joe + ", re:\u2028> quoted\n\nmine"},
		{"(#abc)", "> mine\n\nmore", "(#abc)\u2028> mine\n\nmore"},
		{"(#abc)", "hello", "(#abc) hello"},
		{"(#abc)", joe + " hello", "(#abc) " + joe + " hello"},
		{"(#abc)", "Hey " + joe + ", hello", "(#abc) Hey " + joe + ", hello"},
		{"", "no subject", "no subject"},
	}
	for _, c := range cases {
		if got := JoinEdit(c.subject, c.body); got != c.want {
			t.Errorf("JoinEdit(%q, %q)\n got %q\nwant %q", c.subject, c.body, got, c.want)
		}
	}
}

func kinds(toks []Token) string {
	var b strings.Builder
	for _, t := range toks {
		b.WriteString([]string{"T", "BR", "@", "#", "L", "IMG", "C", "CB", "-"}[t.Kind])
		b.WriteByte(' ')
	}
	return strings.TrimSpace(b.String())
}

func TestTokenize(t *testing.T) {
	cases := []struct {
		in    string
		kinds string
	}{
		{"hello world", "T"},
		{"(#abc) hi @<joe https://j.example/twtxt.txt>!", "T @ T"},
		{"line one\u2028line two", "T BR T"},
		{"see https://example.com/a_(b). ok", "T L T"},
		{"mail me at joe@example.com", "T"},
		{"[site](https://x.org) and ![cat](https://x.org/c.png \"Cat\")", "L T IMG"},
		{"use `go test` now", "T C T"},
		{"```go\u2028fmt.Println()\u2028```", "CB"},
		{"#twtxt rocks", "# T"},
		{"#<twtxt https://search/twtxt> rocks", "# T"},
		{"> quoted\u2028reply", "T BR T"},
		{"- one\u2028- two", "- T BR - T"},
		{"<https://x.org/>", "L"},
		{"hi @prologic and @lyse@twtxt.net", "T @ T @"},
	}
	for _, c := range cases {
		d := ParseText(c.in)
		if got := kinds(d.Tokens); got != c.kinds {
			t.Errorf("%q: kinds = %q, want %q (%+v)", c.in, got, c.kinds, d.Tokens)
		}
	}
}

func TestTokenDetails(t *testing.T) {
	d := ParseText("(#abc) @<joe https://j.example/twtxt.txt> see https://example.com/a_(b). ok")
	if len(d.Mentions) != 1 || d.Mentions[0].Nick != "joe" || d.Mentions[0].URL != "https://j.example/twtxt.txt" {
		t.Errorf("mentions = %+v", d.Mentions)
	}
	var link Token
	for _, tk := range d.Tokens {
		if tk.Kind == KLink {
			link = tk
		}
	}
	if link.URL != "https://example.com/a_(b)" {
		t.Errorf("url = %q", link.URL)
	}
	img := ParseText(`![cat](https://x.org/c.png "Cat")`).Tokens[0]
	if img.Text != "cat" || img.URL != "https://x.org/c.png" || img.Title != "Cat" {
		t.Errorf("image = %+v", img)
	}
	q := ParseText("> quoted\u2028reply").Tokens
	if !q[0].Quote || q[2].Quote {
		t.Errorf("quote flags = %+v", q)
	}
}

func TestEmphasis(t *testing.T) {
	cases := []struct {
		in   string
		want []Style
	}{
		{"a **bold** b", []Style{0, Bold, 0}},
		{"a *it* b", []Style{0, Italic, 0}},
		{"a _it_ b", []Style{0, Italic, 0}},
		{"a ~~gone~~ b", []Style{0, Strike, 0}},
		{"snake_case_name stays", []Style{0}},
		{"2*3*4 = 24", []Style{0}},
		{"a * b * c", []Style{0}},
		{"dangling **bold", []Style{0}},
	}
	for _, c := range cases {
		toks := ParseText(c.in).Tokens
		var got []Style
		for _, tk := range toks {
			got = append(got, tk.Style)
		}
		if len(got) != len(c.want) {
			t.Errorf("%q: styles = %v, want %v (%+v)", c.in, got, c.want, toks)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%q: styles = %v, want %v", c.in, got, c.want)
				break
			}
		}
	}
}

func TestPlainText(t *testing.T) {
	d := ParseText("(#abc) @<joe https://j/t.txt> look ![a cat](https://x/c.png)\u2028**wow**")
	got := PlainText(d.Tokens, func(m Mention) string { return "joseph" })
	if got != "@joseph look ▣ a cat wow" {
		t.Errorf("plain = %q", got)
	}
}

func FuzzParseText(f *testing.F) {
	for _, s := range []string{"(#abc) hi", "**a** _b_ `c` ```d```", "@<a b> #<c d> [e](f) ![g](h \"i\")", "\u2028> x\u2028- y", "https://x.org/(a)"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d := ParseText(s)
		_ = PlainText(d.Tokens, nil)
	})
}

func FuzzParseFeed(f *testing.F) {
	f.Add(sampleFeed)
	f.Fuzz(func(t *testing.T, s string) {
		_ = ParseBytes([]byte(s))
	})
}
