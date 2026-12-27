package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// SyncEvent reports progress of a sync.
type SyncEvent struct {
	Feed    *store.Feed
	New     []int64 // IDs of new twts
	Err     error
	Done    bool // final event of a sync run
	Total   int  // feeds fetched in this run (on Done)
	Failed  int
	Started bool // first event of a sync run (Total = feeds due)

	// On a pod: Changed says something else is different, such as a mark
	// made on the web, and Copied how many twts the first copy has so far.
	Changed bool
	Copied  int
}

// incomingFrom computes hashes, subjects and mentions for parsed twts.
func incomingFrom(f *twtxt.Feed, hashURL string) []store.IncomingTwt {
	out := make([]store.IncomingTwt, 0, len(f.Twts))
	for _, t := range f.Twts {
		h, v := twtxt.Hash(hashURL, t.Created, t.Text)
		in := store.IncomingTwt{Twt: t, Hash: h, HashVersion: v}
		if strings.HasPrefix(strings.TrimSpace(t.Text), "(") || strings.Contains(t.Text, "@<") {
			doc := twtxt.ParseText(t.Text)
			if doc.Subject != nil {
				in.Subject = doc.Subject.Hash
			}
			for _, m := range doc.Mentions {
				in.Mentions = append(in.Mentions, twtxt.NormalizeFeedURL(m.URL))
			}
		}
		out = append(out, in)
	}
	return out
}

// SyncOwn loads the local feed file into the store and reconciles the follow
// list stored in it with the feeds table.
func (s *Service) SyncOwn(ctx context.Context) ([]int64, error) {
	if s.Pod != nil {
		return nil, nil
	}
	s.ownMu.Lock()
	ff, err := s.LoadOwn()
	s.ownMu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.Cfg.Me.URL == "" {
		return nil, fmt.Errorf("me.url is not configured")
	}
	own, err := s.Store.UpsertFeed(s.Cfg.Me.URL, store.KindOwn, s.Cfg.Me.Nick)
	if err != nil {
		return nil, err
	}
	// Your feed has exactly one record: after me.url changes, the record
	// under the old URL would keep stale copies of your twts.
	if owns, err := s.Store.Feeds(store.KindOwn); err == nil {
		for _, f := range owns {
			if f.ID != own.ID {
				_ = s.Store.DeleteFeed(f.ID)
			}
		}
	}
	parsed := ff.Parse()
	hashURL := parsed.HashURL(s.Cfg.Me.URL)
	res, err := s.Store.ApplyFeed(ctx, own.ID, parsed.Meta, hashURL, incomingFrom(parsed, hashURL), false)
	if err != nil {
		return nil, err
	}
	if len(res.New) > 0 {
		// Your own twts are never unread.
		twts, _ := s.Store.TwtsByIDs(res.New)
		hashes := make([]string, len(twts))
		for i, t := range twts {
			hashes[i] = t.Hash
		}
		_ = s.Store.MarkRead(hashes...)
	}
	_ = s.Store.RecordFetch(own.ID, store.FetchState{Status: 200, OK: true, NextFetch: time.Now().Add(100 * 365 * 24 * time.Hour)})

	// Reconcile follows: the "# follow" lines are the source of truth.
	want := map[string]twtxt.Follow{}
	for _, f := range parsed.Meta.Follows() {
		want[twtxt.NormalizeFeedURL(f.URL)] = f
	}
	existing, err := s.Store.Feeds(store.KindFollow, store.KindPeek)
	if err != nil {
		return res.New, err
	}
	have := map[string]*store.Feed{}
	for _, f := range existing {
		have[twtxt.NormalizeFeedURL(f.URL)] = f
	}
	for key, fl := range want {
		if f, ok := have[key]; ok {
			if f.Kind != store.KindFollow {
				_ = s.Store.SetFeedKind(f.ID, store.KindFollow)
			}
			if fl.Nick != "" && f.Nick != fl.Nick {
				_ = s.Store.SetFeedNick(f.ID, fl.Nick)
			}
			continue
		}
		if _, err := s.Store.UpsertFeed(fl.URL, store.KindFollow, fl.Nick); err != nil {
			return res.New, err
		}
	}
	for key, f := range have {
		if _, ok := want[key]; !ok && f.Kind == store.KindFollow {
			// Unfollowed elsewhere (e.g. edited by hand): keep its twts for
			// threads, but stop treating it as followed.
			_ = s.Store.SetFeedKind(f.ID, store.KindPeek)
		}
	}
	return res.New, nil
}

// Sync fetches due feeds and streams progress on events (closed when done).
// With force, every followed feed is fetched regardless of schedule. On a
// pod, it tells the pod what was marked here and copies what changed there.
func (s *Service) Sync(ctx context.Context, force bool, events chan<- SyncEvent) {
	defer close(events)
	if s.Pod != nil {
		s.syncPod(ctx, events)
		return
	}
	if !s.syncMu.TryLock() {
		events <- SyncEvent{Done: true}
		return
	}
	defer s.syncMu.Unlock()

	newOwn, err := s.SyncOwn(ctx)
	if err != nil {
		events <- SyncEvent{Err: fmt.Errorf("own feed: %w", err)}
	} else if len(newOwn) > 0 {
		events <- SyncEvent{New: newOwn}
	}
	if force {
		_ = s.Store.ScheduleNow(store.KindFollow)
	}
	due, err := s.Store.DueFeeds(time.Now(), store.KindFollow)
	if err != nil {
		events <- SyncEvent{Err: err, Done: true}
		return
	}
	// Phase 1: the feeds you follow.
	events <- SyncEvent{Started: true, Total: len(due)}
	total, failed, fresh := s.fetchAll(ctx, due, events)

	// Phase 2: discovery peeks, and the feeds of everyone on this server
	// (see local.go). Scanning for new candidates reads every twt, so only
	// do it when followed feeds brought something new (or on the first
	// sync), and at most every ten minutes.
	local := s.LocalActive()
	if (s.Cfg.Discovery.Peek || local) && ctx.Err() == nil {
		if err := s.syncLocal(ctx, false); err != nil {
			events <- SyncEvent{Err: fmt.Errorf("listing this server's feeds: %w", err)}
		}
		if s.Cfg.Discovery.Peek && (fresh > 0 || s.lastDiscover.IsZero()) && time.Since(s.lastDiscover) > 10*time.Minute {
			s.lastDiscover = time.Now()
			if err := s.discoverPeeks(); err != nil {
				events <- SyncEvent{Err: err}
			}
		}
		peeks, _ := s.Store.DueFeeds(time.Now(), store.KindPeek)
		if !s.Cfg.Discovery.Peek {
			peeks = slices.DeleteFunc(peeks, func(f *store.Feed) bool { return !s.isLocal(f) })
		}
		if len(peeks) > 0 {
			events <- SyncEvent{Started: true, Total: len(peeks)}
			t, f, _ := s.fetchAll(ctx, peeks, events)
			total, failed = total+t, failed+f
		}
	}
	events <- SyncEvent{Done: true, Total: total, Failed: failed}
}

// fetchAll fetches feeds with bounded concurrency and per-host politeness.
func (s *Service) fetchAll(ctx context.Context, feeds []*store.Feed, events chan<- SyncEvent) (total, failed, fresh int) {
	sem := make(chan struct{}, s.Cfg.Sync.Concurrency)
	var hostMu sync.Mutex
	hosts := map[string]chan struct{}{}
	hostSem := func(u string) chan struct{} {
		hostMu.Lock()
		defer hostMu.Unlock()
		h := store.HostNick(u)
		if hosts[h] == nil {
			hosts[h] = make(chan struct{}, 2)
		}
		return hosts[h]
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, f := range feeds {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(f *store.Feed) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			hs := hostSem(f.URL)
			hs <- struct{}{}
			defer func() { <-hs }()
			ev := s.fetchFeed(ctx, f)
			mu.Lock()
			total++
			if ev.Err != nil {
				failed++
			}
			fresh += len(ev.New)
			mu.Unlock()
			select {
			case events <- ev:
			case <-ctx.Done():
			}
		}(f)
	}
	wg.Wait()
	return total, failed, fresh
}

func (s *Service) interval(f *store.Feed, meta twtxt.Metadata) time.Duration {
	// This server's feeds fill the Local view: they're fetched as often
	// as the ones you follow.
	if f.Kind == store.KindPeek && !s.isLocal(f) {
		return s.Cfg.Discovery.PeekInterval.Duration
	}
	d := s.Cfg.Sync.Interval.Duration
	if s.Cfg.Sync.RespectRefresh {
		if r, ok := meta.Refresh(); ok && r > d {
			d = min(r, 24*time.Hour)
		}
	}
	return d
}

// Reschedule counts each fetched feed's next fetch again from its last one,
// with the intervals now configured, so a changed interval applies right
// away instead of after the wait the old one set. A feed that keeps failing
// keeps backing off. It waits for a sync under way to finish.
func (s *Service) Reschedule() error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	feeds, err := s.Store.Feeds(store.KindFollow, store.KindPeek)
	if err != nil {
		return err
	}
	next := map[int64]time.Time{}
	for _, f := range feeds {
		if f.LastFetch.IsZero() {
			continue // never fetched: due already
		}
		d := s.interval(f, f.Meta)
		if f.Failures > 0 {
			d = fetch.Backoff(d, f.Failures)
		}
		next[f.ID] = f.LastFetch.Add(d)
	}
	return s.Store.SetNextFetch(next)
}

// fetchFeed fetches and stores one feed.
func (s *Service) fetchFeed(ctx context.Context, f *store.Feed) SyncEvent {
	ua := s.FollowerUA()
	if f.Kind != store.KindFollow {
		ua = s.AnonymousUA()
	}
	res := s.Fetcher.Fetch(ctx, fetch.Request{URL: f.URL, ETag: f.ETag, LastModified: f.LastModified, UserAgent: ua})
	ev := SyncEvent{Feed: f}
	state := store.FetchState{Status: res.Status, ETag: res.ETag, LastModified: res.LastModified, PendingRedirect: res.PermanentRedirect}
	if res.Err != nil && errors.Is(ctx.Err(), context.Canceled) {
		// We stopped asking (twtxter quits, or opens another account):
		// that says nothing about the feed, which stays due.
		ev.Err = ctx.Err()
		return ev
	}
	if res.Err != nil {
		state.Error = res.Err.Error()
		var cc *fetch.CertChangedError
		if errors.As(res.Err, &cc) {
			state.CertChange = cc.Server
		}
		state.Failures = f.Failures + 1
		state.NextFetch = time.Now().Add(fetch.Backoff(s.interval(f, f.Meta), state.Failures))
		_ = s.Store.RecordFetch(f.ID, state)
		ev.Err = fmt.Errorf("%s: %w", f.DisplayNick(), res.Err)
		return ev
	}
	state.OK = true
	if res.NotModified {
		state.NextFetch = time.Now().Add(s.interval(f, f.Meta))
		_ = s.Store.RecordFetch(f.ID, state)
		return ev
	}
	parsed := twtxt.ParseBytes(res.Body)
	if len(parsed.Twts) == 0 && len(parsed.Errors) > 0 && len(parsed.Meta.Fields) == 0 {
		state.OK = false
		state.Error = "not a twtxt feed"
		state.Failures = f.Failures + 1
		state.NextFetch = time.Now().Add(fetch.Backoff(s.interval(f, f.Meta), state.Failures))
		_ = s.Store.RecordFetch(f.ID, state)
		ev.Err = fmt.Errorf("%s: not a twtxt feed", f.DisplayNick())
		return ev
	}
	hashURL := parsed.HashURL(f.URL)
	up, err := s.Store.ApplyFeed(ctx, f.ID, parsed.Meta, hashURL, incomingFrom(parsed, hashURL), false)
	if err != nil {
		ev.Err = err
		return ev
	}
	state.NextFetch = time.Now().Add(s.interval(f, parsed.Meta))
	_ = s.Store.RecordFetch(f.ID, state)
	if f.LastOK.IsZero() {
		// A feed's first fetch: its back catalogue is not news, except
		// recent twts that mention you or reply to you. That holds for feeds
		// you follow too (imported with your feed, or just followed): their
		// history is in their feed view, not your inbox.
		s.markBacklogRead(up.New)
		if f.Kind == store.KindPeek {
			// Nor is it news to the interface. A followed feed's twts still
			// count as new, so the timeline fills in as the first sync goes
			// and discovery looks at what they brought.
			up.New = nil
		}
	}
	ev.New = up.New
	return ev
}

// markBacklogRead marks twts read, keeping recent ones addressed to you
// unread so they surface in Mentions.
func (s *Service) markBacklogRead(ids []int64) {
	twts, _ := s.Store.TwtsByIDs(ids)
	if len(twts) == 0 {
		return
	}
	s.ownMu.Lock()
	ff, _ := s.LoadOwn()
	s.ownMu.Unlock()
	mine := map[string]bool{}
	for _, u := range s.OwnURLs(ff) {
		mine[u] = true
	}
	own, _ := s.Store.HashesOf(store.KindOwn)
	cutoff := time.Now().AddDate(0, 0, -7)
	var hashes []string
	for _, t := range twts {
		if t.Created.After(cutoff) {
			if own[t.Subject] {
				continue
			}
			addressed := false
			for _, m := range twtxt.MentionsOf(t.Text) {
				if mine[twtxt.NormalizeFeedURL(m.URL)] {
					addressed = true
					break
				}
			}
			if addressed {
				continue
			}
		}
		hashes = append(hashes, t.Hash)
	}
	_ = s.Store.MarkRead(hashes...)
}

// PeekNow fetches a feed you don't follow right away (anonymous UA). Used
// for discovery and to fill gaps in threads.
func (s *Service) PeekNow(ctx context.Context, url string) (*store.Feed, error) {
	if s.Pod != nil {
		return s.podPeek(ctx, url)
	}
	// Another URL of your feed or one you follow: use that feed rather than
	// fetching a second copy.
	if feeds, err := s.Store.Feeds(store.KindOwn, store.KindFollow); err == nil {
		switch f := declaredBy(feeds)[twtxt.NormalizeFeedURL(url)]; {
		case f == nil:
		case f.Kind == store.KindOwn:
			return f, nil
		default:
			url = f.URL
		}
	}
	s.peekMu.Lock()
	if s.peeking[url] {
		s.peekMu.Unlock()
		return nil, nil
	}
	s.peeking[url] = true
	s.peekMu.Unlock()
	defer func() {
		s.peekMu.Lock()
		delete(s.peeking, url)
		s.peekMu.Unlock()
	}()
	f, err := s.Store.UpsertFeed(url, store.KindPeek, "")
	if err != nil {
		return nil, err
	}
	if !f.LastOK.IsZero() && time.Since(f.LastFetch) < 10*time.Minute {
		return f, nil
	}
	ev := s.fetchFeed(ctx, f)
	if ev.Err != nil {
		return f, ev.Err
	}
	return s.Store.FeedByID(f.ID)
}

// LoadArchive follows the Archive Feeds "prev" chain of a feed by one step,
// starting after the archives already loaded. It returns the number of twts
// added and whether more archives remain.
func (s *Service) LoadArchive(ctx context.Context, feedID int64) (added int, more bool, err error) {
	f, err := s.Store.FeedByID(feedID)
	if err != nil {
		return 0, false, err
	}
	key := fmt.Sprintf("archive-next:%d", f.ID)
	if s.Pod != nil {
		return s.podArchive(ctx, f, key)
	}
	next := s.Store.Get(key)
	if next == "-" {
		return 0, false, nil
	}
	if next == "" {
		p, ok := f.Meta.Prev()
		if !ok {
			return 0, false, nil
		}
		next = twtxt.PrevURL(f.URL, p)
	}
	ua := s.FollowerUA()
	if f.Kind != store.KindFollow {
		ua = s.AnonymousUA()
	}
	res := s.Fetcher.Fetch(ctx, fetch.Request{URL: next, UserAgent: ua})
	if res.Err != nil {
		return 0, true, res.Err
	}
	parsed := twtxt.ParseBytes(res.Body)
	// Archives hash with the main feed's URL.
	hashURL := f.HashURL
	if hashURL == "" {
		hashURL = f.URL
	}
	up, err := s.Store.ApplyFeed(ctx, f.ID, parsed.Meta, hashURL, incomingFrom(parsed, hashURL), true)
	if err != nil {
		return 0, true, err
	}
	// Archived twts are history, not news.
	if twts, _ := s.Store.TwtsByIDs(up.New); len(twts) > 0 {
		hashes := make([]string, len(twts))
		for i, t := range twts {
			hashes[i] = t.Hash
		}
		_ = s.Store.MarkRead(hashes...)
	}
	if p, ok := parsed.Meta.Prev(); ok {
		_ = s.Store.Set(key, twtxt.PrevURL(next, p))
		return len(up.New), true, nil
	}
	_ = s.Store.Set(key, "-")
	return len(up.New), false, nil
}

// HasArchive reports whether a feed has archives that haven't been loaded.
func (s *Service) HasArchive(f *store.Feed) bool {
	if s.Pod != nil {
		// All of a feed on the pod is there already.
		if !f.Archives || f.OnPod {
			return false
		}
	} else if _, ok := f.Meta.Prev(); !ok {
		return false
	}
	return s.Store.Get(fmt.Sprintf("archive-next:%d", f.ID)) != "-"
}
