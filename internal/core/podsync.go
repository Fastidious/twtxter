package core

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// An account on a pod. The pod fetches feeds, keeps your own and knows
// what you've read; twtxter copies all that into its store, so everything
// else (the index, the interface) works as with a local feed, offline too.
// A sync first tells the pod what you marked here, then asks for what
// changed there. Live says when to.

// What the store keeps about the copy.
const (
	keyPodCursor  = "pod_cursor"   // where the last page ended
	keyPodFeeds   = "pod_feeds"    // names the state of the account's feeds
	keyPodCopied  = "pod_copied"   // "1" once the first copy is whole
	keyPodFilters = "pod_filters"  // the account's filters (JSON)
	keyPodSuggest = "pod_discover" // the pod's suggestions (JSON)
	keyPodLost    = "pod_lost"     // bookmarked twts the pod doesn't have (JSON)
	keyPodUnsure  = "pod_unsure"   // a post whose answer never came (JSON)
)

// PodPoll is how often to sync without being told that something changed.
const PodPoll = 5 * time.Minute

// NewOnPod wires a Service for the account cfg.Pod names, with st its copy.
// cfg loses its local feed (see config.UsePod): pass one of its own.
func NewOnPod(cfg *config.Config, st *store.Store, client *pod.Client, version string) *Service {
	feedURL := ""
	if own, err := st.Feeds(store.KindOwn); err == nil && len(own) > 0 {
		feedURL = own[0].URL
	}
	cfg.UsePod(feedURL)
	s := New(cfg, st, version)
	s.Pod = client
	if client.Token == "" {
		s.podState.err = errNoToken
	}
	return s
}

// PodStatus says how the connection to the pod is doing.
type PodStatus int

const (
	PodOnline  PodStatus = iota
	PodOffline           // it can't be reached, or is in trouble: what's saved still works
	PodLost              // it disconnected this app: connect again
)

type podState struct {
	err    error     // of the last exchange, nil if it went well
	synced time.Time // when the last sync finished well
}

// errNoToken stands in for the pod's answer when there's no token to ask
// with.
var errNoToken error = &pod.Error{Status: 401, Code: "app_disconnected", Title: "This app isn't connected to the pod any more"}

// PodStatus reports the state of the connection, and what went wrong.
func (s *Service) PodStatus() (PodStatus, error) {
	s.podMu.Lock()
	defer s.podMu.Unlock()
	switch err := s.podState.err; {
	case err == nil:
		return PodOnline, nil
	case pod.Disconnected(err):
		return PodLost, err
	default:
		return PodOffline, err
	}
}

// PodDue reports whether it's time to sync without having been told to.
func (s *Service) PodDue(now time.Time) bool {
	s.podMu.Lock()
	defer s.podMu.Unlock()
	return now.Sub(s.podState.synced) >= PodPoll
}

// podAnswered notes how an exchange with the pod went. Being told no is an
// answer too: only not reaching it, its being in trouble, or not being
// known says something about the connection.
func (s *Service) podAnswered(err error) error {
	var gone *pod.Unreachable
	var e *pod.Error
	s.podMu.Lock()
	defer s.podMu.Unlock()
	switch {
	case err == nil || pod.Refused(err):
		s.podState.err = nil
	case errors.Is(err, context.Canceled): // we stopped asking
	case errors.As(err, &gone) || errors.As(err, &e):
		s.podState.err = err
	}
	return err
}

// copying reports whether the account's first copy isn't whole yet.
func (s *Service) copying() bool { return s.Pod != nil && s.Store.Get(keyPodCopied) == "" }

// syncPod is Sync on a pod.
func (s *Service) syncPod(ctx context.Context, events chan<- SyncEvent) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	res, err := s.pull(ctx, func(copied int) { events <- SyncEvent{Copied: copied} })
	if len(res.New) > 0 || res.Changed {
		events <- SyncEvent{New: res.New, Changed: res.Changed}
	}
	events <- SyncEvent{Done: true, Err: err}
}

// pull brings the copy up to date (syncMu held): it sends the marks that
// wait, then stores what changed. progress, if set, hears how many twts a
// first copy has so far.
func (s *Service) pull(ctx context.Context, progress func(copied int)) (store.PodResult, error) {
	var res store.PodResult
	if s.Pod.Token == "" {
		return res, s.podAnswered(errNoToken)
	}
	if err := s.sendMarks(ctx); err != nil {
		return res, s.podAnswered(err)
	}
	note := func(r store.PodResult) {
		res.New = append(res.New, r.New...)
		res.Changed = res.Changed || r.Changed
	}
	cursor, tag, first := s.Store.Get(keyPodCursor), s.Store.Get(keyPodFeeds), s.copying()
	copied := 0
	for more, again := true, false; more; {
		page, err := s.Pod.Changes(ctx, cursor, tag)
		if err != nil {
			return res, s.podAnswered(err)
		}
		if page.Reset {
			if again {
				return res, s.podAnswered(&pod.Error{Status: 200, Title: "the pod keeps asking to start over"})
			}
			// Its database is another one, or an older copy put back.
			if err := s.Store.ResetPod(keyPodCursor, keyPodFeeds, keyPodCopied, keyPodLost); err != nil {
				return res, err
			}
			cursor, tag, first, again = "", "", true, true
			res.Changed = true
			continue
		}
		cursor, more = page.Cursor, page.More
		kv := map[string]string{keyPodCursor: cursor}
		if acc := page.Account; acc != nil {
			filters, _ := json.Marshal(acc.Filters)
			kv[keyPodFeeds], kv[keyPodCopied], kv[keyPodFilters] = acc.FeedsTag, "1", string(filters)
			if kv[keyPodFilters] != s.Store.Get(keyPodFilters) {
				res.Changed = true
			}
		}
		r, err := s.Store.ApplyPod(ctx, store.PodPage{Feeds: page.Feeds, Twts: podTwts(page.Twts), Gone: page.Gone, Account: page.Account, KV: kv, First: first && !more})
		if err != nil {
			return res, err
		}
		note(r)
		if page.Account != nil && s.keepPodHold(page.Account.Hold) {
			res.Changed = true
		}
		if copied += len(page.Twts); first && progress != nil {
			progress(copied)
		}
	}
	// The older twts of feeds just followed, or new on the pod, changed
	// before the cursor.
	todo, err := s.Store.PodFeedsToLoad()
	if err != nil {
		return res, err
	}
	for _, f := range todo {
		r, err := s.loadPodFeed(ctx, f.PodID, f.Cursor)
		note(r)
		if err != nil && !pod.Refused(err) {
			return res, s.podAnswered(err)
		}
	}
	r, err := s.loadBookmarks(ctx)
	note(r)
	if err != nil {
		return res, s.podAnswered(err)
	}
	s.podMu.Lock()
	s.podState = podState{synced: time.Now()}
	s.podMu.Unlock()
	return res, nil
}

// podTwts are the pod's twts as the store keeps them.
func podTwts(ts []pod.Twt) []store.PodTwt {
	out := make([]store.PodTwt, 0, len(ts))
	for _, t := range ts {
		at, err := twtxt.ParseTimestamp(t.TSRaw)
		if err != nil {
			continue
		}
		in := store.IncomingTwt{Twt: twtxt.Twt{Created: at, TSRaw: t.TSRaw, Text: t.Text}, Hash: t.Hash, HashVersion: t.HashVersion}
		if sub := twtxt.SubjectOf(t.Text); sub != nil {
			in.Subject = sub.Hash
		}
		out = append(out, store.PodTwt{IncomingTwt: in, FeedID: t.FeedID, Archived: t.Archived, Held: t.Held})
	}
	return out
}

// loadPodFeed copies all the pod has of one feed after a cursor (syncMu
// held).
func (s *Service) loadPodFeed(ctx context.Context, podID int64, cursor string) (store.PodResult, error) {
	var res store.PodResult
	for {
		page, err := s.Pod.FeedPage(ctx, podID, cursor)
		if err != nil {
			return res, err
		}
		if page.Reset {
			return res, nil // the next sync starts over
		}
		r, err := s.Store.ApplyPod(ctx, store.PodPage{Feeds: page.Feeds, Twts: podTwts(page.Twts), FeedID: podID, Cursor: page.Cursor, Whole: !page.More})
		if err != nil {
			return res, err
		}
		res.New, res.Changed = append(res.New, r.New...), res.Changed || r.Changed
		if cursor = page.Cursor; !page.More {
			return res, nil
		}
	}
}

// loadBookmarks copies bookmarked twts from outside what the account's
// feeds and conversations bring (syncMu held).
func (s *Service) loadBookmarks(ctx context.Context) (store.PodResult, error) {
	var res store.PodResult
	unknown, err := s.Store.UnknownBookmarks()
	if err != nil {
		return res, err
	}
	// Those gone from the pod too: asking again won't find them.
	var lost []string
	_ = json.Unmarshal([]byte(s.Store.Get(keyPodLost)), &lost)
	unknown = slices.DeleteFunc(unknown, func(h string) bool { return slices.Contains(lost, h) })
	if len(unknown) == 0 {
		return res, nil
	}
	for hashes := range slices.Chunk(unknown, pod.MaxHashes) {
		r, found, err := s.lookup(ctx, hashes, false)
		if err != nil {
			return res, err
		}
		res.New, res.Changed = append(res.New, r.New...), res.Changed || r.Changed
		for _, h := range hashes {
			if !found[h] {
				lost = append(lost, h)
			}
		}
	}
	b, _ := json.Marshal(lost)
	return res, s.Store.Set(keyPodLost, string(b))
}

// lookup copies twts by hash, or whole conversations (syncMu held).
func (s *Service) lookup(ctx context.Context, hashes []string, conversations bool) (store.PodResult, map[string]bool, error) {
	page, err := s.Pod.Twts(ctx, hashes, conversations)
	if err != nil {
		return store.PodResult{}, nil, err
	}
	found := make(map[string]bool, len(page.Twts))
	for _, t := range page.Twts {
		found[t.Hash] = true
	}
	res, err := s.Store.ApplyPod(ctx, store.PodPage{Feeds: page.Feeds, Twts: podTwts(page.Twts)})
	return res, found, err
}

// PodConversation copies the rest of a conversation: what the pod has of
// it by people you don't follow. It reports whether that added anything.
func (s *Service) PodConversation(ctx context.Context, root string) (bool, error) {
	if s.Pod.Token == "" {
		return false, errNoToken
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	res, _, err := s.lookup(ctx, []string{root}, true)
	return res.Changed, s.podAnswered(err)
}

// podPeek has the pod open a feed, then copies what it has of it.
func (s *Service) podPeek(ctx context.Context, url string) (*store.Feed, error) {
	// Fetching it can take the pod a while: sync meanwhile.
	id, err := s.Pod.Lookup(ctx, url)
	if s.podAnswered(err) != nil {
		return nil, err
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if _, err := s.loadPodFeed(ctx, id, s.Store.PodPageCursor(id)); s.podAnswered(err) != nil {
		return nil, err
	}
	return s.Store.FeedByPodID(id) // with the feed's own error, if the pod couldn't fetch it
}

// podArchive has the pod load one more of a feed's archives, then copies
// its twts. key is where the store keeps whether more remain.
func (s *Service) podArchive(ctx context.Context, f *store.Feed, key string) (added int, more bool, err error) {
	if s.Store.Get(key) == "-" {
		return 0, false, nil
	}
	more, err = s.Pod.LoadArchive(ctx, f.PodID)
	if s.podAnswered(err) != nil {
		return 0, true, err
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	res, err := s.loadPodFeed(ctx, f.PodID, s.Store.PodPageCursor(f.PodID))
	if s.podAnswered(err) != nil {
		return 0, true, err
	}
	if !more {
		_ = s.Store.Set(key, "-")
	}
	return len(res.New), more, nil
}

// podDiscover fetches the pod's suggestions, and returns how many it has.
func (s *Service) podDiscover(ctx context.Context) int {
	list, err := s.Pod.Discover(ctx)
	if s.podAnswered(err) != nil {
		return 0
	}
	b, _ := json.Marshal(list)
	_ = s.Store.Set(keyPodSuggest, string(b))
	return len(list)
}

// podSuggestions are the suggestions last fetched, without those you
// follow by now.
func (s *Service) podSuggestions(ix *Index) []*Suggestion {
	var list []pod.Suggestion
	_ = json.Unmarshal([]byte(s.Store.Get(keyPodSuggest)), &list)
	var out []*Suggestion
	for _, sg := range list {
		f := ix.FeedByURL[twtxt.NormalizeFeedURL(sg.Feed.URL)]
		if f != nil && f.Kind != store.KindPeek {
			continue
		}
		o := &Suggestion{URL: sg.Feed.URL, Nick: sg.Feed.Nick, Feed: f}
		if o.Nick == "" {
			o.Nick = store.HostNick(o.URL)
		}
		for _, by := range sg.SharedBy {
			o.FollowedBy = append(o.FollowedBy, by.Nick)
		}
		slices.Sort(o.FollowedBy)
		out = append(out, o)
	}
	return out
}

// filters are the config's and, on a pod, the account's: both apply.
func (s *Service) filters() []config.Filter {
	if s.Pod == nil {
		return s.Cfg.Filters
	}
	var list []pod.Filter
	_ = json.Unmarshal([]byte(s.Store.Get(keyPodFilters)), &list)
	out := slices.Clone(s.Cfg.Filters)
	for _, f := range list {
		if cf, err := config.NewFilter(f.Kind, f.Value, f.Action); err == nil {
			out = append(out, cf)
		}
	}
	return out
}

// keepPodHold notes the twts of yours the pod holds back, and until when.
// It reports whether that changed.
func (s *Service) keepPodHold(h pod.Hold) bool {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	was := s.loadHold()
	hashes, err := s.Store.HeldHashes()
	if err != nil || h.Pending == 0 || len(hashes) == 0 {
		if was != nil {
			s.saveHold(nil)
		}
		return was != nil
	}
	now := Hold{Until: time.UnixMilli(h.Until), Hashes: hashes, Change: Change{Action: "post", Hash: hashes[len(hashes)-1]}}
	if was != nil && was.Until.Equal(now.Until) && slices.Equal(was.Hashes, hashes) {
		return false
	}
	s.saveHold(&now)
	return true
}

// Live follows what happens on the pod, calling changed each time
// something there may be worth a sync, until ctx ends or the pod
// disconnects this app. It reconnects by itself, waiting longer each time
// it can't.
func (s *Service) Live(ctx context.Context, changed func()) {
	if s.Pod.Token == "" {
		return
	}
	const least, most = time.Second, 2 * time.Minute
	wait := least
	for ctx.Err() == nil {
		err := s.Pod.Events(ctx, func(event string) {
			wait = least
			// The first event only says the stream is open: what happened
			// while it wasn't is worth a sync too.
			if event != "sync" { // the pod fetching feeds: any news has its own event
				changed()
			}
		})
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, pod.ErrStreamEnded) {
			s.podAnswered(err)
		}
		if pod.Disconnected(err) {
			changed() // so that it's shown
			return
		}
		var e *pod.Error
		if errors.As(err, &e) && e.RetryAfter > wait {
			wait = min(e.RetryAfter, most)
		}
		// Not all at once: a pod that restarts has every app waiting.
		select {
		case <-ctx.Done():
		case <-time.After(wait/2 + rand.N(wait)):
		}
		wait = min(wait*2, most)
	}
}

// SendMarks tells the pod what was marked here, on quitting say; a sync
// under way does that itself.
func (s *Service) SendMarks(ctx context.Context) {
	if s.Pod == nil || s.Pod.Token == "" || s.Store.Waiting() == 0 || !s.syncMu.TryLock() {
		return
	}
	defer s.syncMu.Unlock()
	_ = s.podAnswered(s.sendMarks(ctx))
}

// Disconnect ends the connection, telling the pod first what waits. After
// an error the pod still lists this app.
func (s *Service) Disconnect(ctx context.Context) error {
	if s.Pod.Token == "" {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	_ = s.sendMarks(ctx)
	if err := s.Pod.Disconnect(ctx); err != nil && !pod.Disconnected(err) {
		return s.PodError(err)
	}
	return nil
}

// sendMarks tells the pod what was marked here, oldest first (syncMu
// held). A mark the pod won't take is dropped; on any other failure they
// keep waiting.
func (s *Service) sendMarks(ctx context.Context) error {
	var after int64
	for {
		marks, err := s.Store.Outbox(after, pod.MaxHashes)
		if err != nil || len(marks) == 0 {
			return err
		}
		after = marks[len(marks)-1].ID
		// Twts read go together, and unread ones too; each twt is in the
		// outbox once, so their order doesn't matter.
		for _, read := range []bool{true, false} {
			var hashes []string
			var ids []int64
			for _, m := range marks {
				if m.Kind == store.MarkedRead && m.On == read {
					hashes, ids = append(hashes, m.Key), append(ids, m.ID)
				}
			}
			if len(ids) == 0 {
				continue
			}
			if err := s.sent(s.Pod.MarkRead(ctx, hashes, read), ids...); err != nil {
				return err
			}
		}
		for _, m := range marks {
			switch m.Kind {
			case store.MarkedBookmark:
				err = s.Pod.Bookmark(ctx, m.Key, m.On)
			case store.MarkedMuteThread:
				err = s.Pod.MuteThread(ctx, m.Key, m.On)
			case store.MarkedMuteFeed:
				var id int64
				if id, err = s.podFeedID(m.Key); err == nil && id != 0 {
					err = s.Pod.MuteFeed(ctx, id, m.On)
				}
			default:
				continue
			}
			if err := s.sent(err, m.ID); err != nil {
				return err
			}
		}
	}
}

// sent takes marks out of the outbox once the pod took them, or won't ever.
func (s *Service) sent(err error, ids ...int64) error {
	if err != nil && !pod.Refused(err) {
		return err
	}
	return s.Store.Sent(ids...)
}

// podFeedID is the pod's number for the feed at a URL, 0 if it isn't here.
func (s *Service) podFeedID(url string) (int64, error) {
	feeds, err := s.Store.Feeds()
	if err != nil {
		return 0, err
	}
	for _, f := range feeds {
		if twtxt.SameFeedURL(f.URL, url) {
			return f.PodID, nil
		}
	}
	return 0, nil
}

// MarkRead marks twts read or unread, by hash.
func (s *Service) MarkRead(read bool, hashes ...string) error {
	if s.Pod != nil {
		return s.Store.Mark(store.MarkedRead, read, hashes...)
	}
	if read {
		return s.Store.MarkRead(hashes...)
	}
	for _, h := range hashes {
		if err := s.Store.MarkUnread(h); err != nil {
			return err
		}
	}
	return nil
}

// SetBookmark bookmarks a twt, or takes its bookmark off.
func (s *Service) SetBookmark(hash string, on bool) error {
	if s.Pod != nil {
		return s.Store.Mark(store.MarkedBookmark, on, hash)
	}
	return s.Store.SetBookmark(hash, on)
}

// SetMute mutes or unmutes a feed (store.MuteFeed, by its normalized URL)
// or a conversation (store.MuteThread, by its first hash).
func (s *Service) SetMute(kind, value string, on bool) error {
	if s.Pod == nil {
		return s.Store.SetMute(kind, value, on)
	}
	if kind == store.MuteFeed {
		return s.Store.Mark(store.MarkedMuteFeed, on, value)
	}
	return s.Store.Mark(store.MarkedMuteThread, on, value)
}
