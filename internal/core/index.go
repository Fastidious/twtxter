package core

import (
	"sort"
	"strings"
	"sync"
	"time"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// Index is an immutable in-memory snapshot of everything twtxter knows,
// optimized for the UI's queries (timeline, threads, mentions, grouping).
// It is rebuilt after syncs and edits.
type Index struct {
	All       []*store.Twt // newest first, every feed kind
	ByHash    map[string][]*store.Twt
	ByID      map[int64]*store.Twt
	parent    map[int64]string        // twt ID -> hash of the twt it answers
	Children  map[string][]*store.Twt // parent hash -> replies, oldest first (see inferParents)
	Feeds     map[int64]*store.Feed
	FeedByURL map[string]*store.Feed // normalized URL, or one a feed's metadata names (see indexFeeds)
	OwnURLs   map[string]bool        // normalized
	OwnHashes map[string]bool
	OwnFeedID int64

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
	replyTo    map[string]string // your reply's hash -> the twt it answers
}

// BuildIndex loads the store into a new Index.
func (s *Service) BuildIndex() (*Index, error) {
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
	replyTo, err := s.Store.ReplyTos()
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
		replyTo:    replyTo,
		filters:    s.Cfg.Filters,
		hideBot:    s.Cfg.UI.HideBots,
		docs:       map[int64]*twtxt.Doc{},
		mentionsMe: map[int64]bool{},
		roots:      map[int64]string{},
		group:      map[string]int{},
		byNick:     map[string][]int{},
	}
	for _, u := range s.OwnURLs(ff) {
		ix.OwnURLs[u] = true
	}
	ix.indexFeeds(feeds)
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
	ix.inferParents(twts)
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

// Parent returns the twt t replies to, if known.
func (ix *Index) Parent(t *store.Twt) *store.Twt {
	if p, ok := ix.parent[t.ID]; ok {
		return ix.Lookup(p)
	}
	if t.Subject == "" {
		return nil
	}
	return ix.Lookup(t.Subject)
}

// inferParents works out which twt each reply answers, filling Children.
//
// By convention (twtxt.dev Twt Subject) a reply inside a conversation
// carries the conversation's root hash as its subject and @-mentions the
// person it answers; only branches carry another twt's hash. So a reply
// whose subject is the root is placed under the latest earlier twt in that
// conversation by the person it addresses, unless it's one of yours that
// remembers the twt it answers (see Service.PostReply).
//
// The conversation's starter is the exception, since a reply to them
// usually answers the root itself. Such a reply goes under the starter's
// latest earlier twt that was addressed to the reply's author (they spoke
// to you, you answer back) or to no one in particular (a follow-up for
// everyone), so not under one they addressed to someone else. Replies
// without an addressee stay under the root. Branch replies keep their
// explicit subject.
func (ix *Index) inferParents(twts []*store.Twt) {
	ix.parent = make(map[int64]string, len(twts))
	ix.Children = map[string][]*store.Twt{}
	// who keys a feed URL; all of your own URLs are one person.
	who := func(u string) string {
		if u = twtxt.NormalizeFeedURL(u); ix.OwnURLs[u] {
			return "\x00own"
		}
		return u
	}
	type pair struct{ from, to string }
	latest := map[string]map[string]*store.Twt{} // root -> author -> latest twt so far
	latestTo := map[string]map[pair]*store.Twt{} // root -> (author, addressee or "" for none) -> latest twt so far
	for i := len(twts) - 1; i >= 0; i-- {        // oldest first
		t := twts[i]
		root := ix.roots[t.ID]
		self := who(t.FeedURL)
		var tos []string
		for _, u := range addressees(t) {
			if u = who(u); u != self {
				tos = append(tos, u)
			}
		}
		if t.Subject != "" && t.Subject != t.Hash {
			p := t.Subject
			if answers := ix.replyTo[t.Hash]; answers != "" && t.Subject == root && t.FeedKind == store.KindOwn && ix.inConversation(answers, root) {
				p = answers
			} else if t.Subject == root && len(tos) > 0 {
				to := tos[0]
				starter := ""
				if rt := ix.Lookup(root); rt != nil {
					starter = who(rt.FeedURL)
				}
				c := latest[root][to]
				if to == starter {
					c = latestTo[root][pair{to, self}]
					if o := latestTo[root][pair{to, ""}]; c == nil || o != nil && o.Created.After(c.Created) {
						c = o
					}
				}
				if c != nil && c.Created.Before(t.Created) {
					p = c.Hash
				}
			}
			ix.parent[t.ID] = p
			ix.Children[p] = append(ix.Children[p], t)
		}
		if t.Present || t.Archived {
			if latest[root] == nil {
				latest[root] = map[string]*store.Twt{}
				latestTo[root] = map[pair]*store.Twt{}
			}
			latest[root][self] = t
			for _, to := range tos {
				latestTo[root][pair{self, to}] = t
			}
			if len(tos) == 0 {
				latestTo[root][pair{self, ""}] = t
			}
		}
	}
}

// inConversation reports whether the twt hash belongs to the conversation
// root, so a remembered parent can't move a reply out of its own.
func (ix *Index) inConversation(hash, root string) bool {
	if hash == root {
		return true
	}
	p := ix.Lookup(hash)
	return p != nil && ix.roots[p.ID] == root
}

// addressees are the feeds a reply answers: the @-mentions in its leading
// addressing ("(#subject) @<nick url> …"), in order.
func addressees(t *store.Twt) []string {
	prefix, _ := twtxt.SplitAddressing(t.Text)
	var out []string
	for _, m := range twtxt.MentionsOf(prefix) {
		out = append(out, m.URL)
	}
	return out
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

// Suggestion is a feed recommended by the follow graph.
type Suggestion struct {
	URL        string
	Nick       string
	FollowedBy []string // nicks of your follows who follow it
	Feed       *store.Feed
}

// Suggestions ranks feeds that your follows follow but you don't.
func (ix *Index) Suggestions() []*Suggestion {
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
		return out[i].Nick < out[j].Nick
	})
	return out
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
