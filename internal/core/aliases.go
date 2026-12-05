package core

import (
	"slices"
	"strings"

	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// One feed can be known by several URLs: http and https, a raw mirror on a
// code host, an old address. Its "# url" fields name them (the first is what
// its twts are hashed with), and mentions may use any of them. Feeds that
// share a URL are one feed: they must not make its nick look ambiguous, and
// a mention of one of its URLs must not be fetched as a new feed.

// feedURLs returns the normalized URLs f is known by: its fetch URL, the URL
// its twts are hashed with, and its "# url" fields.
func feedURLs(f *store.Feed) []string {
	var out []string
	add := func(u string) {
		if u = twtxt.NormalizeFeedURL(u); u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	add(f.URL)
	add(f.HashURL)
	for _, u := range f.Meta.URLs() {
		add(u)
	}
	return out
}

// kindRank orders feeds for standing in for their group: your own, then
// followed, then peeked.
func kindRank(k store.FeedKind) int {
	switch k {
	case store.KindOwn:
		return 0
	case store.KindFollow:
		return 1
	}
	return 2
}

// indexFeeds adds feeds to the index: by ID and URL, grouped into
// identities (feeds sharing any URL), and by nick. A URL that only a feed's
// metadata names resolves in FeedByURL to its group's main feed.
func (ix *Index) indexFeeds(feeds []*store.Feed) {
	parent := make([]int, len(feeds))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	urls := make([][]string, len(feeds))
	first := map[string]int{} // URL -> first feed known by it
	for i, f := range feeds {
		ix.Feeds[f.ID] = f
		ix.FeedByURL[twtxt.NormalizeFeedURL(f.URL)] = f
		if f.Kind == store.KindOwn {
			ix.OwnFeedID = f.ID
		}
		urls[i] = feedURLs(f)
		for _, u := range urls[i] {
			if j, ok := first[u]; ok {
				parent[find(i)] = find(j)
			} else {
				first[u] = i
			}
		}
	}
	main := map[int]int{} // root -> feed standing in for the group
	for i, f := range feeds {
		r := find(i)
		if m, ok := main[r]; !ok || kindRank(f.Kind) < kindRank(feeds[m].Kind) {
			main[r] = i
		}
	}
	ids := map[int]int{} // root -> group ID
	for i, f := range feeds {
		r := find(i)
		id, ok := ids[r]
		if !ok {
			id = len(ix.groupURL)
			ids[r] = id
			ix.groupURL = append(ix.groupURL, twtxt.NormalizeFeedURL(feeds[main[r]].URL))
			ix.groupFollowed = append(ix.groupFollowed, false)
		}
		if f.Kind == store.KindFollow {
			ix.groupFollowed[id] = true
		}
		for _, u := range urls[i] {
			ix.group[u] = id
			if ix.FeedByURL[u] == nil {
				ix.FeedByURL[u] = feeds[main[r]]
			}
		}
		key := strings.ToLower(f.DisplayNick())
		if !slices.Contains(ix.byNick[key], id) {
			ix.byNick[key] = append(ix.byNick[key], id)
		}
	}
}

// IsMain reports whether f stands in for its identity: of the feeds known
// by a shared URL (http and https, a mirror), your own, then a followed one,
// then the first peeked. Lists of people show only main feeds, so one feed
// fetched under two of its URLs appears once.
func (ix *Index) IsMain(f *store.Feed) bool {
	u := twtxt.NormalizeFeedURL(f.URL)
	g, ok := ix.group[u]
	return !ok || ix.groupURL[g] == u
}

// declaredBy maps each URL that a followed feed (or your own) is known by
// to that feed.
func declaredBy(feeds []*store.Feed) map[string]*store.Feed {
	out := map[string]*store.Feed{}
	for _, f := range feeds {
		if f.Kind == store.KindPeek {
			continue
		}
		for _, u := range feedURLs(f) {
			if o := out[u]; o == nil || kindRank(f.Kind) < kindRank(o.Kind) {
				out[u] = f
			}
		}
	}
	return out
}

// prunePeekCopies deletes peeked feeds fetched from a URL that a followed
// feed (or your own) names as one of its own: they are second copies of
// that feed, with the same twts.
func (s *Service) prunePeekCopies(feeds []*store.Feed) ([]*store.Feed, error) {
	decl := declaredBy(feeds)
	out := feeds[:0:0]
	for _, f := range feeds {
		if o := decl[twtxt.NormalizeFeedURL(f.URL)]; f.Kind == store.KindPeek && o != nil && o.ID != f.ID {
			if err := s.Store.DeleteFeed(f.ID); err != nil {
				return feeds, err
			}
			continue
		}
		out = append(out, f)
	}
	return out, nil
}
