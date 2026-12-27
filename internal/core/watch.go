package core

import (
	"context"
	"errors"
	"os"
	"time"

	"git.mills.io/fastidious/twtxter/internal/store"
)

// liveGather is how long Watch waits once a pod says something happened:
// what happens at once goes together. (Tests wait less.)
var liveGather = time.Second

// Watched is how an account that isn't open is doing (see Watch).
type Watched struct {
	Unread   int          // twts in its timeline
	Mentions int          // the unread ones
	Fresh    []*store.Twt // mentions that weren't there the last time, newest first
	Copying  bool         // an account on a pod whose first copy isn't whole yet
	Missing  bool         // its feed file is gone: it isn't synced until that's back
	Lost     bool         // its pod disconnected this app: it isn't watched any more
}

// Watch keeps an account that isn't open up to date until ctx ends: it
// syncs as the open one does, and tells how much there is to read, first of
// all what's there already. It only reads: what waits to be published in a
// local feed waits until that account is open. The first sync is after
// wait; then every says how often to look for feeds that are due.
func (s *Service) Watch(ctx context.Context, wait, every time.Duration, tell func(Watched)) {
	var w Watched
	var news News
	look := func() {
		ix, err := s.BuildIndex()
		if err != nil || ctx.Err() != nil {
			return
		}
		mentions := ix.Mentions()
		w.Unread, w.Mentions, w.Copying = UnreadCount(ix.Timeline()), UnreadCount(mentions), ix.Copying
		w.Fresh = news.Mentions(ix)
		tell(w)
		w.Fresh = nil
	}
	look()
	if !pause(ctx, wait) {
		return
	}
	live := make(chan struct{}, 1)
	if s.Pod != nil {
		go s.Live(ctx, func() {
			select {
			case live <- struct{}{}:
			default: // told already
			}
		})
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if missing := s.FeedMissing(); missing != w.Missing {
			w.Missing = missing
			tell(w)
		}
		if !w.Missing && (s.syncAll(ctx) || w.Copying) {
			look()
		}
		if s.Pod != nil && ctx.Err() == nil {
			if st, _ := s.PodStatus(); st == PodLost {
				w.Lost = true
				tell(w)
				return
			}
		}
		for due := false; !due; {
			select {
			case <-ctx.Done():
				return
			case <-live:
				if !pause(ctx, liveGather) {
					return
				}
				due = true
			case now := <-tick.C:
				// A pod says when there's something to sync.
				due = s.Pod == nil || s.PodDue(now)
			}
		}
	}
}

// syncAll syncs what is due, reporting whether anything changed.
func (s *Service) syncAll(ctx context.Context) (changed bool) {
	ch := make(chan SyncEvent, 64)
	go s.Sync(ctx, false, ch)
	for ev := range ch {
		changed = changed || ev.Changed || len(ev.New) > 0
	}
	return changed
}

// pause waits for d, reporting whether ctx still goes on.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// FeedMissing reports whether the local feed's file isn't there, say on a
// disk that's away. Syncing then would take it for a feed that follows
// nobody.
func (s *Service) FeedMissing() bool {
	if s.Pod != nil {
		return false
	}
	_, err := os.Stat(s.Cfg.Me.FeedFile)
	return errors.Is(err, os.ErrNotExist)
}

// News tells what's new from one index to the next.
type News struct {
	known map[string]bool // mentions, by hash
	begun bool
}

// Mentions returns the unread mentions in ix that weren't in the last
// index, newest first; none the first time, nor while an account on a pod
// is being copied.
func (n *News) Mentions(ix *Index) []*store.Twt {
	if n.known == nil {
		n.known = map[string]bool{}
	}
	var fresh []*store.Twt
	for _, t := range ix.Mentions() {
		if !n.known[t.Hash] {
			n.known[t.Hash] = true
			if n.begun && !t.Read {
				fresh = append(fresh, t)
			}
		}
	}
	n.begun = !ix.Copying
	return fresh
}
