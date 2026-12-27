package core

import (
	"sort"
	"strings"
	"sync"
	"time"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Index is an immutable in-memory snapshot of everything twtxter knows,
// optimized for the UI's queries (timeline, threads, mentions, grouping).
// It is rebuilt after syncs and edits.
type Index struct {
	All       []*store.Twt // newest first, every feed kind
	ByHash    map[string][]*store.Twt
	ByID      map[int64]*store.Twt
	Children  map[string][]*store.Twt // subject hash -> replies, oldest first (see linkReplies)
	Feeds     map[int64]*store.Feed
	FeedByURL map[string]*store.Feed // normalized URL, or one a feed's metadata names (see indexFeeds)
	OwnURLs   map[string]bool        // normalized
	OwnHashes map[string]bool
	OwnFeedID int64

	// OnPod: the account is on a pod, which the Pod view is of. Copying:
	// the first copy of it is still under way.
	OnPod   bool
	Copying bool
	// suggested are the pod's suggestions, which stand in for those of the
	// follow graph: the pod is the one that reads it.
	suggested []*Suggestion

	// Local: this server's feeds are shown (see local.go), in the Local
	// view, which is LocalHost's. localUser has the account of each local
	// feed, by feed ID: yours, the ones you follow and the others.
	Local     bool
	LocalHost string
	localUser map[int64]string

	// group maps every normalized URL a feed is known by to its identity:
	// feeds sharing a URL (http and https, a mirror) are one feed. groupURL
	// is each identity's main URL, and groupFollowed whether you follow it.
	// byNick maps a lower-cased display nick to the identities using it.
	// Nicks aren't unique across twtxt.
	group         map[string]int
	groupURL      []string
	groupFollowed []bool
	byNick        map[string][]int

	mutes   map[string]map[string]bool
	filters []config.Filter
	hideBot bool

	docMu sync.Mutex
	docs  map[int64]*twtxt.Doc

	mentionsMe map[int64]bool
	roots      map[int64]string
}

// BuildIndex loads the store into a new Index.
func (s *Service) BuildIndex() (*Index, error) {
	// Read first: an index of a copy that finished meanwhile says it
	// hasn't, and the next one tells.
	copying := s.copying()
	twts, err := s.Store.AllTwts()
	if err != nil {
		return nil, err
	}
	feeds, err := s.Store.Feeds()
	if err != nil {
		return nil, err
	}
	mutes, err := s.Store.Mutes()
	if err != nil {
		return nil, err
	}
	s.ownMu.Lock()
	ff, _ := s.LoadOwn()
	s.ownMu.Unlock()
	ix := &Index{
		All:        twts,
		ByHash:     make(map[string][]*store.Twt, len(twts)),
		ByID:       make(map[int64]*store.Twt, len(twts)),
		Feeds:      map[int64]*store.Feed{},
		FeedByURL:  map[string]*store.Feed{},
		OwnURLs:    map[string]bool{},
		OwnHashes:  map[string]bool{},
		mutes:      mutes,
		filters:    s.filters(),
		hideBot:    s.Cfg.UI.HideBots,
		docs:       map[int64]*twtxt.Doc{},
		mentionsMe: map[int64]bool{},
		roots:      map[int64]string{},
		group:      map[string]int{},
		byNick:     map[string][]int{},
		Copying:    copying,
		OnPod:      s.Pod != nil,
		localUser:  map[int64]string{},
	}
	if s.LocalActive() {
		ix.Local, ix.LocalHost = true, s.LocalHost()
		urls := s.localURLs()
		for _, f := range feeds {
			if lf, ok := localOf(urls, f); ok {
				ix.localUser[f.ID] = lf.User
			}
		}
	}
	for _, u := range s.OwnURLs(ff) {
		ix.OwnURLs[u] = true
	}
	ix.indexFeeds(feeds)
	if s.Pod != nil {
		if own := ix.Feeds[ix.OwnFeedID]; own != nil {
			for _, u := range feedURLs(own) {
				ix.OwnURLs[u] = true
			}
		}
		ix.suggested = s.podSuggestions(ix)
	}
	for _, t := range twts {
		ix.ByHash[t.Hash] = append(ix.ByHash[t.Hash], t)
		ix.ByID[t.ID] = t
		if t.FeedKind == store.KindOwn {
			ix.OwnHashes[t.Hash] = true
		}
	}
	// Precompute conversation roots (the index is read-only afterwards).
	for _, t := range twts {
		ix.roots[t.ID] = ix.rootOf(t)
	}
	ix.linkReplies(twts)
	// Precompute mentions of you.
	for _, t := range twts {
		if t.FeedKind == store.KindOwn || !t.Present && !t.Archived {
			continue
		}
		if t.Subject != "" && ix.OwnHashes[t.Subject] {
			ix.mentionsMe[t.ID] = true
			continue
		}
		if strings.Contains(t.Text, "@<") {
			for _, m := range ix.Doc(t).Mentions {
				if ix.OwnURLs[twtxt.NormalizeFeedURL(m.URL)] {
					ix.mentionsMe[t.ID] = true
					break
				}
			}
		}
	}
	return ix, nil
}

// Doc returns the tokenized text of a twt (cached).
func (ix *Index) Doc(t *store.Twt) *twtxt.Doc {
	ix.docMu.Lock()
	defer ix.docMu.Unlock()
	if d, ok := ix.docs[t.ID]; ok {
		return d
	}
	d := twtxt.ParseText(t.Text)
	ix.docs[t.ID] = &d
	return &d
}

// Feed returns the feed of a twt.
func (ix *Index) Feed(t *store.Twt) *store.Feed { return ix.Feeds[t.FeedID] }

// MentionsMe reports whether t mentions you or replies to one of your twts.
func (ix *Index) MentionsMe(t *store.Twt) bool { return ix.mentionsMe[t.ID] }

// IsOwn reports whether t is one of your twts.
func (ix *Index) IsOwn(t *store.Twt) bool { return t.FeedKind == store.KindOwn }

// NickFor resolves the display name of a mention: your local nick for the
// feed, then the feed's "# nick", then the nick in the mention, then the host.
func (ix *Index) NickFor(m twtxt.Mention) string {
	if m.URL != "" {
		if f := ix.FeedByURL[twtxt.NormalizeFeedURL(m.URL)]; f != nil {
			if f.Kind == store.KindOwn {
				if f.Nick != "" {
					return f.Nick
				}
			} else if f.Nick != "" || f.MetaNick != "" {
				return f.DisplayNick()
			}
		}
	}
	if m.Nick != "" {
		return m.Nick
	}
	return store.HostNick(m.URL)
}

// SameNick returns the URLs of other known feeds that use nick. Copies of
// the feed at url under another of its URLs don't count.
func (ix *Index) SameNick(nick, url string) []string { return ix.sameNick(nick, url, false) }

// SameNickFollowed is SameNick limited to feeds you follow.
func (ix *Index) SameNickFollowed(nick, url string) []string { return ix.sameNick(nick, url, true) }

func (ix *Index) sameNick(nick, url string, followed bool) []string {
	self, known := ix.group[twtxt.NormalizeFeedURL(url)]
	var out []string
	for _, g := range ix.byNick[strings.ToLower(nick)] {
		if (!known || g != self) && (!followed || ix.groupFollowed[g]) {
			out = append(out, ix.groupURL[g])
		}
	}
	return out
}

// Lookup returns the best twt for a hash: present before absent, followed
// before peeked, earliest on ties.
func (ix *Index) Lookup(hash string) *store.Twt {
	c := ix.ByHash[hash]
	if len(c) == 0 {
		return nil
	}
	best := c[0]
	score := func(t *store.Twt) int {
		s := 0
		if t.Present || t.Archived {
			s += 2
		}
		if t.FeedKind != store.KindPeek {
			s++
		}
		return s
	}
	for _, t := range c[1:] {
		if score(t) > score(best) || score(t) == score(best) && t.Created.Before(best.Created) {
			best = t
		}
	}
	return best
}

// EditedTo finds what t, a twt of the older index old, was edited to since.
// An edit changes the hash but keeps the time, so it's the new twt of the
// same feed and time. It's nil when t is still in its feed, or was deleted.
func (ix *Index) EditedTo(old *Index, t *store.Twt) *store.Twt {
	if old == nil || t == nil || ix.live(t.FeedID, t.Hash) {
		return nil
	}
	for _, n := range ix.All {
		if n.FeedID == t.FeedID && n.Created.Equal(t.Created) && ix.live(n.FeedID, n.Hash) && !old.live(n.FeedID, n.Hash) {
			return n
		}
	}
	return nil
}

// live reports whether a feed has the twt hash, itself or in an archive.
func (ix *Index) live(feedID int64, hash string) bool {
	for _, t := range ix.ByHash[hash] {
		if t.FeedID == feedID && (t.Present || t.Archived) {
			return true
		}
	}
	return false
}

// Hidden reports whether filters, mutes or settings hide t, and whether a
// "dim" filter applies.
func (ix *Index) Hidden(t *store.Twt) (hidden, dim bool) {
	if ix.mutes[store.MuteFeed][twtxt.NormalizeFeedURL(t.FeedURL)] {
		return true, false
	}
	if root := ix.RootOf(t); ix.mutes[store.MuteThread][root] {
		return true, false
	}
	if ix.hideBot {
		if f := ix.Feeds[t.FeedID]; f != nil && (f.Meta.Type() == "bot" || f.Meta.Type() == "rss") {
			return true, false
		}
	}
	if t.FeedKind == store.KindOwn {
		return false, false
	}
	for i := range ix.filters {
		f := &ix.filters[i]
		match := false
		switch f.Kind {
		case "keyword":
			match = containsFold(t.Text, f.Value)
		case "regex":
			match = f.Regexp() != nil && f.Regexp().MatchString(t.Text)
		case "feed":
			match = twtxt.SameFeedURL(t.FeedURL, f.Value)
		}
		if match {
			if f.Action == "dim" {
				dim = true
				continue
			}
			return true, false
		}
	}
	return false, dim
}

// IsMuted reports whether a feed or thread is muted.
func (ix *Index) IsMuted(kind, value string) bool { return ix.mutes[kind][value] }

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// visible filters twts by Present/Archived and filters.
func (ix *Index) visible(t *store.Twt) bool {
	if !t.Present {
		return false
	}
	h, _ := ix.Hidden(t)
	return !h
}

// Timeline returns your and your follows' current twts, newest first.
func (ix *Index) Timeline() []*store.Twt {
	var out []*store.Twt
	for _, t := range ix.All {
		if (t.FeedKind == store.KindFollow || t.FeedKind == store.KindOwn) && ix.visible(t) {
			out = append(out, t)
		}
	}
	return out
}

// Community returns the current twts of everyone with an account where
// yours is, followed or not, yours included, newest first: on the pod
// (the Pod view), or on this server (the Local view). Those you don't
// follow stay out of the Timeline.
func (ix *Index) Community() []*store.Twt {
	var out []*store.Twt
	for _, t := range ix.All {
		if f := ix.Feeds[t.FeedID]; f != nil && (f.OnPod || ix.IsLocal(f)) && ix.visible(t) {
			out = append(out, t)
		}
	}
	return out
}

// IsLocal reports whether a feed is one of this server's (see local.go).
func (ix *Index) IsLocal(f *store.Feed) bool {
	_, ok := ix.localUser[f.ID]
	return ok
}

// Mentions returns twts (from any feed, including peeked ones) that mention
// you or reply to your twts, newest first.
func (ix *Index) Mentions() []*store.Twt {
	var out []*store.Twt
	for _, t := range ix.All {
		if ix.mentionsMe[t.ID] {
			if h, _ := ix.Hidden(t); !h {
				out = append(out, t)
			}
		}
	}
	return out
}

// FeedTwts returns a feed's twts (current and archived), newest first.
func (ix *Index) FeedTwts(feedID int64) []*store.Twt {
	var out []*store.Twt
	for _, t := range ix.All {
		if t.FeedID == feedID && (t.Present || t.Archived) {
			out = append(out, t)
		}
	}
	return out
}

// Bookmarks returns bookmarked twts, newest first.
func (ix *Index) Bookmarks() []*store.Twt {
	var out []*store.Twt
	seen := map[string]bool{}
	for _, t := range ix.All {
		if t.Marked && !seen[t.Hash] {
			seen[t.Hash] = true
			out = append(out, t)
		}
	}
	return out
}

// RootOf returns the conversation root hash of t: the hash its subject
// chain leads to, or t's own hash for a twt that starts a conversation.
func (ix *Index) RootOf(t *store.Twt) string {
	if r, ok := ix.roots[t.ID]; ok {
		return r
	}
	return ix.rootOf(t)
}

func (ix *Index) rootOf(t *store.Twt) string {
	root := t.Hash
	h := t.Subject
	seen := map[string]bool{t.Hash: true}
	for h != "" && !seen[h] {
		seen[h] = true
		root = h
		p := ix.Lookup(h)
		if p == nil {
			break
		}
		h = p.Subject
	}
	return root
}

// ReplyCount counts the visible twts in t's subtree.
func (ix *Index) ReplyCount(hash string) int {
	n := 0
	seen := map[string]bool{hash: true}
	var walk func(h string)
	walk = func(h string) {
		for _, c := range ix.Children[h] {
			if seen[c.Hash] {
				continue
			}
			seen[c.Hash] = true
			if c.Present || c.Archived {
				n++
			}
			walk(c.Hash)
		}
	}
	walk(hash)
	return n
}

// Parent returns the twt t replies to, if known: the twt its subject
// names.
func (ix *Index) Parent(t *store.Twt) *store.Twt {
	if t.Subject == "" || t.Subject == t.Hash {
		return nil
	}
	return ix.Lookup(t.Subject)
}

// linkReplies fills Children: each reply sits under the twt its subject
// names. By convention (twtxt.dev Twt Subject) a reply in a conversation
// carries the conversation's root hash, so it sits at the top level next to
// every other such reply, in time order; only a branch reply, whose subject
// is another twt of the conversation, sits deeper.
func (ix *Index) linkReplies(twts []*store.Twt) {
	ix.Children = map[string][]*store.Twt{}
	for i := len(twts) - 1; i >= 0; i-- { // oldest first
		t := twts[i]
		if t.Subject != "" && t.Subject != t.Hash {
			ix.Children[t.Subject] = append(ix.Children[t.Subject], t)
		}
	}
}

// Addressee is the first person a reply's addressing (the mentions around
// its subject) names, if any: whom a reply in conversation answers.
func (ix *Index) Addressee(t *store.Twt) (twtxt.Mention, bool) {
	prefix, _ := twtxt.SplitAddressing(t.Text)
	if ms := twtxt.MentionsOf(prefix); len(ms) > 0 {
		return ms[0], true
	}
	return twtxt.Mention{}, false
}

// Conversation is one row of the grouped timeline.
type Conversation struct {
	Root         string
	RootTwt      *store.Twt // nil when the root is not known
	Latest       *store.Twt
	Count        int          // twts in the conversation that are in the input list
	Twts         []*store.Twt // those twts, newest first
	Participants []string     // feed URLs, most recent first
}

// Unread counts the conversation's unread twts. It reads their current
// state, so it follows marking twts read without regrouping.
func (c *Conversation) Unread() int {
	return UnreadCount(c.Twts)
}

// Group groups twts by conversation, ordered by latest activity.
func (ix *Index) Group(twts []*store.Twt) []*Conversation {
	by := map[string]*Conversation{}
	var order []*Conversation
	for _, t := range twts { // newest first
		r := ix.RootOf(t)
		c := by[r]
		if c == nil {
			c = &Conversation{Root: r, Latest: t, RootTwt: ix.Lookup(r)}
			by[r] = c
			order = append(order, c)
		}
		c.Count++
		c.Twts = append(c.Twts, t)
		found := false
		for _, p := range c.Participants {
			if p == t.FeedURL {
				found = true
				break
			}
		}
		if !found {
			c.Participants = append(c.Participants, t.FeedURL)
		}
	}
	return order
}

// Participated returns conversations you started or replied to, by latest
// activity.
func (ix *Index) Participated() []*Conversation {
	roots := map[string]bool{}
	for _, t := range ix.All {
		if t.FeedKind == store.KindOwn && t.Present {
			roots[ix.RootOf(t)] = true
		}
	}
	var twts []*store.Twt
	for _, t := range ix.All {
		if (t.Present || t.Archived) && roots[ix.RootOf(t)] {
			if h, _ := ix.Hidden(t); !h {
				twts = append(twts, t)
			}
		}
	}
	convs := ix.Group(twts)
	// Only keep real conversations (with at least one reply), or your
	// own roots that got replies.
	out := convs[:0]
	for _, c := range convs {
		if c.Count > 1 || ix.ReplyCount(c.Root) > 0 {
			out = append(out, c)
		}
	}
	return out
}

// SetRead sets the read state of every twt with hash, keeping the unread
// counts of their feeds in step. It reports whether anything changed.
func (ix *Index) SetRead(hash string, read bool) bool {
	changed := false
	for _, t := range ix.ByHash[hash] {
		if t.Read == read {
			continue
		}
		t.Read = read
		changed = true
		// Feed counts cover present twts only (see store.Feeds).
		if f := ix.Feeds[t.FeedID]; f != nil && t.Present {
			if read {
				f.Unread = max(f.Unread-1, 0)
			} else {
				f.Unread++
			}
		}
	}
	return changed
}

// UnreadCount counts unread twts in a list.
func UnreadCount(twts []*store.Twt) int {
	n := 0
	for _, t := range twts {
		if !t.Read {
			n++
		}
	}
	return n
}

// Suggestion is a feed recommended by the follow graph, or one on this
// server (Local).
type Suggestion struct {
	URL        string
	Nick       string
	FollowedBy []string // nicks of your follows who follow it
	Feed       *store.Feed
	Local      bool
}

// Suggestions ranks feeds that your follows follow but you don't, then
// the ones on this server you don't follow, the latest to post first.
func (ix *Index) Suggestions() []*Suggestion {
	if ix.OnPod {
		return ix.suggested
	}
	by := map[string]*Suggestion{}
	nicks := map[string]map[string]int{}
	for _, f := range ix.Feeds {
		if f.Kind != store.KindFollow {
			continue
		}
		for _, fl := range f.Meta.Follows() {
			key := twtxt.NormalizeFeedURL(fl.URL)
			if ix.OwnURLs[key] {
				continue
			}
			if known := ix.FeedByURL[key]; known != nil && known.Kind != store.KindPeek {
				continue
			}
			s := by[key]
			if s == nil {
				s = &Suggestion{URL: fl.URL, Feed: ix.FeedByURL[key]}
				by[key] = s
				nicks[key] = map[string]int{}
			}
			s.FollowedBy = append(s.FollowedBy, f.DisplayNick())
			if fl.Nick != "" {
				nicks[key][fl.Nick]++
			}
		}
	}
	for id, user := range ix.localUser {
		f := ix.Feeds[id]
		if f == nil || f.Kind != store.KindPeek {
			continue
		}
		key := twtxt.NormalizeFeedURL(f.URL)
		if ix.OwnURLs[key] {
			continue
		}
		if known := ix.FeedByURL[key]; known != nil && known.Kind != store.KindPeek {
			continue
		}
		s := by[key]
		if s == nil {
			s = &Suggestion{URL: f.URL, Feed: f}
			by[key] = s
			nicks[key] = map[string]int{user: 1}
		}
		s.Local = true
	}
	out := make([]*Suggestion, 0, len(by))
	for key, s := range by {
		best, n := "", 0
		for nick, c := range nicks[key] {
			if c > n || c == n && nick < best {
				best, n = nick, c
			}
		}
		s.Nick = best
		if s.Feed != nil && s.Feed.MetaNick != "" {
			s.Nick = s.Feed.MetaNick
		}
		if s.Nick == "" {
			s.Nick = store.HostNick(s.URL)
		}
		sort.Strings(s.FollowedBy)
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].FollowedBy) != len(out[j].FollowedBy) {
			return len(out[i].FollowedBy) > len(out[j].FollowedBy)
		}
		// Feeds suggested only for being on this server: the latest to
		// post first.
		if li, lj := lastTwt(out[i]), lastTwt(out[j]); len(out[i].FollowedBy) == 0 && !li.Equal(lj) {
			return li.After(lj)
		}
		if out[i].Nick != out[j].Nick {
			return out[i].Nick < out[j].Nick
		}
		return store.AddressLess(out[i].URL, out[j].URL)
	})
	return out
}

// lastTwt is when a suggested feed last posted, as far as is known.
func lastTwt(s *Suggestion) time.Time {
	if s.Feed == nil {
		return time.Time{}
	}
	return s.Feed.LastTwt
}

// NewSinceLastVisit counts unread twts first seen after t.
func NewSince(twts []*store.Twt, t time.Time) int {
	n := 0
	for _, tw := range twts {
		if !tw.Read && tw.FirstSeen.After(t) {
			n++
		}
	}
	return n
}
