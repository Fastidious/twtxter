package core

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

type fixture struct {
	t     *testing.T
	svc   *Service
	srv   *httptest.Server
	mu    sync.Mutex
	feeds map[string]string
	uas   map[string]string
	dir   string
}

func newFixture(t *testing.T) *fixture {
	fx := &fixture{t: t, feeds: map[string]string{}, uas: map[string]string{}, dir: t.TempDir()}
	fx.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fx.mu.Lock()
		defer fx.mu.Unlock()
		fx.uas[r.URL.Path] = r.UserAgent()
		body, ok := fx.feeds[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(fx.srv.Close)
	cfg := config.Default()
	cfg.Me = config.Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: filepath.Join(fx.dir, "twtxt.txt")}
	cfg.Publish.Hook = `env | grep ^TWTXTER_ | sort > "$TWTXTER_FEED_DIR/hook.env"`
	cfg.Archive.MaxTwts = 10
	cfg.Archive.Keep = 3
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fx.svc = New(cfg, st, "test")
	// Setup always creates the feed file; mutate refuses to without one.
	if err := os.WriteFile(cfg.Me.FeedFile, []byte("# nick = me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A publish record, so the safety check doesn't fetch me.url (a host
	// that doesn't exist). Safety check tests clear it.
	fx.svc.setPublishedEntries(0)
	return fx
}

func (fx *fixture) url(path string) string { return fx.srv.URL + path }

func (fx *fixture) serve(path, body string) {
	fx.mu.Lock()
	fx.feeds[path] = body
	fx.mu.Unlock()
}

func (fx *fixture) sync(force bool) []SyncEvent {
	ch := make(chan SyncEvent, 16)
	go fx.svc.Sync(context.Background(), force, ch)
	var evs []SyncEvent
	for ev := range ch {
		evs = append(evs, ev)
	}
	return evs
}

func (fx *fixture) index() *Index {
	ix, err := fx.svc.BuildIndex()
	if err != nil {
		fx.t.Fatal(err)
	}
	return ix
}

func TestEndToEnd(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	joe := fx.url("/joe.txt")
	ann := fx.url("/ann.txt")
	stranger := fx.url("/stranger.txt")

	rootTS := "2025-01-01T10:00:00Z"
	rootHash, _ := twtxt.Hash(joe, mustTS(t, rootTS), "Anyone around?")
	fx.serve("/joe.txt", "# nick = joe\n# follow = ann "+ann+"\n# follow = zed https://zed.example/twtxt.txt\n\n"+
		rootTS+"\tAnyone around?\n")
	annReplyTS := "2025-01-01T11:00:00+02:00"
	annReply := "(#" + rootHash + ") @<joe " + joe + "> yes!"
	annHash, _ := twtxt.Hash(ann, mustTS(t, annReplyTS), annReply)
	fx.serve("/ann.txt", "# nick = annie\n"+annReplyTS+"\t"+annReply+"\n")
	recent := twtxt.FormatTimestamp(time.Now().Add(-time.Hour).UTC())
	fx.serve("/stranger.txt", recent+"\t(#"+annHash+") @<annie "+ann+"> branching off @<me https://me.example/twtxt.txt>\n")

	// Follow joe (writes the follow line into our own feed).
	ch, err := fx.svc.Follow(ctx, "joe", joe)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Action != "follow" || !strings.Contains(read(t, fx.svc.Cfg.Me.FeedFile), "# follow = joe "+joe) {
		t.Fatalf("follow not written: %q", read(t, fx.svc.Cfg.Me.FeedFile))
	}
	if _, err := fx.svc.Follow(ctx, "joe", joe); err == nil {
		t.Errorf("double follow accepted")
	}
	fx.sync(false)

	ix := fx.index()
	tl := ix.Timeline()
	if len(tl) != 1 || tl[0].Hash != rootHash {
		t.Fatalf("timeline = %v", tl)
	}
	if fx.uas["/joe.txt"] != "twtxter/test (+https://me.example/twtxt.txt; @me)" {
		t.Errorf("follower UA = %q", fx.uas["/joe.txt"])
	}
	// joe mentions nobody yet; follow ann and sync -> thread grows.
	if _, err := fx.svc.Follow(ctx, "ann", ann); err != nil {
		t.Fatal(err)
	}
	fx.sync(false)
	ix = fx.index()
	th := ix.Thread(rootHash)
	if th.Size != 2 || len(th.Root.Children) != 1 || th.Root.Children[0].Hash != annHash {
		t.Fatalf("thread = %+v", th.Root)
	}
	// ann's follow line nick is "ann" and her feed says "annie": a
	// different name, but not a change.
	f, _ := fx.svc.Store.FeedByURL(ann)
	if f.NickChange != "" || f.MetaNick != "annie" {
		t.Errorf("nick change = %q, meta nick %q", f.NickChange, f.MetaNick)
	}
	// She renames herself: prompt, and accepting renames the follow.
	fx.serve("/ann.txt", "# nick = anne\n"+annReplyTS+"\t"+annReply+"\n")
	fx.sync(true)
	if f, _ = fx.svc.Store.FeedByURL(ann); f.NickChange != "anne" {
		t.Errorf("nick change = %q", f.NickChange)
	}
	if _, err := fx.svc.AcceptNickChange(ctx, f); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, fx.svc.Cfg.Me.FeedFile), "# follow = anne "+ann) {
		t.Errorf("rename not written")
	}
	// Renaming a follow yourself.
	f, _ = fx.svc.Store.FeedByURL(ann)
	if ch, err := fx.svc.RenameFollow(ctx, f, "Ann from  work"); err != nil || ch.Summary != "renamed anne → Ann_from_work" {
		t.Fatalf("rename: %+v %v", ch, err)
	}
	if f, _ = fx.svc.Store.FeedByURL(ann); f.Nick != "Ann_from_work" || f.NickChange != "" ||
		!strings.Contains(read(t, fx.svc.Cfg.Me.FeedFile), "# follow = Ann_from_work "+ann) {
		t.Errorf("rename not applied: nick %q, feed:\n%s", f.Nick, read(t, fx.svc.Cfg.Me.FeedFile))
	}
	if _, err := fx.svc.RenameFollow(ctx, f, "  "); err == nil {
		t.Errorf("empty nick accepted")
	}

	// The stranger is mentioned by nobody we follow, so peek them directly
	// (as gap-filling / discovery would) and check the anonymous UA.
	if _, err := fx.svc.PeekNow(ctx, stranger); err != nil {
		t.Fatal(err)
	}
	if fx.uas["/stranger.txt"] != "twtxter/test" {
		t.Errorf("peek UA = %q", fx.uas["/stranger.txt"])
	}
	ix = fx.index()
	th = ix.Thread(rootHash)
	if len(th.Nodes) != 3 || th.Nodes[2].Depth != 2 || !th.Forked() {
		t.Errorf("branch not nested: %d nodes", len(th.Nodes))
	}
	if len(ix.Timeline()) != 2 {
		t.Errorf("peek twts must not reach the timeline")
	}
	if m := ix.Mentions(); len(m) != 1 || m[0].FeedURL != stranger || m[0].Read {
		t.Errorf("mentions = %v (must stay unread after a first peek)", m)
	}
	if s := ix.Suggestions(); len(s) != 1 || s[0].Nick != "zed" {
		t.Errorf("suggestions = %+v", s)
	}

	// Reply to joe's root and run the hook.
	reply := ReplyText(ix, ix.Lookup(rootHash), false)
	if reply != "(#"+rootHash+") @<joe "+joe+"> " {
		t.Errorf("reply prefix = %q", reply)
	}
	ch, err = fx.svc.Post(ctx, reply+"me too\nsecond line")
	if err != nil {
		t.Fatal(err)
	}
	if !fx.svc.Unpublished() {
		t.Errorf("unpublished flag not set")
	}
	hr := fx.svc.RunHook(ctx, ch)
	if hr.Err != nil {
		t.Fatalf("hook: %v %s", hr.Err, hr.Output)
	}
	env := read(t, filepath.Join(fx.dir, "hook.env"))
	for _, want := range []string{"TWTXTER_ACTION=post", "TWTXTER_TWT_HASH=" + ch.Hash, "TWTXTER_FEED_FILE=" + fx.svc.Cfg.Me.FeedFile} {
		if !strings.Contains(env, want) {
			t.Errorf("hook env missing %s:\n%s", want, env)
		}
	}
	if fx.svc.Unpublished() {
		t.Errorf("unpublished flag not cleared")
	}
	ix = fx.index()
	th = ix.Thread(rootHash)
	mine := th.Find(ch.Hash)
	if mine == nil || mine.Depth != 1 || !strings.Contains(mine.Twt.Text, "\u2028") {
		t.Fatalf("own reply not in thread")
	}
	if len(ix.Participated()) != 1 {
		t.Errorf("participated = %v", ix.Participated())
	}

	// Edit keeps the timestamp but changes the hash; delete removes it.
	ed, err := fx.svc.Edit(ctx, ch.Hash, reply+"me too (edited)", true)
	if err != nil || ed.Hash == ch.Hash {
		t.Fatalf("edit: %v %s", err, ed.Hash)
	}
	if _, err := fx.svc.Delete(ctx, ed.Hash); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, fx.svc.Cfg.Me.FeedFile), "edited") {
		t.Errorf("delete failed")
	}

	// Unfollow keeps twts for threads but drops them from the timeline.
	if _, err := fx.svc.Unfollow(ctx, ann); err != nil {
		t.Fatal(err)
	}
	ix = fx.index()
	if len(ix.Timeline()) != 1 || ix.Thread(rootHash).Size != 3 {
		t.Errorf("after unfollow: timeline %d thread %d", len(ix.Timeline()), ix.Thread(rootHash).Size)
	}
}

func TestMissingRoot(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	ann := fx.url("/ann.txt")
	fx.serve("/ann.txt", "2025-01-01T11:00:00Z\t(#abcdefg) @<bob "+fx.url("/bob.txt")+"> agreed\n")
	fx.svc.Follow(ctx, "ann", ann)
	fx.sync(false)
	ix := fx.index()
	th := ix.Thread("abcdefg")
	if th.Root.Twt != nil || len(th.Root.Children) != 1 {
		t.Fatalf("thread = %+v", th.Root)
	}
	if len(th.MissingAuthors) != 1 || th.MissingAuthors[0] != fx.url("/bob.txt") {
		t.Errorf("missing authors = %v", th.MissingAuthors)
	}
	conv := ix.Group(ix.Timeline())
	if len(conv) != 1 || conv[0].Root != "abcdefg" || conv[0].RootTwt != nil {
		t.Errorf("group = %+v", conv)
	}
}

func mustTS(t *testing.T, s string) time.Time {
	ts, err := twtxt.ParseTimestamp(s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func read(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Replies written with the conversation's root subject (the twtxt
// convention for "reply in conversation") all sit at the top level, in time
// order, whomever they address; only a branch reply nests.
func TestRepliesInConversationStayFlat(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	joe, ann := fx.url("/joe.txt"), fx.url("/ann.txt")
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	ts := func(m int) string { return twtxt.FormatTimestamp(now.Add(time.Duration(m) * time.Minute)) }
	rootText := "Root question"
	rootHash, _ := twtxt.Hash(joe, mustTS(t, ts(0)), rootText)
	annText := "(#" + rootHash + ") @<joe " + joe + "> An answer"
	annHash, _ := twtxt.Hash(ann, mustTS(t, ts(1)), annText)
	joeLater := "(#" + rootHash + ") @<ann " + ann + "> Thanks ann"
	joeLaterHash, _ := twtxt.Hash(joe, mustTS(t, ts(2)), joeLater)
	fx.serve("/joe.txt", ts(0)+"\t"+rootText+"\n"+ts(2)+"\t"+joeLater+"\n")
	fx.serve("/ann.txt", ts(1)+"\t"+annText+"\n")
	fx.svc.Follow(ctx, "joe", joe)
	fx.svc.Follow(ctx, "ann", ann)
	fx.sync(false)
	ix := fx.index()

	// "r" on ann's twt: conversation subject + mention of ann.
	if _, err := fx.svc.Post(ctx, ReplyText(ix, ix.Lookup(annHash), false)+"Interesting!"); err != nil {
		t.Fatal(err)
	}
	// "R" on ann's twt: her twt is the subject.
	tangent, err := fx.svc.Post(ctx, ReplyText(ix, ix.Lookup(annHash), true)+"A tangent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.Post(ctx, ReplyText(ix, ix.Lookup(rootHash), false)+"Good question"); err != nil {
		t.Fatal(err)
	}
	// "r" on a twt in that branch stays in the branch: it carries the
	// twt's own subject, not the thread's.
	ix = fx.index()
	if got := ReplyText(ix, ix.Lookup(tangent.Hash), false); got != "(#"+annHash+") " {
		t.Errorf("reply prefix in a branch = %q, want ann's twt as the subject", got)
	}
	if _, err := fx.svc.Post(ctx, ReplyText(ix, ix.Lookup(tangent.Hash), false)+"More on that"); err != nil {
		t.Fatal(err)
	}
	ix = fx.index()
	th := ix.Thread(rootHash)
	var got []string
	for _, n := range th.Nodes[1:] {
		_, body := twtxt.SplitAddressing(n.Twt.Text)
		got = append(got, fmt.Sprintf("%d %s", n.Depth, body))
	}
	want := []string{"1 An answer", "2 A tangent", "2 More on that", "1 Thanks ann", "1 Interesting!", "1 Good question"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("thread\n got %q\nwant %q", got, want)
	}
	if n := ix.ReplyCount(annHash); n != 2 {
		t.Errorf("replies under ann's twt = %d, want 2 (the branch)", n)
	}
	if p := ix.Parent(ix.Lookup(joeLaterHash)); p == nil || p.Hash != rootHash {
		t.Errorf("Parent(joe's reply to ann) = %v, want the root", p)
	}
	if m, ok := ix.Addressee(ix.Lookup(joeLaterHash)); !ok || m.URL != ann {
		t.Errorf("Addressee(joe's reply to ann) = %v %v, want ann", m, ok)
	}
}

// "r" on a reply quotes it; on the conversation's first twt it doesn't.
func TestReplyQuote(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	joe, ann := fx.url("/joe.txt"), fx.url("/ann.txt")
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	ts := func(m int) string { return twtxt.FormatTimestamp(now.Add(time.Duration(m) * time.Minute)) }
	rootText := "Root question"
	rootHash, _ := twtxt.Hash(joe, mustTS(t, ts(0)), rootText)
	annText := "(#" + rootHash + ") @<joe " + joe + "> An answer\u2028with a second line\u2028and a third"
	annHash, _ := twtxt.Hash(ann, mustTS(t, ts(1)), annText)
	imgText := "(#" + rootHash + ") @<joe " + joe + "> ![my desk](https://ann.example/desk.jpg)"
	imgHash, _ := twtxt.Hash(ann, mustTS(t, ts(2)), imgText)
	fx.serve("/joe.txt", ts(0)+"\t"+rootText+"\n")
	fx.serve("/ann.txt", ts(1)+"\t"+annText+"\n"+ts(2)+"\t"+imgText+"\n")
	fx.svc.Follow(ctx, "joe", joe)
	fx.svc.Follow(ctx, "ann", ann)
	fx.sync(false)
	ix := fx.index()
	if q := ReplyQuote(ix, ix.Lookup(rootHash)); q != "" {
		t.Errorf("quote of the first twt = %q, want none", q)
	}
	if q, want := ReplyQuote(ix, ix.Lookup(annHash)), "> An answer\n> with a second line…\n\n"; q != want {
		t.Errorf("quote = %q, want %q", q, want)
	}
	if q, want := ReplyQuote(ix, ix.Lookup(imgHash)), "> [image: my desk]\n\n"; q != want {
		t.Errorf("quote of an image = %q, want %q", q, want)
	}
}

// Changing the intervals counts each feed's next fetch again from its last
// one; a failing feed keeps backing off, and peeks use their own interval.
func TestReschedule(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	joe, gone := fx.url("/joe.txt"), fx.url("/gone.txt")
	fx.serve("/joe.txt", "# nick = joe\n# refresh = 7200\n2025-01-01T10:00:00Z\thello\n")
	for nick, u := range map[string]string{"joe": joe, "gone": gone} {
		if _, err := fx.svc.Follow(ctx, nick, u); err != nil {
			t.Fatal(err)
		}
	}
	fx.sync(false)
	next := func(u string) (*store.Feed, time.Duration) {
		feeds, err := fx.svc.Store.Feeds(store.KindFollow)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range feeds {
			if f.URL == u {
				return f, f.NextFetch.Sub(f.LastFetch).Round(time.Second)
			}
		}
		t.Fatalf("no feed %s", u)
		return nil, 0
	}
	if _, d := next(joe); d != 2*time.Hour {
		t.Fatalf("joe's refresh hint not honored: next fetch in %v", d)
	}

	fx.svc.Cfg.Sync.Interval.Duration = 3 * time.Hour
	if err := fx.svc.Reschedule(); err != nil {
		t.Fatal(err)
	}
	if _, d := next(joe); d != 3*time.Hour {
		t.Errorf("joe: next fetch in %v, want 3h", d)
	}
	if f, d := next(gone); f.Failures != 1 || d != 6*time.Hour {
		t.Errorf("gone: %d failures, next fetch in %v, want 6h", f.Failures, d)
	}

	fx.svc.Cfg.Sync.Interval.Duration = time.Minute
	fx.svc.Reschedule()
	if _, d := next(joe); d != 2*time.Hour {
		t.Errorf("joe: next fetch in %v, want the 2h hint", d)
	}
	fx.svc.Cfg.Sync.RespectRefresh = false
	fx.svc.Reschedule()
	if f, d := next(joe); d != time.Minute || !f.NextFetch.Before(time.Now().Add(time.Minute)) {
		t.Errorf("joe: next fetch in %v, want 1m", d)
	}
}
