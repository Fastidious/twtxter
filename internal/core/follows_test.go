package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// The twtxt client's configuration, as its documentation shows it.
const twtxtConfig = `[twtxt]
nick = buckket
twtfile = ~/twtxt.txt
twturl = http://example.org/twtxt.txt
check_following = True
pre_tweet_hook = "scp buckket@example.org:~/public_html/twtxt.txt {twtfile}"
post_tweet_hook = "scp {twtfile} buckket@example.org:~/public_html/twtxt.txt"

; who you follow
[following]
bob = https://example.org/bob.txt
alice = https://example.org/alice.txt
dup = https://example.org/bob.txt
old = ftp://example.org/old.txt
`

func TestParseTwtxtConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	c := ParseTwtxtConfig("/cfg", []byte(twtxtConfig))
	want := &OtherClient{
		Config:   "/cfg",
		Nick:     "buckket",
		URL:      "http://example.org/twtxt.txt",
		FeedFile: filepath.Join(home, "twtxt.txt"),
		Hook:     `scp "$TWTXTER_FEED_FILE" buckket@example.org:~/public_html/twtxt.txt`,
		Follows:  []twtxt.Follow{{Nick: "bob", URL: "https://example.org/bob.txt"}, {Nick: "alice", URL: "https://example.org/alice.txt"}},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got  %+v\nwant %+v", c, want)
	}
}

// Only a hook twtxt can run, and that uploads {twtfile}, is carried over.
func TestTwtxtHook(t *testing.T) {
	opts := map[string]string{"nick": "bob", "twtfile": "~/twtxt.txt"}
	for _, tc := range []struct{ hook, want string }{
		{`"scp {twtfile} host:www/"`, `scp "$TWTXTER_FEED_FILE" host:www/`},
		{`"scp '{twtfile}' host:www/{nick}.txt"`, `scp "$TWTXTER_FEED_FILE" host:www/bob.txt`},
		{`"cp \"{twtfile}\" ~/www && echo {{done}}"`, `cp "$TWTXTER_FEED_FILE" ~/www && echo {done}`},
		{`'rsync {twtfile} host:'`, `rsync "$TWTXTER_FEED_FILE" host:`},
		{`scp {twtfile} host:www/`, ""},      // several words: twtxt runs only "scp"
		{`"~/bin/publish"`, ""},              // doesn't name the file
		{`"scp {twtfile} host:{where}"`, ""}, // unknown option: twtxt refuses it
		{`"scp {twtfile} host:www/`, ""},     // unfinished quote
		{``, ""},
	} {
		if got := twtxtHook(tc.hook, opts); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.hook, got, tc.want)
		}
	}
}

func TestTwtxtConfigPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	if FindOtherClient() != nil {
		t.Fatal("found a configuration in an empty home")
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	p := filepath.Join(home, "Library", "Application Support", "twtxt", "config")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(twtxtConfig), 0o644)
	c := FindOtherClient()
	if c == nil || c.Config != p || len(c.Follows) != 2 {
		t.Fatalf("macOS location: %+v", c)
	}
	p = filepath.Join(home, "xdg", "twtxt", "config")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("[following]\nx = https://x.example/twtxt.txt\n"), 0o644)
	if c := FindOtherClient(); c == nil || c.Config != p {
		t.Fatalf("$XDG_CONFIG_HOME first: %+v", c)
	}
}

func TestParseFollowList(t *testing.T) {
	bob := twtxt.Follow{Nick: "bob", URL: "https://example.org/bob.txt"}
	alice := twtxt.Follow{Nick: "alice", URL: "https://example.org/alice.txt"}
	for _, tc := range []struct {
		name, in string
		want     []twtxt.Follow
	}{
		{"twtxt client", twtxtConfig, []twtxt.Follow{bob, alice}},
		{"feed", "# nick = me\n# url = https://me.example/twtxt.txt\n# follow = bob https://example.org/bob.txt\n# follow = alice https://example.org/alice.txt\n\n2026-01-01T00:00:00Z\thi https://example.org/x.txt\n", []twtxt.Follow{bob, alice}},
		{"twet", "nick: quite\ntwturl: https://lublin.se/twtxt.txt\nfollowing:\n  bob: https://example.org/bob.txt\n  alice: \"https://example.org/alice.txt\"\nhooks:\n  post: x https://example.org/no.txt\n", []twtxt.Follow{bob, alice}},
		{"txtnish", "bob https://example.org/bob.txt\nalice https://example.org/alice.txt\n", []twtxt.Follow{bob, alice}},
		{"mixed lines", "# my list\nbob = https://example.org/bob.txt\n\nhttps://example.org/alice.txt\n- gemini://cap.example/twtxt.txt\n@<carol https://carol.example/twtxt.txt>\nnot a feed\n", []twtxt.Follow{bob, {Nick: "example.org", URL: "https://example.org/alice.txt"}, {Nick: "cap.example", URL: "gemini://cap.example/twtxt.txt"}, {Nick: "carol", URL: "https://carol.example/twtxt.txt"}}},
		{"nothing", "hello\n", nil},
	} {
		if got := ParseFollowList([]byte(tc.in)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", tc.name, got, tc.want)
		}
	}
}

// Following a list is one change, skipping feeds followed already and your
// own.
func TestFollowMany(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	fx.serve("/list.txt", "bob https://example.org/bob.txt\nalice https://example.org/alice.txt\nme "+fx.svc.Cfg.Me.URL+"\n")
	list, err := fx.svc.LoadFollowList(ctx, fx.url("/list.txt"))
	if err != nil || len(list) != 3 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := fx.svc.Follow(ctx, "bobby", "https://example.org/bob.txt"); err != nil {
		t.Fatal(err)
	}
	if n, err := fx.svc.NewFollows(list); err != nil || len(n) != 1 || n[0].Nick != "alice" {
		t.Fatalf("new follows: %+v %v", n, err)
	}
	ch, err := fx.svc.FollowMany(ctx, list)
	if err != nil || ch.Summary != "followed 1 feed" || len(ch.Files) != 1 {
		t.Fatalf("follow many: %+v %v", ch, err)
	}
	feed := read(t, fx.svc.Cfg.Me.FeedFile)
	if !strings.Contains(feed, "# follow = alice https://example.org/alice.txt") || !strings.Contains(feed, "# follow = bobby https://example.org/bob.txt") || strings.Contains(feed, "= me ") {
		t.Errorf("feed:\n%s", feed)
	}
	if _, err := fx.svc.FollowMany(ctx, list); !errors.Is(err, ErrFollowAll) {
		t.Errorf("again: %v", err)
	}

	// A file works too.
	p := filepath.Join(fx.dir, "following")
	os.WriteFile(p, []byte("carol https://carol.example/twtxt.txt\n"), 0o644)
	if list, err := fx.svc.LoadFollowList(ctx, p); err != nil || len(list) != 1 {
		t.Errorf("file: %+v %v", list, err)
	}
	if _, err := fx.svc.LoadFollowList(ctx, filepath.Join(fx.dir, "none")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
}

// Your own feed is never added as a follow, under any of its URLs or
// however the address is written.
func TestAddFollowsSkipsYourFeed(t *testing.T) {
	ff := twtxt.LoadFeedFile([]byte("# nick = me\n# url = https://tilde.town/~me/twtxt.txt\n"))
	follows := []twtxt.Follow{
		{Nick: "me", URL: "http://tilde.town/~me/twtxt.txt"},     // http for https
		{Nick: "me2", URL: "https://TILDE.town/%7Eme/twtxt.txt"}, // %7E for ~
		{Nick: "old", URL: "https://old.example/twtxt.txt"},      // another of own
		{Nick: "news", URL: "https://news.example/twtxt.txt"},
	}
	added := AddFollows(ff, follows, "https://old.example/twtxt.txt")
	if len(added) != 1 || added[0].Nick != "news" {
		t.Errorf("added %+v, want only news", added)
	}
	if IsOwnURL("https://tilde.town/~me/twtxt.txt", "") {
		t.Errorf("an empty URL matched")
	}
	if IsOwnURL("https://tilde.town/~you/twtxt.txt", "https://tilde.town/~me/twtxt.txt") {
		t.Errorf("another feed on the same host matched")
	}
}
