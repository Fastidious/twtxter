package core

import (
	"context"
	"sort"
	"strings"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// discoverPeeks registers "peek" feeds: feeds that your follows mention in
// recent twts (where replies to you and thread context usually come from).
// It respects discovery.max_peek_feeds.
func (s *Service) discoverPeeks() error {
	feeds, err := s.Store.Feeds()
	if err != nil {
		return err
	}
	if feeds, err = s.prunePeekCopies(feeds); err != nil {
		return err
	}
	// A mention may use any of a feed's URLs (e.g. http for an https feed).
	known := map[string]bool{}
	peeks := 0
	for _, f := range feeds {
		for _, u := range feedURLs(f) {
			known[u] = true
		}
		if f.Kind == store.KindPeek && !s.isLocal(f) {
			peeks++ // this server's feeds don't count (see local.go)
		}
	}
	budget := s.Cfg.Discovery.MaxPeekFeeds - peeks
	if budget <= 0 {
		return nil
	}
	twts, err := s.Store.AllTwts()
	if err != nil {
		return err
	}
	cutoff := time.Now().AddDate(0, -1, 0)
	counts := map[string]int{}
	orig := map[string]string{}
	for _, t := range twts {
		if t.FeedKind != store.KindFollow || !t.Present || t.Created.Before(cutoff) || !strings.Contains(t.Text, "@<") {
			continue
		}
		for _, m := range twtxt.MentionsOf(t.Text) {
			key := twtxt.NormalizeFeedURL(m.URL)
			if known[key] || !fetch.Supported(key) {
				continue
			}
			counts[key]++
			orig[key] = m.URL
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return counts[keys[i]] > counts[keys[j]] })
	for i, k := range keys {
		if i >= budget {
			break
		}
		if _, err := s.Store.UpsertFeed(orig[k], store.KindPeek, ""); err != nil {
			return err
		}
	}
	return nil
}

// PeekSuggestions fetches metadata for the top follow-graph suggestions that
// have never been fetched, so the Discover view can show nicks, avatars and
// descriptions. Fetches are anonymous.
func (s *Service) PeekSuggestions(ctx context.Context, sugg []*Suggestion, limit int) int {
	if s.Pod != nil {
		return s.podDiscover(ctx)
	}
	n := 0
	for _, sg := range sugg {
		if n >= limit || ctx.Err() != nil {
			break
		}
		// This server's feeds are fetched by every sync (see local.go).
		if sg.Local || sg.Feed != nil && !sg.Feed.LastFetch.IsZero() {
			continue
		}
		if _, err := s.PeekNow(ctx, sg.URL); err == nil {
			n++
		}
	}
	return n
}
