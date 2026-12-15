package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/pod/podtest"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

type podFixture struct {
	t    *testing.T
	pod  *podtest.Pod
	svc  *Service
	file string // the local feed, which nothing may touch
	bob  int64  // followed, elsewhere
	eve  int64  // not followed, on the pod
}

const localFeed = "# nick = me\n# url = https://me.example/twtxt.txt\n2026-01-01T00:00:00Z\tmine\n"

func newPodFixture(t *testing.T) *podFixture {
	p := podtest.New("ada")
	t.Cleanup(p.CloseClientConnections)
	t.Cleanup(p.Close)
	fx := &podFixture{t: t, pod: p, file: filepath.Join(t.TempDir(), "twtxt.txt")}
	fx.bob = p.AddFeed(pod.Feed{Nick: "bob", URL: "https://bob.example/twtxt.txt", Sub: "follow", As: "bobby"})
	fx.eve = p.AddFeed(pod.Feed{Nick: "eve", Local: true})
	if err := os.WriteFile(fx.file, []byte(localFeed), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fx.svc = NewOnPod(fx.config(), st, pod.New(p.URL, podtest.Token, "test"), "test")
	return fx
}

func (fx *podFixture) config() *config.Config {
	cfg := config.Default()
	cfg.Me = config.Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: fx.file}
	cfg.Publish.Hook = "touch " + fx.file + ".published"
	cfg.Pod = config.Pod{URL: fx.pod.URL, Nick: "ada"}
	return cfg
}

func (fx *podFixture) sync() (changed bool, added int, err error) {
	ch := make(chan SyncEvent, 64)
	go fx.svc.Sync(context.Background(), false, ch)
	for ev := range ch {
		changed, added = changed || ev.Changed, added+len(ev.New)
		if ev.Done {
			err = ev.Err
		}
	}
	return changed, added, err
}

func (fx *podFixture) mustSync() {
	fx.t.Helper()
	if _, _, err := fx.sync(); err != nil {
		fx.t.Fatal(err)
	}
}

func (fx *podFixture) index() *Index {
	fx.t.Helper()
	ix, err := fx.svc.BuildIndex()
	if err != nil {
		fx.t.Fatal(err)
	}
	return ix
}

func texts(ts []*store.Twt) string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Text)
	}
	return strings.Join(out, "|")
}

// twt is the one with a hash, nil when it isn't here.
func (fx *podFixture) twt(hash string) *store.Twt {
	fx.t.Helper()
	if ts := fx.index().ByHash[hash]; len(ts) > 0 {
		return ts[0]
	}
	return nil
}

func ago(d time.Duration) time.Time { return time.Now().Add(-d).Truncate(time.Second) }

func TestPodCopiesTheAccount(t *testing.T) {
	fx := newPodFixture(t)
	fx.pod.PageSize = 2
	mine := fx.pod.AddTwt(1, ago(5*time.Hour), "from ada")
	b1 := fx.pod.AddTwt(fx.bob, ago(4*time.Hour), "bob one")
	b2 := fx.pod.AddTwt(fx.bob, ago(3*time.Hour), "bob two")
	e1 := fx.pod.AddTwt(fx.eve, ago(2*time.Hour), "eve on the pod")
	fx.pod.AddTwt(1, ago(time.Hour), "from ada again")
	fx.pod.SetUnread(b1, false)
	fx.pod.SetMark("bookmark", b1, true)

	if !fx.index().Copying {
		t.Error("before the first copy, the index doesn't say it's copying")
	}
	fx.mustSync()
	ix := fx.index()
	if ix.Copying {
		t.Error("still copying after a whole sync")
	}
	if got := texts(ix.Timeline()); got != "from ada again|bob two|bob one|from ada" {
		t.Errorf("timeline: %s", got)
	}
	if got := texts(ix.Community()); got != "from ada again|eve on the pod|from ada" {
		t.Errorf("pod: %s", got)
	}
	if !ix.OwnHashes[mine] || ix.OwnHashes[e1] {
		t.Error("own twts aren't known by the account's feed")
	}
	if f := ix.FeedByURL["https://bob.example/twtxt.txt"]; f == nil || f.DisplayNick() != "bobby" || f.Kind != store.KindFollow {
		t.Errorf("bob: %+v", f)
	}
	for h, read := range map[string]bool{b1: true, b2: false, e1: true, mine: true} {
		if got := fx.twt(h); got == nil || got.Read != read {
			t.Errorf("%s read = %v, want %v", h, got != nil && got.Read, read)
		}
	}
	if !fx.twt(b1).Marked {
		t.Error("the bookmark isn't here")
	}
	if changed, added, _ := fx.sync(); changed || added != 0 {
		t.Errorf("a sync with nothing new says changed %v, %d new", changed, added)
	}
}

func TestPodChangesArrive(t *testing.T) {
	fx := newPodFixture(t)
	b1 := fx.pod.AddTwt(fx.bob, ago(3*time.Hour), "bob one")
	fx.mustSync()

	fx.pod.SetUnread(b1, false) // read on the web
	if changed, added, _ := fx.sync(); !changed || added != 0 {
		t.Errorf("read elsewhere: changed %v, %d new", changed, added)
	}
	if !fx.twt(b1).Read {
		t.Error("still unread")
	}
	fx.pod.RemoveTwt(b1)
	b2 := fx.pod.AddTwt(fx.bob, ago(time.Hour), "bob two")
	fx.mustSync()
	if got := texts(fx.index().Timeline()); got != "bob two" {
		t.Errorf("timeline: %s", got)
	}
	if fx.twt(b2).Read {
		t.Error("a new twt came read")
	}
	fx.pod.SetFilters(pod.Filter{Kind: "keyword", Value: "two", Action: "hide"})
	fx.pod.SetMark("mute-feed", strconv.FormatInt(fx.eve, 10), true)
	fx.pod.AddTwt(fx.eve, ago(time.Minute), "muted")
	fx.mustSync()
	if got := texts(fx.index().Timeline()) + texts(fx.index().Community()); got != "" {
		t.Errorf("the account's filter or mute doesn't apply: %s", got)
	}
}

// What a feed wrote before it was followed, or before it joined the pod, is
// behind the cursor.
func TestPodLoadsOlderTwtsOfNewFeeds(t *testing.T) {
	fx := newPodFixture(t)
	fx.pod.PageSize = 2
	carol := fx.pod.AddFeed(pod.Feed{Nick: "carol", URL: "https://carol.example/twtxt.txt"})
	for i := range 5 {
		fx.pod.AddTwt(carol, ago(time.Duration(10-i)*time.Hour), fmt.Sprint("carol ", i))
	}
	fx.pod.AddTwt(fx.bob, ago(time.Hour), "bob")
	fx.mustSync()
	if fx.index().FeedByURL["https://carol.example/twtxt.txt"] != nil {
		t.Fatal("carol is known already: the test shows nothing")
	}
	if _, err := fx.svc.Follow(context.Background(), "caro", "https://carol.example/twtxt.txt"); err != nil {
		t.Fatal(err)
	}
	if got := texts(fx.index().Timeline()); got != "bob|carol 4|carol 3|carol 2|carol 1|carol 0" {
		t.Errorf("timeline: %s", got)
	}
	fx.pod.Calls()
	fx.mustSync()
	if calls := fx.pod.Calls(); len(calls) != 1 {
		t.Errorf("loaded again: %v", calls)
	}
	if _, err := fx.svc.Unfollow(context.Background(), "https://carol.example/twtxt.txt"); err != nil {
		t.Fatal(err)
	}
	if got := texts(fx.index().Timeline()); got != "bob" {
		t.Errorf("after unfollowing: %s", got)
	}
}

func TestPodMarksWaitOffline(t *testing.T) {
	fx := newPodFixture(t)
	b1 := fx.pod.AddTwt(fx.bob, ago(3*time.Hour), "bob one")
	b2 := fx.pod.AddTwt(fx.bob, ago(2*time.Hour), "bob two")
	fx.mustSync()

	fx.pod.Fail(func(*http.Request) int { return 503 })
	bobKey := twtxt.NormalizeFeedURL("https://bob.example/twtxt.txt")
	for _, err := range []error{
		fx.svc.MarkRead(true, b1, b2), fx.svc.MarkRead(false, b2), fx.svc.SetBookmark(b1, true),
		fx.svc.SetMute(store.MuteThread, b2, true), fx.svc.SetMute(store.MuteFeed, bobKey, true), fx.svc.SetMute(store.MuteFeed, bobKey, false),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := fx.sync(); err == nil {
		t.Fatal("a sync with the pod down went well")
	}
	if st, _ := fx.svc.PodStatus(); st != PodOffline {
		t.Errorf("status %v, want offline", st)
	}
	if err := fx.svc.PodError(&pod.Unreachable{Err: fmt.Errorf("dial tcp: %w", errors.New("connection refused"))}); err.Error() != "can't reach "+fx.svc.Pod.Host()+" (connection refused)" {
		t.Errorf("unreachable: %v", err)
	}
	if !fx.twt(b1).Read || fx.twt(b2).Read || !fx.twt(b1).Marked {
		t.Error("the marks don't show while offline")
	}

	// The pod is back, but won't take marks: its snapshot still has the
	// twt as unread, and must not undo what waits.
	fx.pod.Fail(nil)
	fx.pod.SetMark("bookmark", b2, true)
	fx.mustSync()
	if st, _ := fx.svc.PodStatus(); st != PodOnline {
		t.Errorf("status %v, want online", st)
	}
	if fx.pod.Unread(b1) || !fx.pod.Unread(b2) || !fx.pod.Marked("bookmark", b1) || !fx.pod.Marked("mute-thread", b2) || fx.pod.Marked("mute-feed", strconv.FormatInt(fx.bob, 10)) {
		t.Error("the marks didn't all arrive")
	}
	if n := fx.svc.Store.Waiting(); n != 0 {
		t.Errorf("%d marks still wait", n)
	}
	if !fx.twt(b1).Read || !fx.twt(b2).Marked {
		t.Error("after the sync, the two differ")
	}
}

// A mark made while a sync is under way isn't undone by that sync.
func TestPodSnapshotKeepsWaitingMarks(t *testing.T) {
	fx := newPodFixture(t)
	b1 := fx.pod.AddTwt(fx.bob, ago(3*time.Hour), "bob one")
	fx.mustSync()
	once := false
	fx.pod.Fail(func(r *http.Request) int {
		if r.URL.Path == "/api/sync" && !once {
			once = true // the marks were sent: this one comes too late for it
			_ = fx.svc.MarkRead(true, b1)
			_ = fx.svc.SetBookmark(b1, true)
		}
		return 0
	})
	fx.mustSync()
	if tw := fx.twt(b1); !tw.Read || !tw.Marked {
		t.Errorf("read %v, bookmarked %v: the snapshot undid them", tw.Read, tw.Marked)
	}
	if n := fx.svc.Store.Waiting(); n != 2 {
		t.Errorf("%d marks wait, want 2", n)
	}
	fx.mustSync()
	if fx.pod.Unread(b1) || !fx.pod.Marked("bookmark", b1) {
		t.Error("they never arrived")
	}
}

func TestPodWrites(t *testing.T) {
	fx := newPodFixture(t)
	ctx := context.Background()
	b1 := fx.pod.AddTwt(fx.bob, ago(3*time.Hour), "bob one")
	fx.mustSync()

	post, err := fx.svc.Post(ctx, "hello\nthere")
	if err != nil {
		t.Fatal(err)
	}
	if tw := fx.twt(post.Hash); tw == nil || !fx.index().OwnHashes[post.Hash] {
		t.Fatal("the post isn't here")
	}
	reply, err := fx.svc.Post(ctx, "(#"+b1+") @<bob https://bob.example/twtxt.txt> helo")
	if err != nil {
		t.Fatal(err)
	}
	edit, err := fx.svc.Edit(ctx, reply.Hash, "(#"+b1+") @<bob https://bob.example/twtxt.txt> hello", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := fx.pod.Texts(1); !slices.Contains(got, "(#"+b1+") @<bob https://bob.example/twtxt.txt> hello") || len(got) != 2 {
		t.Errorf("on the pod: %q", got)
	}
	if fx.twt(edit.Hash) == nil || edit.Was != reply.Hash {
		t.Errorf("edit: %+v", edit)
	}
	if _, err := fx.svc.Delete(ctx, post.Hash); err != nil {
		t.Fatal(err)
	}
	if got := fx.pod.Texts(1); len(got) != 1 {
		t.Errorf("after deleting: %q", got)
	}
	if _, err := fx.svc.Post(ctx, "refuse me"); err == nil || !strings.Contains(err.Error(), "can't be posted") {
		t.Errorf("refused post: %v", err)
	}
	if _, err := fx.svc.Follow(ctx, "bob", "https://bob.example/twtxt.txt"); err == nil {
		t.Error("followed a feed twice")
	}
	if _, err := fx.svc.RenameFollow(ctx, fx.index().FeedByURL["https://bob.example/twtxt.txt"], "robert"); err != nil {
		t.Fatal(err)
	}
	if f := fx.pod.Feed(fx.bob); f.As != "robert" {
		t.Errorf("renamed to %q", f.As)
	}
	md, err := fx.svc.OwnMetadata()
	if err != nil {
		t.Fatal(err)
	}
	md.Description, md.Links = "a person", []string{"My site https://ada.example"}
	if _, err := fx.svc.SetMetadata(ctx, md); err != nil {
		t.Fatal(err)
	}
	if p := fx.pod.SavedProfile(); p.Description != "a person" || len(p.Links) != 1 || p.Links[0] != (pod.Link{Title: "My site", URL: "https://ada.example"}) {
		t.Errorf("profile: %+v", p)
	}
	if md, _ = fx.svc.OwnMetadata(); md.Description != "a person" || !slices.Equal(md.Links, []string{"My site https://ada.example"}) {
		t.Errorf("read back: %+v", md)
	}
	if ch, err := fx.svc.FollowMany(ctx, []twtxt.Follow{{Nick: "bob", URL: "https://bob.example/twtxt.txt"}, {Nick: "dan", URL: "https://dan.example/twtxt.txt"}}); err != nil || ch.Summary != "followed 1 feed" {
		t.Errorf("follow many: %+v %v", ch, err)
	}
}

// Whatever happens on the pod, the local feed's file stays as it was and
// its publish command never runs.
func TestPodNeverTouchesTheLocalFeed(t *testing.T) {
	fx := newPodFixture(t)
	ctx := context.Background()
	fx.mustSync()
	post, err := fx.svc.Post(ctx, "hello")
	if err != nil {
		t.Fatal(err)
	}
	edit, _ := fx.svc.Edit(ctx, post.Hash, "hello again", true)
	fx.svc.Delete(ctx, edit.Hash)
	fx.svc.Follow(ctx, "dan", "https://dan.example/twtxt.txt")
	fx.svc.RenameFollow(ctx, fx.index().FeedByURL["https://dan.example/twtxt.txt"], "danny")
	fx.svc.Unfollow(ctx, "https://dan.example/twtxt.txt")
	fx.svc.SetMetadata(ctx, Metadata{Description: "x"})
	fx.svc.SyncOwn(ctx)
	if res := fx.svc.RunHookWith(ctx, "touch "+fx.file+".published", time.Second, Change{Action: "post"}); !res.Skipped {
		t.Error("the publish command ran")
	}
	if _, err := fx.svc.mutate(func(ff *twtxt.FeedFile) (Change, error) { return Change{}, nil }); err == nil {
		t.Error("the feed file can be changed")
	}
	if b, _ := os.ReadFile(fx.file); string(b) != localFeed {
		t.Errorf("the local feed changed:\n%s", b)
	}
	if list, _ := filepath.Glob(filepath.Join(filepath.Dir(fx.file), "*")); len(list) != 1 {
		t.Errorf("files appeared beside it: %v", list)
	}
}

func TestPodPostWithoutAnAnswer(t *testing.T) {
	fx := newPodFixture(t)
	ctx := context.Background()
	fx.mustSync()

	// It was posted, and the copy shows that: no error.
	fx.pod.LoseAnswer()
	ch, err := fx.svc.Post(ctx, "once @<bob https://bob.example/twtxt.txt>")
	if err != nil || ch.Hash == "" {
		t.Fatalf("%+v %v", ch, err)
	}

	// Now the pod is gone right after: unknown until it's back, and then
	// posting it again finds the one that made it.
	fx.pod.LoseAnswer()
	fx.pod.Fail(func(r *http.Request) int {
		if r.Method == "GET" {
			return 503
		}
		return 0
	})
	if _, err := fx.svc.Post(ctx, "twice"); err == nil {
		t.Fatal("no error, though nobody knows")
	}
	if _, err := fx.svc.Post(ctx, "twice"); err == nil {
		t.Fatal("posted again without knowing")
	}
	fx.pod.Fail(nil)
	if _, err := fx.svc.Post(ctx, "twice"); err != nil {
		t.Fatal(err)
	}
	if got := fx.pod.Texts(1); len(got) != 2 {
		t.Errorf("on the pod: %q", got)
	}
	// Saying the same again later is posting again.
	fx.pod.Calls()
	if _, err := fx.svc.Post(ctx, "twice"); err != nil {
		t.Fatal(err)
	}
	if calls := fx.pod.Calls(); !slices.Contains(calls, "POST /api/twts") {
		t.Errorf("not posted again: %v", calls)
	}
}

func TestPodHold(t *testing.T) {
	fx := newPodFixture(t)
	ctx := context.Background()
	fx.mustSync()
	until := time.Now().Add(5 * time.Minute)
	fx.pod.HoldUntil(until)
	ch, err := fx.svc.Post(ctx, "wait for it")
	if err != nil {
		t.Fatal(err)
	}
	h, ok := fx.svc.Holding()
	if !ok || h.Until.UnixMilli() != until.UnixMilli() || !fx.svc.Held(ch.Hash) {
		t.Fatalf("holding %v: %+v", ok, h)
	}
	if err := fx.svc.ReleasePod(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := fx.svc.Holding(); ok || fx.svc.Held(ch.Hash) {
		t.Error("still held after publishing")
	}
}

func TestPodStartsOver(t *testing.T) {
	fx := newPodFixture(t)
	b1 := fx.pod.AddTwt(fx.bob, ago(3*time.Hour), "bob one")
	fx.mustSync()
	fx.pod.Fail(func(r *http.Request) int {
		if r.URL.Path == "/api/read" {
			return 503
		}
		return 0
	})
	_ = fx.svc.MarkRead(true, b1)
	_, _, _ = fx.sync()
	fx.pod.Fail(nil)
	fx.pod.Restore()
	fx.mustSync()
	ix := fx.index()
	if got := texts(ix.Timeline()); got != "bob one" || ix.Copying {
		t.Errorf("after starting over: %s, copying %v", got, ix.Copying)
	}
	if !fx.twt(b1).Read || fx.pod.Unread(b1) {
		t.Error("the mark that waited is lost")
	}
}

func TestPodDisconnected(t *testing.T) {
	fx := newPodFixture(t)
	fx.pod.AddTwt(fx.bob, ago(time.Hour), "bob one")
	fx.mustSync()
	fx.pod.Revoke()
	if _, _, err := fx.sync(); !pod.Disconnected(err) {
		t.Errorf("sync: %v", err)
	}
	if st, _ := fx.svc.PodStatus(); st != PodLost {
		t.Errorf("status %v", st)
	}
	if got := texts(fx.index().Timeline()); got != "bob one" {
		t.Errorf("what was copied is gone: %q", got)
	}
	if _, err := fx.svc.Post(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "connect again") {
		t.Errorf("post: %v", err)
	}
	// And with no token from the start.
	svc := NewOnPod(fx.config(), fx.svc.Store, pod.New(fx.pod.URL, "", "test"), "test")
	if st, _ := svc.PodStatus(); st != PodLost {
		t.Errorf("without a token: %v", st)
	}
	if svc.Cfg.Me.URL != fx.pod.URL+"/~ada/twtxt.txt" {
		t.Errorf("own URL %q", svc.Cfg.Me.URL)
	}
}

func TestPodLookupsOutsideTheCopy(t *testing.T) {
	fx := newPodFixture(t)
	ctx := context.Background()
	dan := fx.pod.AddFeed(pod.Feed{Nick: "dan", URL: "https://dan.example/twtxt.txt"})
	root := fx.pod.AddTwt(dan, ago(5*time.Hour), "dan starts")
	fx.pod.AddTwt(dan, ago(4*time.Hour), "(#"+root+") dan goes on")
	kept := fx.pod.AddTwt(dan, ago(3*time.Hour), "dan worth keeping")
	fx.pod.AddTwt(fx.bob, ago(2*time.Hour), "(#"+root+") bob answers")
	fx.pod.SetMark("bookmark", kept, true)
	fx.pod.SetMark("bookmark", "gonegon", true)
	fx.pod.AddArchive(dan, "old one", "old two")
	fx.pod.AddArchive(dan, "older")
	fx.mustSync()
	if tw := fx.twt(kept); tw == nil || !tw.Marked || !tw.Read {
		t.Errorf("the bookmarked twt: %+v", tw)
	}
	fx.pod.Calls()
	fx.mustSync()
	if calls := fx.pod.Calls(); len(calls) != 1 {
		t.Errorf("asks again for a bookmark that's gone: %v", calls)
	}
	if fx.twt(root) != nil {
		t.Fatal("the conversation's start is here already")
	}
	if added, err := fx.svc.PodConversation(ctx, root); err != nil || !added {
		t.Errorf("conversation: %v %v", added, err)
	}
	if added, _ := fx.svc.PodConversation(ctx, root); added {
		t.Error("the same again counts as added")
	}
	if fx.twt(root) == nil {
		t.Error("its start isn't here")
	}

	f, err := fx.svc.PeekNow(ctx, "https://dan.example/twtxt.txt")
	if err != nil || f.Kind != store.KindPeek || !fx.svc.HasArchive(f) {
		t.Fatalf("peek: %+v %v", f, err)
	}
	if n, more, err := fx.svc.LoadArchive(ctx, f.ID); n != 2 || !more || err != nil {
		t.Errorf("archive: %d %v %v", n, more, err)
	}
	if n, more, err := fx.svc.LoadArchive(ctx, f.ID); n != 1 || more || err != nil || fx.svc.HasArchive(f) {
		t.Errorf("the last archive: %d %v %v", n, more, err)
	}
	if _, err := fx.svc.PeekNow(ctx, "https://nobody.example/twtxt.txt"); err == nil {
		t.Error("peeked at nothing")
	}
	// A feed the pod can't fetch has its own trouble: the pod is fine.
	fx.pod.AddFeed(pod.Feed{Nick: "down", URL: "https://down.example/twtxt.txt", Error: "no such host"})
	if f, err := fx.svc.PeekNow(ctx, "https://down.example/twtxt.txt"); err != nil || f.Error != "no such host" {
		t.Errorf("a feed that's down: %+v %v", f, err)
	}
	if st, _ := fx.svc.PodStatus(); st != PodOnline {
		t.Errorf("status %v after a feed that's down", st)
	}

	fx.pod.Suggest("dan", "https://dan.example/twtxt.txt", "eve", "bob")
	fx.pod.Suggest("bob", "https://bob.example/twtxt.txt", "eve")
	fx.svc.PeekSuggestions(ctx, nil, 0)
	sugg := fx.index().Suggestions()
	if len(sugg) != 1 || sugg[0].Nick != "dan" || !slices.Equal(sugg[0].FollowedBy, []string{"bob", "eve"}) {
		t.Errorf("suggestions: %+v", sugg)
	}
}

func TestPodLive(t *testing.T) {
	fx := newPodFixture(t)
	fx.mustSync()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	told := make(chan struct{}, 64)
	done := make(chan struct{})
	go func() {
		fx.svc.Live(ctx, func() { told <- struct{}{} })
		close(done)
	}()
	wait := func(what string) {
		t.Helper()
		select {
		case <-told:
		case <-time.After(5 * time.Second):
			t.Fatal("not told of " + what)
		}
	}
	wait("the stream opening")
	fx.pod.AddTwt(fx.bob, ago(time.Minute), "news")
	wait("a new twt")
	fx.pod.Revoke()
	wait("the app being disconnected")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("keeps trying after being disconnected")
	}
	if st, _ := fx.svc.PodStatus(); st != PodLost {
		t.Errorf("status %v", st)
	}
}
