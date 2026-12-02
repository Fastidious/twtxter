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
	fd, _ := s.FeedByID(f.ID)
	if fd.NickChange != "joseph" {
		t.Errorf("nick change not flagged: %+v", fd)
	}
	s.DismissNickChange(f.ID)
	s.ApplyFeed(ctx, f.ID, meta, u, []IncomingTwt{a}, false)
	if fd, _ := s.FeedByID(f.ID); fd.NickChange != "" {
		t.Errorf("dismissed nick change came back")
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
