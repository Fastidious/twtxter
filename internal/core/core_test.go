package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
// convention for "reply in conversation") are placed under the twt of the
// person they address.
func TestRepliesNestUnderAddressee(t *testing.T) {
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
	if _, err := fx.svc.Post(ctx, ReplyText(ix, ix.Lookup(annHash), false)+"hmm"); err != nil {
		t.Fatal(err)
	}
	// A reply to joe (the starter) stays at the top level.
	if _, err := fx.svc.Post(ctx, ReplyText(ix, ix.Lookup(rootHash), false)+"Good question"); err != nil {
		t.Fatal(err)
	}
	ix = fx.index()
	th := ix.Thread(rootHash)
	depth := map[string]int{}
	for _, n := range th.Nodes {
		if n.Twt != nil {
			depth[strings.SplitN(n.Twt.Text, "> ", 2)[len(strings.SplitN(n.Twt.Text, "> ", 2))-1]] = n.Depth
		}
	}
	want := map[string]int{"An answer": 1, "Thanks ann": 2, "Interesting!": 2, "hmm": 2, "Good question": 1}
	for text, d := range want {
		if depth[text] != d {
			t.Errorf("%q at depth %d, want %d (all: %v)", text, depth[text], d, depth)
		}
	}
	if n := ix.ReplyCount(annHash); n != 3 {
		t.Errorf("replies under ann's twt = %d, want 3", n)
	}
	for _, n := range th.Nodes {
		if n.Twt != nil && strings.HasSuffix(n.Twt.Text, "Interesting!") {
			if p := ix.Parent(n.Twt); p == nil || p.Hash != annHash {
				t.Errorf("Parent(reply) = %v, want ann's twt", p)
			}
		}
	}
}

// A reply to the conversation's starter goes under the starter's latest twt
// that spoke to its author, however that twt was threaded; with none, it
// stays at the top level.
func TestRepliesToStarterNestUnderTheirAnswer(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	joe, ann := fx.url("/joe.txt"), fx.url("/ann.txt")
	me := "https://me.example/twtxt.txt"
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	ts := func(m int) string { return twtxt.FormatTimestamp(now.Add(time.Duration(m) * time.Minute)) }
	rootText := "Root question"
	rootHash, _ := twtxt.Hash(joe, mustTS(t, ts(0)), rootText)
	annText := "(#" + rootHash + ") @<joe " + joe + "> An answer"
	annHash, _ := twtxt.Hash(ann, mustTS(t, ts(1)), annText)
	// joe answers ann with ann's hash as the subject (as some clients do).
	joeToAnn := "(#" + annHash + ") @<ann " + ann + "> LOL"
	joeToAnnHash, _ := twtxt.Hash(joe, mustTS(t, ts(2)), joeToAnn)
	joeToMe := "(#" + rootHash + ") @<me " + me + "> Hi me"
	joeToMeHash, _ := twtxt.Hash(joe, mustTS(t, ts(3)), joeToMe)
	annBack := "(#" + rootHash + ") @<joe " + joe + "> Answering back"
	annBackHash, _ := twtxt.Hash(ann, mustTS(t, ts(4)), annBack)
	fx.serve("/joe.txt", ts(0)+"\t"+rootText+"\n"+ts(2)+"\t"+joeToAnn+"\n"+ts(3)+"\t"+joeToMe+"\n")
	fx.serve("/ann.txt", ts(1)+"\t"+annText+"\n"+ts(4)+"\t"+annBack+"\n")
	fx.svc.Follow(ctx, "joe", joe)
	fx.svc.Follow(ctx, "ann", ann)
	fx.sync(false)
	ix := fx.index()
	if p := ix.Parent(ix.Lookup(annBackHash)); p == nil || p.Hash != joeToAnnHash {
		t.Errorf("Parent(ann's answer back) = %v, want joe's LOL", p)
	}

	// "r" on joe's twt to me lands under it.
	if _, err := fx.svc.Post(ctx, ReplyText(ix, ix.Lookup(joeToMeHash), false)+"Hi joe"); err != nil {
		t.Fatal(err)
	}
	ix = fx.index()
	for _, n := range ix.Thread(rootHash).Nodes {
		if n.Twt != nil && strings.HasSuffix(n.Twt.Text, "Hi joe") {
			if p := ix.Parent(n.Twt); p == nil || p.Hash != joeToMeHash {
				t.Errorf("Parent(my reply) = %v, want joe's twt to me", p)
			}
			return
		}
	}
	t.Error("my reply is not in the thread")
}

// "r" lands under the twt it was pressed on, even where the mention alone
// would place it elsewhere: on your own twt (no mention) or on someone's
// earlier twt when they wrote later ones. Edits keep the place.
func TestReplyRemembersItsTwt(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	joe, ann := fx.url("/joe.txt"), fx.url("/ann.txt")
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	ts := func(m int) string { return twtxt.FormatTimestamp(now.Add(time.Duration(m) * time.Minute)) }
	rootText := "Root question"
	rootHash, _ := twtxt.Hash(joe, mustTS(t, ts(0)), rootText)
	ann1 := "(#" + rootHash + ") @<joe " + joe + "> First answer"
	ann1Hash, _ := twtxt.Hash(ann, mustTS(t, ts(1)), ann1)
	ann2 := "(#" + rootHash + ") @<joe " + joe + "> Second answer"
	fx.serve("/joe.txt", ts(0)+"\t"+rootText+"\n")
	fx.serve("/ann.txt", ts(1)+"\t"+ann1+"\n"+ts(2)+"\t"+ann2+"\n")
	fx.svc.Follow(ctx, "joe", joe)
	fx.svc.Follow(ctx, "ann", ann)
	fx.sync(false)
	ix := fx.index()

	toAnn1, err := fx.svc.PostReply(ctx, ReplyText(ix, ix.Lookup(ann1Hash), false)+"On your first", ann1Hash)
	if err != nil {
		t.Fatal(err)
	}
	ix = fx.index()
	toMine, err := fx.svc.PostReply(ctx, ReplyText(ix, ix.Lookup(toAnn1.Hash), false)+"And another thing", toAnn1.Hash)
	if err != nil {
		t.Fatal(err)
	}
	parent := func(ix *Index, hash string) string {
		t.Helper()
		tw := ix.Lookup(hash)
		if tw == nil {
			t.Fatalf("%s not indexed", hash)
		}
		if p := ix.Parent(tw); p != nil {
			return p.Hash
		}
		return ""
	}
	ix = fx.index()
	if p := parent(ix, toAnn1.Hash); p != ann1Hash {
		t.Errorf("reply to ann's first twt is under %s, want %s", p, ann1Hash)
	}
	if p := parent(ix, toMine.Hash); p != toAnn1.Hash {
		t.Errorf("reply to my own twt is under %s, want %s", p, toAnn1.Hash)
	}

	ed, err := fx.svc.Edit(ctx, toAnn1.Hash, ReplyText(ix, ix.Lookup(ann1Hash), false)+"On your very first", true)
	if err != nil {
		t.Fatal(err)
	}
	ix = fx.index()
	if p := parent(ix, ed.Hash); p != ann1Hash {
		t.Errorf("edited reply is under %s, want %s", p, ann1Hash)
	}
	if _, err := fx.svc.Delete(ctx, ed.Hash); err != nil {
		t.Fatal(err)
	}
	if m, _ := fx.svc.Store.ReplyTos(); m[ed.Hash] != "" || m[toAnn1.Hash] != "" {
		t.Errorf("deleted reply still remembered: %v", m)
	}
}

// A reply to the starter (written without remembering its twt, as by
// another client or an older twtxter) goes under the starter's latest
// follow-up for everyone when that is newer than their twt to you.
func TestReplyToStarterFollowsTheirFollowUp(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	joe := fx.url("/joe.txt")
	me := "https://me.example/twtxt.txt"
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	ts := func(m int) string { return twtxt.FormatTimestamp(now.Add(time.Duration(m) * time.Minute)) }
	rootText := "Finished a book"
	rootHash, _ := twtxt.Hash(joe, mustTS(t, ts(0)), rootText)
	toMe := "(#" + rootHash + ") @<me " + me + "> It's about a road trip"
	followUp := "(#" + rootHash + ") Found a source for the film"
	followUpHash, _ := twtxt.Hash(joe, mustTS(t, ts(2)), followUp)
	fx.serve("/joe.txt", ts(0)+"\t"+rootText+"\n"+ts(1)+"\t"+toMe+"\n"+ts(2)+"\t"+followUp+"\n")
	fx.svc.Follow(ctx, "joe", joe)
	fx.sync(false)
	ix := fx.index()
	ch, err := fx.svc.Post(ctx, "(#"+rootHash+") @<joe "+joe+"> Thanks for sharing!")
	if err != nil {
		t.Fatal(err)
	}
	ix = fx.index()
	if p := ix.Parent(ix.Lookup(ch.Hash)); p == nil || p.Hash != followUpHash {
		t.Errorf("Parent(my reply) = %v, want joe's follow-up", p)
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
