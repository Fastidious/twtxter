package twtxt

import (
	"reflect"
	"strings"
	"testing"
)

func TestQuoteLines(t *testing.T) {
	const movq = "@<movq https://www.uninformativ.de/twtxt.txt>"
	long := strings.Repeat("x", 200)
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{"short reply", "(#abc) " + movq + " Nice setup!", []string{"Nice setup!"}},
		{"long line cut at a word",
			"(#abc) " + movq + " I assume the lower numbers on the result means doing much better on second and third day, than on first, right? Go, go, go!",
			[]string{"I assume the lower numbers on the result means doing much better on second and third day, than on first, right? Go, go,…"}},
		{"two lines at most", "(#abc) one\u2028two\u2028three", []string{"one", "two…"}},
		{"blank lines skipped", "(#abc) first\u2028\u2028second", []string{"first", "second"}},
		{"quotes skipped",
			"(#abc) @<david https://daiwei.me/twtxt.txt>\u2028\u2028> I assume the lower numbers\u2028\u2028No, they're just the puzzle results.",
			[]string{"No, they're just the puzzle results."}},
		{"images only", "(#abc) ![](https://x.example/a.png) ![day  2](https://x.example/b.png)", []string{"[image] [image: day 2]"}},
		{"code block first", "(#abc) ```go\u2028func main() {\u2028}\u2028```\u2028My solution", []string{"`func main() {`", "My solution"}},
		{"code block with a backtick", "(#abc) ```\u2028echo `date`\u2028```", []string{"[code]"}},
		{"inline code kept", "(#abc) try `go vet` first", []string{"try `go vet` first"}},
		{"nothing but addressing", "(#abc) " + movq, nil},
		{"nothing but a quote", "(#abc) " + movq + "\u2028> earlier words", nil},
		{"long word hard cut", "(#abc) " + long, []string{strings.Repeat("x", 120) + "…"}},
		{"url before the cut",
			"(#abc) see https://example.com/" + strings.Repeat("p", 80) + " " + strings.Repeat("w", 30),
			[]string{"see https://example.com/" + strings.Repeat("p", 80) + " …"}},
		{"url past the cut", "(#abc) see https://example.com/" + long, []string{"see…"}},
		{"long url first, more after", "(#abc) https://example.com/" + long + " neat", []string{"https://example.com/" + long + " …"}},
		{"long url first", "(#abc) https://example.com/" + long, []string{"https://example.com/" + long}},
		{"mentions keep their URL", "(#abc) " + movq + " thanks @<bob https://b.example/twtxt.txt>!", []string{"thanks @<bob https://b.example/twtxt.txt>!"}},
		{"link text counts, not its URL", "(#abc) read [this](https://example.com/" + long + ")", []string{"read [this](https://example.com/" + long + ")"}},
		{"no subject keeps a leading mention", "@<bob https://b.example/twtxt.txt> is great", []string{"@<bob https://b.example/twtxt.txt> is great"}},
		{"bullets", "(#abc) list:\u2028- one\u2028- two", []string{"list:", "- one…"}},
		{"styles dropped", "(#abc) **so** good", []string{"so good"}},
		{"a quoting reply quoted", "(#abc) " + movq + ", re:\u2028> earlier words\u2028\u2028Test.", []string{"Test."}},
		{"a mention the sentence starts with", "(#abc) " + movq + ", can you check?", []string{movq + ", can you check?"}},
		{"after the addressing", "(#abc) @<bob https://b.example/twtxt.txt> " + movq + "'s too", []string{movq + "'s too"}},
		{"an intro with no quote after it", "(#abc) " + movq + ", re: that", []string{movq + ", re: that"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := QuoteLines(tt.raw, 2, 120)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("QuoteLines(%q)\n got %q\nwant %q", tt.raw, got, tt.want)
			}
		})
	}
}
