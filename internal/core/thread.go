package core

import (
	"sort"
	"strings"

	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// Node is a twt in a conversation tree. Twt is nil for a missing twt that
// replies reference but no known feed contains.
type Node struct {
	Hash     string
	Twt      *store.Twt
	Parent   *Node
	Children []*Node
	Depth    int
}

// Thread is a conversation tree.
type Thread struct {
	Root  *Node
	Nodes []*Node // depth-first order
	Size  int     // known twts
	// MissingAuthors lists feed URLs mentioned by replies to missing twts;
	// peeking at them may fill the gaps.
	MissingAuthors []string
}

// Thread builds the conversation tree rooted at hash.
func (ix *Index) Thread(root string) *Thread {
	th := &Thread{}
	seen := map[string]bool{}
	var build func(hash string, parent *Node, depth int) *Node
	build = func(hash string, parent *Node, depth int) *Node {
		seen[hash] = true
		n := &Node{Hash: hash, Twt: ix.Lookup(hash), Parent: parent, Depth: depth}
		if n.Twt != nil && (n.Twt.Present || n.Twt.Archived) {
			th.Size++
		}
		th.Nodes = append(th.Nodes, n)
		kids := ix.Children[hash]
		// Deduplicate replies that several feeds carry (e.g. mirrors).
		var uniq []*store.Twt
		dup := map[string]bool{}
		for _, c := range kids {
			if !dup[c.Hash] && !seen[c.Hash] {
				dup[c.Hash] = true
				uniq = append(uniq, c)
			}
		}
		sort.SliceStable(uniq, func(i, j int) bool { return uniq[i].Created.Before(uniq[j].Created) })
		for _, c := range uniq {
			if seen[c.Hash] {
				continue
			}
			if h, _ := ix.Hidden(c); h {
				continue
			}
			// Deleted or superseded (edited) twts only stay as placeholders
			// when replies hang off them.
			if best := ix.Lookup(c.Hash); best != nil && !best.Present && !best.Archived && !ix.hasLiveReplies(c.Hash, map[string]bool{}) {
				continue
			}
			child := build(c.Hash, n, depth+1)
			n.Children = append(n.Children, child)
		}
		return n
	}
	th.Root = build(root, nil, 0)
	if th.Root.Twt == nil {
		th.MissingAuthors = ix.missingAuthors(th.Root)
	}
	return th
}

func (ix *Index) hasLiveReplies(hash string, seen map[string]bool) bool {
	if seen[hash] {
		return false
	}
	seen[hash] = true
	for _, c := range ix.Children[hash] {
		if c.Present || c.Archived || ix.hasLiveReplies(c.Hash, seen) {
			return true
		}
	}
	return false
}

// missingAuthors guesses who wrote a missing twt: replies conventionally
// mention the author they reply to.
func (ix *Index) missingAuthors(n *Node) []string {
	count := map[string]int{}
	for _, c := range n.Children {
		if c.Twt == nil {
			continue
		}
		for _, m := range ix.Doc(c.Twt).Mentions {
			key := twtxt.NormalizeFeedURL(m.URL)
			if ix.OwnURLs[key] {
				continue
			}
			count[m.URL]++
		}
	}
	var out []string
	for u := range count {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		if count[out[i]] != count[out[j]] {
			return count[out[i]] > count[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}

// ThreadFor returns the conversation containing t.
func (ix *Index) ThreadFor(t *store.Twt) *Thread {
	return ix.Thread(ix.RootOf(t))
}

// Flat returns the thread's twts in chronological order (missing twts
// omitted).
func (th *Thread) Flat() []*Node {
	var out []*Node
	for _, n := range th.Nodes {
		if n.Twt != nil {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Twt.Created.Before(out[j].Twt.Created) })
	return out
}

// Find returns the node for hash.
func (th *Thread) Find(hash string) *Node {
	for _, n := range th.Nodes {
		if n.Hash == hash {
			return n
		}
	}
	return nil
}

// Forked reports whether the thread branches (any node deeper than 1).
func (th *Thread) Forked() bool {
	for _, n := range th.Nodes {
		if n.Depth > 1 {
			return true
		}
	}
	return false
}

// ReplyText builds the prefix for a reply: the subject and a mention of the
// author being replied to (nothing more: keeping replies short is the
// convention). A reply in conversation carries the subject of the twt it
// answers, so it joins that twt's conversation, whether the whole thread or
// a branch of it; a twt without a subject starts one with its own hash. A
// branch reply always carries the hash of the twt it answers.
func ReplyText(ix *Index, to *store.Twt, branch bool) string {
	subject := to.Hash
	if !branch && to.Subject != "" {
		subject = to.Subject
	}
	var b strings.Builder
	b.WriteString("(#" + subject + ") ")
	if !ix.IsOwn(to) {
		nick := to.Nick
		if f := ix.Feed(to); f != nil {
			nick = f.DisplayNick()
		}
		b.WriteString("@<" + nick + " " + to.FeedURL + "> ")
	}
	return b.String()
}

// Quoting: how much of the twt a reply answers its text box starts with.
const (
	quoteLines = 2
	quoteChars = 120
)

// ReplyQuote is what a reply in conversation to t starts with: when t is
// itself a reply, its first lines as a "> " quote and a blank line (sending
// puts the quote on its own line, after twtxt.QuoteIntro), since
// the reply carries only the conversation's subject and would not otherwise
// say which twt it answers. It's empty for a twt that starts a conversation
// (the reply's subject names it), and for a twt with nothing to quote.
func ReplyQuote(ix *Index, t *store.Twt) string {
	if t.Subject == "" || t.Subject == t.Hash {
		return ""
	}
	lines := twtxt.QuoteLines(t.Text, quoteLines, quoteChars)
	if len(lines) == 0 {
		return ""
	}
	return "> " + strings.Join(lines, "\n> ") + "\n\n"
}
