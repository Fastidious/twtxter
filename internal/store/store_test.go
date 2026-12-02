package store

import (
	"context"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

func incoming(t *testing.T, hashURL, ts, text string) IncomingTwt {
	t.Helper()
	created, err := twtxt.ParseTimestamp(ts)
	if err != nil {
		t.Fatal(err)
	}
	h, v := twtxt.Hash(hashURL, created, text)
	in := IncomingTwt{Twt: twtxt.Twt{Created: created, TSRaw: ts, Text: text}, Hash: h, HashVersion: v}
	if s := twtxt.SubjectOf(text); s != nil {
		in.Subject = s.Hash
	}
	for _, m := range twtxt.MentionsOf(text) {
		in.Mentions = append(in.Mentions, twtxt.NormalizeFeedURL(m.URL))
	}
	return in
}

func TestStoreLifecycle(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	u := "https://joe.example/twtxt.txt"
	f, err := s.UpsertFeed(u, KindFollow, "joe")
	if err != nil {
		t.Fatal(err)
	}
	// A peek upsert must not downgrade a followed feed.
	if f2, _ := s.UpsertFeed(u, KindPeek, ""); f2.Kind != KindFollow || f2.Nick != "joe" {
		t.Errorf("downgraded: %+v", f2)
	}
	meta := twtxt.Metadata{}
	meta.Add("nick", "joseph")
	a := incoming(t, u, "2024-01-01T10:00:00+01:00", "hello @<me https://me.example/twtxt.txt>")
	b := incoming(t, u, "2024-01-02T10:00:00Z", "(#"+a.Hash+") follow-up")
	res, err := s.ApplyFeed(ctx, f.ID, meta, u, []IncomingTwt{a, b}, false)
	if err != nil || len(res.New) != 2 {
		t.Fatalf("apply: %v %+v", err, res)
	}
	// Re-applying without b marks it absent and reports nothing new.
	res, err = s.ApplyFeed(ctx, f.ID, meta, u, []IncomingTwt{a}, false)
	if err != nil || len(res.New) != 0 {
		t.Fatalf("reapply: %v %+v", err, res)
	}
	all, err := s.AllTwts()
	if err != nil || len(all) != 2 {
		t.Fatalf("all: %v %d", err, len(all))
	}
	if all[0].Present || !all[1].Present || all[0].Subject != a.Hash {
		t.Errorf("present/subject wrong: %+v %+v", all[0], all[1])
	}
	if all[1].Created.Format(time.RFC3339) != "2024-01-01T10:00:00+01:00" {
		t.Errorf("offset lost: %s", all[1].Created)
	}
	// Following joe by another name than the feed's nick isn't a change.
	fd, _ := s.FeedByID(f.ID)
	if fd.NickChange != "" || fd.MetaNick != "joseph" {
		t.Errorf("first nick seen flagged as a change: %+v", fd)
	}
	// The feed renaming itself is.
	renamed := twtxt.Metadata{}
	renamed.Add("nick", "jo")
	s.ApplyFeed(ctx, f.ID, renamed, u, []IncomingTwt{a}, false)
	if fd, _ = s.FeedByID(f.ID); fd.NickChange != "jo" {
		t.Errorf("nick change not flagged: %+v", fd)
	}
	s.DismissNickChange(f.ID)
	s.ApplyFeed(ctx, f.ID, renamed, u, []IncomingTwt{a}, false)
	if fd, _ := s.FeedByID(f.ID); fd.NickChange != "" {
		t.Errorf("dismissed nick change came back")
	}
	// A pending change goes away when the feed takes the name you use.
	s.ApplyFeed(ctx, f.ID, meta, u, []IncomingTwt{a}, false)
	if fd, _ := s.FeedByID(f.ID); fd.NickChange != "joseph" {
		t.Fatalf("change back not flagged: %+v", fd)
	}
	same := twtxt.Metadata{}
	same.Add("nick", "joe")
	s.ApplyFeed(ctx, f.ID, same, u, []IncomingTwt{a}, false)
	if fd, _ := s.FeedByID(f.ID); fd.NickChange != "" {
		t.Errorf("feed took your name for it, prompt stayed: %+v", fd)
	}

	if err := s.MarkRead(a.Hash); err != nil {
		t.Fatal(err)
	}
	feeds, _ := s.Feeds(KindFollow)
	if len(feeds) != 1 || feeds[0].TwtCount != 1 || feeds[0].Unread != 0 {
		t.Errorf("feeds = %+v", feeds[0])
	}
	if on, _ := s.ToggleBookmark(a.Hash); !on {
		t.Errorf("bookmark not set")
	}
	ids, err := s.Search("hel", 10)
	if err != nil || len(ids) != 1 {
		t.Errorf("search: %v %v", ids, err)
	}
	if ids, err := s.Search(`"unbalanced (`, 10); err != nil || len(ids) != 0 {
		t.Errorf("search injection: %v %v", ids, err)
	}
	if err := s.RecordFetch(f.ID, FetchState{Status: 200, ETag: "x", NextFetch: time.Now().Add(time.Hour), OK: true}); err != nil {
		t.Fatal(err)
	}
	due, _ := s.DueFeeds(time.Now(), KindFollow)
	if len(due) != 0 {
		t.Errorf("feed should not be due")
	}
	s.ScheduleNow()
	due, _ = s.DueFeeds(time.Now(), KindFollow)
	if len(due) != 1 || due[0].ETag != "x" {
		t.Errorf("due = %+v", due)
	}
}

// Nick-change flags from before only real changes were flagged are cleared
// on upgrade.
func TestNickChangeFlagsClearedOnUpgrade(t *testing.T) {
	path := t.TempDir() + "/twtxter.db"
	all := migrations
	migrations = all[:2]
	s, err := Open(path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO feeds(url, kind, nick, meta_nick, nick_change) VALUES ('gemini://a.example/twtxt.txt', 'follow', 'a', 'Rob', 'Rob')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if f, err := s.FeedByURL("gemini://a.example/twtxt.txt"); err != nil || f.NickChange != "" || f.Nick != "a" {
		t.Errorf("after upgrade: %+v, %v", f, err)
	}
}

// Feeds v0.1.x refused for their Gemini or Gopher URL are due at once
// after the upgrade; other failing feeds keep their backoff.
func TestUnsupportedSchemeFeedsDueOnUpgrade(t *testing.T) {
	path := t.TempDir() + "/twtxter.db"
	all := migrations
	migrations = all[:3]
	s, err := Open(path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(4 * time.Hour).Unix()
	for _, row := range [][2]string{
		{"gemini://a.example/twtxt.txt", `unsupported URL "gemini://a.example/twtxt.txt" (only http and https)`},
		{"gopher://b.example/0/twtxt.txt", `unsupported URL "gopher://b.example/0/twtxt.txt" (only http and https)`},
		{"https://c.example/twtxt.txt", "HTTP 404 Not Found"},
	} {
		if _, err := s.db.Exec(`INSERT INTO feeds(url, kind, error, failures, next_fetch) VALUES (?, 'peek', ?, 2, ?)`, row[0], row[1], later); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	due, _ := s.DueFeeds(time.Now(), KindPeek)
	if len(due) != 2 {
		t.Fatalf("due after upgrade = %d feeds, want the Gemini and Gopher ones", len(due))
	}
	for _, f := range due {
		if f.Failures != 0 || f.URL == "https://c.example/twtxt.txt" {
			t.Errorf("due: %+v", f)
		}
	}
}
