package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/store"
)

// watching runs Watch, and hands out what it tells.
type watching struct {
	t    *testing.T
	told chan Watched
	done chan struct{}
	stop context.CancelFunc
}

func watch(t *testing.T, s *Service) *watching {
	ctx, stop := context.WithCancel(context.Background())
	w := &watching{t: t, told: make(chan Watched, 64), done: make(chan struct{}), stop: stop}
	go func() {
		defer close(w.done)
		s.Watch(ctx, 0, 5*time.Millisecond, func(at Watched) { w.told <- at })
	}()
	t.Cleanup(w.end)
	return w
}

func (w *watching) end() {
	w.stop()
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		w.t.Error("it doesn't stop")
	}
}

// until waits for news that is as wanted.
func (w *watching) until(what string, ok func(Watched) bool) Watched {
	w.t.Helper()
	late := time.After(5 * time.Second)
	var last Watched
	for {
		select {
		case last = <-w.told:
			if ok(last) {
				return last
			}
		case <-late:
			w.t.Fatalf("never told of %s; last: %+v", what, last)
		}
	}
}

func TestWatchLocalFeed(t *testing.T) {
	fx := newFixture(t)
	joe, file := fx.url("/joe.txt"), fx.svc.Cfg.Me.FeedFile
	feed := "# nick = joe\n2026-01-01T10:00:00Z\told\n"
	fx.serve("/joe.txt", feed)
	own := "# nick = me\n# follow = joe " + joe + "\n2026-01-01T09:00:00Z\tmine\n"
	if err := os.WriteFile(file, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	fx.sync(false)
	w := watch(t, fx.svc)
	if at := w.until("how it is", func(Watched) bool { return true }); at.Unread != 0 || at.Mentions != 0 || at.Copying || at.Missing {
		t.Errorf("at first: %+v", at)
	}
	say := func(text string) {
		feed += time.Now().UTC().Format(time.RFC3339Nano) + "\t" + text + "\n"
		fx.serve("/joe.txt", feed)
		fx.svc.Store.ScheduleNow(store.KindFollow)
	}
	say("news")
	if at := w.until("a twt", func(at Watched) bool { return at.Unread == 1 }); at.Mentions != 0 || len(at.Fresh) != 0 {
		t.Errorf("a new twt: %+v", at)
	}
	say("@<me https://me.example/twtxt.txt> hello")
	at := w.until("a mention", func(at Watched) bool { return at.Unread == 2 })
	if at.Mentions != 1 || len(at.Fresh) != 1 || at.Fresh[0].Nick != "joe" {
		t.Errorf("a mention: %+v", at)
	}
	say("more")
	if at := w.until("a twt after it", func(at Watched) bool { return at.Unread == 3 }); at.Mentions != 1 || len(at.Fresh) != 0 {
		t.Errorf("the mention is told again: %+v", at)
	}

	// The file goes away for a while: who it follows doesn't.
	if err := os.Rename(file, file+".away"); err != nil {
		t.Fatal(err)
	}
	w.until("the file missing", func(at Watched) bool { return at.Missing })
	time.Sleep(50 * time.Millisecond) // a few more looks
	if fs, _ := fx.svc.Store.Feeds(store.KindFollow); len(fs) != 1 {
		t.Errorf("follows %d feeds without the file", len(fs))
	}
	if err := os.Rename(file+".away", file); err != nil {
		t.Fatal(err)
	}
	w.until("the file being back", func(at Watched) bool { return !at.Missing && at.Unread == 3 })
	w.end()
	if b, _ := os.ReadFile(file); string(b) != own {
		t.Errorf("watching changed the feed:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(fx.dir, "hook.env")); err == nil {
		t.Error("watching published the feed")
	}
}

func TestWatchPodAccount(t *testing.T) {
	defer func(d time.Duration) { liveGather = d }(liveGather)
	liveGather = 10 * time.Millisecond
	fx := newPodFixture(t)
	me := fx.pod.URL + "/~ada/twtxt.txt"
	b1 := fx.pod.AddTwt(fx.bob, ago(time.Hour), "@<ada "+me+"> old news")
	w := watch(t, fx.svc)
	if at := w.until("how it is", func(Watched) bool { return true }); !at.Copying {
		t.Errorf("at first: %+v", at)
	}
	if at := w.until("the copy", func(at Watched) bool { return !at.Copying }); at.Unread != 1 || at.Mentions != 1 || len(at.Fresh) != 0 {
		t.Errorf("copied: %+v", at)
	}
	fx.pod.AddTwt(fx.bob, ago(time.Minute), "@<ada "+me+"> hello")
	if at := w.until("a mention", func(at Watched) bool { return at.Unread == 2 }); at.Mentions != 2 || len(at.Fresh) != 1 || at.Fresh[0].Nick != "bobby" {
		t.Errorf("a mention: %+v", at)
	}
	fx.pod.SetUnread(b1, false)
	w.until("one read on the web", func(at Watched) bool { return at.Unread == 1 && at.Mentions == 1 })
	fx.pod.Revoke()
	w.until("being disconnected", func(at Watched) bool { return at.Lost && at.Unread == 1 })
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		t.Error("it's still watched")
	}
}

// Stopping in the middle of a sync says nothing about the feeds: they
// aren't failing, and stay due.
func TestStoppedSyncBlamesNoFeed(t *testing.T) {
	fx := newFixture(t)
	asked := make(chan struct{}, 8)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
	}))
	defer slow.Close()
	if err := os.WriteFile(fx.svc.Cfg.Me.FeedFile, []byte("# nick = me\n# follow = joe "+slow.URL+"/joe.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan SyncEvent, 64)
	go fx.svc.Sync(ctx, false, ch)
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("never fetched")
	}
	cancel()
	for range ch {
	}
	f, err := fx.svc.Store.FeedByURL(slow.URL + "/joe.txt")
	if err != nil {
		t.Fatal(err)
	}
	if f.Failures != 0 || f.Error != "" || f.NextFetch.After(time.Now()) {
		t.Errorf("after stopping: %d failures, %q, next %v", f.Failures, f.Error, f.NextFetch)
	}
	if strings.Contains(f.Error, "canceled") {
		t.Error("it says the feed failed")
	}
}
