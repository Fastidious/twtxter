package twtxt

import (
	"reflect"
	"strings"
	"testing"
)

const sampleFeed = "\uFEFF# Twtxt is an open, distributed microblogging platform\n" +
	"# nick = hugo\n" +
	"#URL=https://example.com/twtxt.txt\n" +
	"# url = https://example.com/alt.txt\n" +
	"# avatar = avatar.png#20241027\n" +
	"# description = My everyday adventures.\n" +
	"# follow = joe https://joe.example/twtxt.txt\n" +
	"# follow = https://ann.example/twtxt.txt ann\n" +
	"# link = My Blog https://example.com/blog/\n" +
	"# prev = kpw257a twtxt-2021-10-18.txt\n" +
	"# refresh = 3600\n" +
	"# following = 2\n" +
	"# empty =\n" +
	"### # not metadata\n" +
	" # indented comment is not a comment\n" +
	"\n" +
	"2024-09-29T13:30:00Z\tHello World!\r\n" +
	"2024-09-29T13:40:00+02:00\t(#ohmmloa) Is anyone\u2028alive?\n" +
	"not a twt\n" +
	"2024-09-29T13:50:00Z\t   \n" +
	"2024-09-30T09:00\tminute precision"

func TestParseFeed(t *testing.T) {
	f := ParseBytes([]byte(sampleFeed))
	if got := f.Meta.Nick(); got != "hugo" {
		t.Errorf("nick = %q", got)
	}
	if got := f.Meta.URLs(); !reflect.DeepEqual(got, []string{"https://example.com/twtxt.txt", "https://example.com/alt.txt"}) {
		t.Errorf("urls = %v", got)
	}
	if got := f.HashURL("https://other/"); got != "https://example.com/twtxt.txt" {
		t.Errorf("hash url = %q", got)
	}
	if got := f.Meta.Avatar("https://example.com/twtxt.txt"); got != "https://example.com/avatar.png#20241027" {
		t.Errorf("avatar = %q", got)
	}
	wantFollows := []Follow{{"joe", "https://joe.example/twtxt.txt"}, {"ann", "https://ann.example/twtxt.txt"}}
	if got := f.Meta.Follows(); !reflect.DeepEqual(got, wantFollows) {
		t.Errorf("follows = %v", got)
	}
	if got := f.Meta.Links(); !reflect.DeepEqual(got, []Link{{"My Blog", "https://example.com/blog/"}}) {
		t.Errorf("links = %v", got)
	}
	if p, ok := f.Meta.Prev(); !ok || p.Hash != "kpw257a" || p.File != "twtxt-2021-10-18.txt" {
		t.Errorf("prev = %v %v", p, ok)
	}
	if d, ok := f.Meta.Refresh(); !ok || d.Seconds() != 3600 {
		t.Errorf("refresh = %v %v", d, ok)
	}
	if n, ok := f.Meta.Following(); !ok || n != 2 {
		t.Errorf("following = %v %v", n, ok)
	}
	if f.Meta.Get("empty") != "" {
		t.Errorf("empty metadata value must be rejected")
	}
	if len(f.Twts) != 3 {
		t.Fatalf("twts = %d, want 3: %+v", len(f.Twts), f.Twts)
	}
	if f.Twts[0].Text != "Hello World!" {
		t.Errorf("CR not stripped: %q", f.Twts[0].Text)
	}
	if !strings.ContainsRune(f.Twts[1].Text, LineSeparator) {
		t.Errorf("U+2028 must be kept")
	}
	if len(f.Errors) != 3 {
		t.Errorf("errors = %+v", f.Errors)
	}
}

func TestParseMetadataLine(t *testing.T) {
	cases := map[string]*Field{
		"# nick = joe":        {"nick", "joe"},
		"#nick=joe":           {"nick", "joe"},
		"#  NiCk   =  a = b ": {"nick", "a = b"},
		"# my_key-2 = v":      {"my_key-2", "v"},
		"### # text":          nil,
		"# just a comment":    nil,
		"# = value":           nil,
		"# key =   ":          nil,
		"# bad key = v":       nil,
	}
	for in, want := range cases {
		f, ok := ParseMetadataLine(in)
		if want == nil {
			if ok {
				t.Errorf("%q parsed as %v, want comment", in, f)
			}
			continue
		}
		if !ok || f != *want {
			t.Errorf("%q = %v %v, want %v", in, f, ok, *want)
		}
	}
}
