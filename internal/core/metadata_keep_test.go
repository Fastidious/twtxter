package core

import (
	"context"
	"os"
	"strings"
	"testing"

	"git.mills.io/fastidious/twtxter/twtxt"
)

// Regression: saving feed metadata must never drop twts.
func TestSetMetadataKeepsTwts(t *testing.T) {
	fx := newFixture(t)
	feed := "# twtxt feed of fastidious — https://twtxt.dev\n# nick = fastidious\n# url = https://tilde.town\n\n" +
		"2026-12-01T16:53:43-05:00\tAlright, let's see how this works.\n"
	os.WriteFile(fx.svc.Cfg.Me.FeedFile, []byte(feed), 0o644)
	ctx := context.Background()
	if _, err := fx.svc.Edit(ctx, mustHash(t, fx), "Alright, let's see how this works. Edited.", true); err != nil {
		t.Fatal(err)
	}
	md, _ := fx.svc.OwnMetadata()
	md.Avatar = "avatar.jpg"
	if _, err := fx.svc.SetMetadata(ctx, md); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(fx.svc.Cfg.Me.FeedFile)
	if !strings.Contains(string(b), "Edited.") || !strings.Contains(string(b), "# avatar = avatar.jpg") {
		t.Fatalf("metadata save lost content:\n%s", b)
	}
}

func mustHash(t *testing.T, fx *fixture) string {
	ff, _ := fx.svc.LoadOwn()
	feed := ff.Parse()
	h, _ := twtxt.Hash(feed.HashURL(fx.svc.Cfg.Me.URL), feed.Twts[0].Created, feed.Twts[0].Text)
	return h
}

// Every save stamps "# client" with the running version, replacing the
// stamp an older version left rather than adding a second one.
func TestClientFieldFollowsVersion(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	if _, err := fx.svc.Post(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	ff, _ := fx.svc.LoadOwn()
	if got := ff.Parse().Meta.Get("client"); got != "twtxter/test" {
		t.Fatalf("client = %q, want twtxter/test", got)
	}
	fx.svc.Version = "9.9.9"
	if _, err := fx.svc.Post(ctx, "again"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(fx.svc.Cfg.Me.FeedFile)
	if n := strings.Count(string(b), "# client = "); n != 1 || !strings.Contains(string(b), "# client = twtxter/9.9.9\n") {
		t.Fatalf("want one client line for 9.9.9:\n%s", b)
	}
}

// With stamp_client off, a save takes twtxter's "# client" out, whichever
// version wrote it, and leaves one naming something else alone.
func TestClientFieldOff(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	read := func() string {
		b, _ := os.ReadFile(fx.svc.Cfg.Me.FeedFile)
		return string(b)
	}
	if _, err := fx.svc.Post(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(), "# client = twtxter/test\n") {
		t.Fatalf("no stamp to take out:\n%s", read())
	}
	fx.svc.Cfg.Publish.StampClient = false
	fx.svc.Version = "9.9.9"
	if _, err := fx.svc.Post(ctx, "again"); err != nil {
		t.Fatal(err)
	}
	if s := read(); strings.Contains(s, "# client") || !strings.Contains(s, "hello") || !strings.Contains(s, "again") {
		t.Fatalf("want both twts and no client line:\n%s", s)
	}

	const other = "# client = twtxter-web/1.0\n"
	os.WriteFile(fx.svc.Cfg.Me.FeedFile, []byte(other+read()), 0o644)
	if _, err := fx.svc.Post(ctx, "third"); err != nil {
		t.Fatal(err)
	}
	if s := read(); !strings.Contains(s, other) {
		t.Fatalf("another client's line is gone:\n%s", s)
	}
}
