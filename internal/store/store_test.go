package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"fmt"
	"git.mills.io/fastidious/twtxter/search"
	"git.mills.io/fastidious/twtxter/twtxt"
	"path/filepath"
	"sync"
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
	all, err := s.AllTwts()
	if err != nil || len(all) != 2 || all[0].Subject != a.Hash {
		t.Fatalf("all: %v %+v", err, all)
	}
	// Re-applying without b reports nothing new and forgets b: nothing
	// hangs off it (see TestDeadTwts).
	res, err = s.ApplyFeed(ctx, f.ID, meta, u, []IncomingTwt{a}, false)
	if err != nil || len(res.New) != 0 {
		t.Fatalf("reapply: %v %+v", err, res)
	}
	all, err = s.AllTwts()
	if err != nil || len(all) != 1 || all[0].Hash != a.Hash || !all[0].Present {
		t.Fatalf("all: %v %+v", err, all)
	}
	if all[0].Created.Format(time.RFC3339) != "2024-01-01T10:00:00+01:00" {
		t.Errorf("offset lost: %s", all[0].Created)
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
	if err := s.SetBookmark(a.Hash, true); err != nil {
		t.Errorf("bookmark not set")
	}
	ids, err := s.Search(search.Parse("hel", search.Options{}), 10)
	if err != nil || len(ids) != 1 {
		t.Errorf("search: %v %v", ids, err)
	}
	if ids, err := s.Search(search.Parse(`"unbalanced (`, search.Options{}), 10); err != nil || len(ids) != 0 {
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

// A twt that leaves its feed (deleted, or replaced by an edit) is
// forgotten, unless a live reply hangs off it or it's bookmarked; one kept
// is never found by search.
func TestDeadTwts(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	me, bob := "https://me.example/twtxt.txt", "https://bob.example/twtxt.txt"
	mf, _ := s.UpsertFeed(me, KindOwn, "me")
	bf, _ := s.UpsertFeed(bob, KindFollow, "bob")
	apply := func(f *Feed, url string, twts ...IncomingTwt) {
		t.Helper()
		if _, err := s.ApplyFeed(ctx, f.ID, twtxt.Metadata{}, url, twts, false); err != nil {
			t.Fatal(err)
		}
	}
	type state struct{ present, archived bool }
	rows := func() map[string]state {
		t.Helper()
		all, err := s.AllTwts()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]state{}
		for _, tw := range all {
			out[tw.Text] = state{tw.Present, tw.Archived}
		}
		return out
	}
	found := func(q string) int {
		t.Helper()
		ids, err := s.Search(search.Parse(q, search.Options{}), 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}

	// An edit: the old version goes, the new one is found.
	typo := incoming(t, me, "2024-01-01T10:00:00Z", "helo wrold")
	fixed := incoming(t, me, "2024-01-01T10:00:00Z", "hello world")
	apply(mf, me, typo)
	apply(mf, me, fixed)
	if r := rows(); len(r) != 1 || !r["hello world"].present {
		t.Fatalf("edit left %+v", r)
	}
	if found("wrold") != 0 || found("world") != 1 {
		t.Errorf("search after edit: wrold %d, world %d", found("wrold"), found("world"))
	}

	// A deleted twt that bob replied to stays for the conversation, and so
	// does one in between: root ← mid ← bob's reply.
	root := incoming(t, me, "2024-01-02T10:00:00Z", "root thought")
	mid := incoming(t, me, "2024-01-02T11:00:00Z", "(#"+root.Hash+") mid thought")
	reply := incoming(t, bob, "2024-01-02T12:00:00Z", "(#"+mid.Hash+") @<me "+me+"> bob agrees")
	apply(mf, me, fixed, root, mid)
	apply(bf, bob, reply)
	apply(mf, me, fixed)
	r := rows()
	if _, ok := r["root thought"]; !ok || r["root thought"].present {
		t.Errorf("root under a live reply chain: %+v", r)
	}
	if _, ok := r["(#"+root.Hash+") mid thought"]; !ok {
		t.Errorf("mid under a live reply dropped: %+v", r)
	}
	if found("thought") != 0 {
		t.Errorf("deleted placeholders found by search")
	}
	// Once bob deletes his reply, nothing needs them.
	apply(bf, bob)
	if r := rows(); len(r) != 1 {
		t.Errorf("placeholders outlived their replies: %+v", r)
	}

	// A bookmark keeps a deleted twt.
	keep := incoming(t, me, "2024-01-03T10:00:00Z", "keep this")
	apply(mf, me, fixed, keep)
	s.SetBookmark(keep.Hash, true)
	apply(mf, me, fixed)
	if _, ok := rows()["keep this"]; !ok {
		t.Errorf("bookmarked twt forgotten")
	}

	// Twts that moved into an archive aren't gone.
	old := incoming(t, me, "2023-01-01T10:00:00Z", "old news")
	apply(mf, me, old, fixed)
	if err := s.MarkArchived(mf.ID, old.Hash); err != nil {
		t.Fatal(err)
	}
	apply(mf, me, fixed)
	if st := rows()["old news"]; !st.archived || st.present {
		t.Errorf("archived twt: %+v", st)
	}
	if found("news") != 1 {
		t.Errorf("archived twt not found by search")
	}

	// A feed's archive brings back twts that left the feed for it: a kept
	// one is flagged archived, a forgotten one comes back.
	gone := incoming(t, bob, "2023-06-01T10:00:00Z", "bob's old twt")
	held := incoming(t, bob, "2023-06-02T10:00:00Z", "bob's old root")
	answer := incoming(t, me, "2023-06-03T10:00:00Z", "(#"+held.Hash+") answer")
	apply(bf, bob, gone, held)
	apply(mf, me, fixed, answer)
	apply(bf, bob)
	if r := rows(); r["bob's old root"].archived {
		t.Fatalf("not archived yet: %+v", r)
	}
	if _, err := s.ApplyFeed(ctx, bf.ID, twtxt.Metadata{}, bob, []IncomingTwt{gone, held}, true); err != nil {
		t.Fatal(err)
	}
	r = rows()
	if !r["bob's old twt"].archived || !r["bob's old root"].archived {
		t.Errorf("archive load: %+v", r)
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

// A #tag finds the twts that carry it, any case, and not those that only
// say the word; dates and from: narrow a search to when and whom.
func TestSearchTagsAndDates(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	bob, ann := "https://bob.example/twtxt.txt", "https://ann.example/twtxt.txt"
	bf, _ := s.UpsertFeed(bob, KindFollow, "bob")
	af, _ := s.UpsertFeed(ann, KindFollow, "ann")
	if _, err := s.ApplyFeed(ctx, bf.ID, twtxt.Metadata{}, bob, []IncomingTwt{
		incoming(t, bob, "2024-11-05T10:00:00Z", "Learning #Go today"),
		incoming(t, bob, "2025-12-07T10:00:00Z", "time to go home"),
		incoming(t, bob, "2025-12-07T23:30:00Z", "#golang is not #go-lang"),
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyFeed(ctx, af.ID, twtxt.Metadata{}, ann, []IncomingTwt{
		incoming(t, ann, "2025-12-07T12:00:00Z", "more #go please"),
	}, false); err != nil {
		t.Fatal(err)
	}
	texts := func(q string) []string {
		t.Helper()
		ids, err := s.Search(search.Parse(q, search.Options{DayFirst: true}), 10)
		if err != nil {
			t.Fatal(err)
		}
		twts, err := s.TwtsByIDs(ids)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tw := range twts {
			out = append(out, tw.Text)
		}
		return out
	}
	for q, want := range map[string][]string{
		"#go":                {"more #go please", "Learning #Go today"},
		"#GO from:bob":       {"Learning #Go today"},
		"#go-lang":           {"#golang is not #go-lang"},
		"7 Dec 2025":         {"#golang is not #go-lang", "more #go please", "time to go home"},
		"go 07-12-2025":      {"#golang is not #go-lang", "more #go please", "time to go home"},
		"#go since Dec 2025": {"more #go please"},
		"before 2025":        {"Learning #Go today"},
		"#nothing":           nil,
	} {
		got := texts(q)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q found %q, want %q", q, got, want)
		}
	}
}

// Several twtxters, or several parts of one, can open a database at once,
// also a new one, and write to it: they wait for each other.
func TestOpenedSeveralTimes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			st, err := Open(path)
			if err != nil {
				t.Errorf("opening it: %v", err)
				return
			}
			defer st.Close()
			for n := range 10 {
				f, err := st.UpsertFeed(fmt.Sprintf("https://%d.example/%d.txt", i, n), KindFollow, "x")
				if err != nil {
					t.Errorf("adding a feed: %v", err)
					return
				}
				in := IncomingTwt{Hash: fmt.Sprintf("h%d-%d", i, n), HashVersion: 1}
				in.Created, in.TSRaw, in.Text = time.Unix(int64(n), 0), "2026-01-01T00:00:00Z", "hello"
				if _, err := st.ApplyFeed(context.Background(), f.ID, twtxt.Metadata{}, f.URL, []IncomingTwt{in}, false); err != nil {
					t.Errorf("adding a twt: %v", err)
					return
				}
				if err := st.MarkRead(in.Hash); err != nil {
					t.Errorf("marking: %v", err)
				}
			}
		})
	}
	wg.Wait()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if ts, err := st.AllTwts(); len(ts) != 60 || err != nil {
		t.Errorf("%d twts, %v", len(ts), err)
	}
}
