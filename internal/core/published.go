package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.mills.io/fastidious/twtxter/internal/fetch"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// PublishedState says what was found at a feed's public URL.
type PublishedState int

const (
	// Found: a twtxt feed is published there.
	Found PublishedState = iota
	// Missing: the server says nothing is there (HTTP 404/410, Gemini
	// 51/52), or the file is empty. Nothing would be lost by publishing.
	Missing
	// Unreachable: the URL couldn't be read (offline, a timeout, 403,
	// 5xx, …) or doesn't hold a twtxt feed, so a feed may be there.
	Unreachable
)

// Published is what FetchPublished found.
type Published struct {
	State PublishedState
	Body  []byte      // the feed as served (Found)
	Feed  *twtxt.Feed // Body parsed (Found)
	Err   error       // why it's Missing or Unreachable
}

// FetchPublished fetches the feed published at url, over any scheme the
// fetcher supports, and tells "nothing there yet" apart from "couldn't
// tell": only the former is safe to replace with a new feed.
func FetchPublished(ctx context.Context, f *fetch.Fetcher, url, ua string) Published {
	res := f.Fetch(ctx, fetch.Request{URL: url, UserAgent: ua})
	if res.Err != nil {
		switch res.Status {
		case 404, 410, 51, 52: // HTTP Not Found/Gone, Gemini not found/gone
			return Published{State: Missing, Err: res.Err}
		}
		return Published{State: Unreachable, Err: res.Err}
	}
	if strings.TrimSpace(string(res.Body)) == "" {
		return Published{State: Missing, Err: errors.New("the file is empty")}
	}
	feed := twtxt.ParseBytes(res.Body)
	if len(feed.Twts) == 0 && len(feed.Meta.Fields) == 0 {
		return Published{State: Unreachable, Err: errors.New("that isn't a twtxt feed")}
	}
	return Published{State: Found, Body: res.Body, Feed: feed}
}

// Entries counts what a feed would lose if it were replaced: its twts and
// its follows.
func Entries(f *twtxt.Feed) int {
	return len(f.Twts) + len(f.Meta.Follows())
}

// LocalEntries counts the entries of your local feed, including the twts
// of the archives next to it (its "# prev" chain), so that rotating old
// twts into an archive doesn't look like losing them. A missing feed file
// counts as empty.
func (s *Service) LocalEntries() (int, error) {
	b, err := os.ReadFile(s.Cfg.Me.FeedFile)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	feed := twtxt.ParseBytes(b)
	n := Entries(feed)
	dir := filepath.Dir(s.Cfg.Me.FeedFile)
	seen := map[string]bool{}
	rel := "." // the folder of the file holding p, relative to dir
	p, ok := feed.Meta.Prev()
	for ok {
		name, local := archivePath(rel, p)
		if !local || seen[name] {
			break
		}
		seen[name] = true
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			break // only on the server, or gone: the chain ends here
		}
		arc := twtxt.ParseBytes(b)
		n += len(arc.Twts)
		rel = path.Dir(name)
		p, ok = arc.Meta.Prev()
	}
	return n, nil
}

// archivePath is where the archive p names lives, relative to your feed's
// folder (slash-separated), given the folder rel of the file naming it.
// ok is false for archives elsewhere: another server, or outside the
// folder.
func archivePath(rel string, p twtxt.Prev) (string, bool) {
	if p.File == "" || strings.Contains(p.File, "://") || strings.ContainsAny(p.File, "?#") {
		return "", false
	}
	name := path.Join(rel, p.File)
	return name, filepath.IsLocal(filepath.FromSlash(name))
}

// Archive is an archive feed fetched along a feed's "prev" chain.
type Archive struct {
	Name string // where it lives, relative to the feed's folder (slash-separated)
	Body []byte
	Twts int
}

// FetchArchives follows the Archive Feeds "prev" chain of feed, published
// at feedURL, fetching up to max archives that live within the feed's
// folder. It stops at the first archive it can't fetch and says why; the
// error is nil when the chain simply ends.
func FetchArchives(ctx context.Context, f *fetch.Fetcher, feedURL string, feed *twtxt.Feed, ua string, max int) ([]Archive, error) {
	var out []Archive
	seen := map[string]bool{}
	base, rel := feedURL, "."
	p, ok := feed.Meta.Prev()
	for ok && len(out) < max {
		name, local := archivePath(rel, p)
		if !local || seen[name] {
			break
		}
		seen[name] = true
		u := twtxt.PrevURL(base, p)
		pub := FetchPublished(ctx, f, u, ua)
		if pub.State != Found {
			return out, fmt.Errorf("%s: %w", name, pub.Err)
		}
		out = append(out, Archive{Name: name, Body: pub.Body, Twts: len(pub.Feed.Twts)})
		base, rel = u, path.Dir(name)
		p, ok = pub.Feed.Meta.Prev()
	}
	return out, nil
}

// shrinkMin is the fewest entries a publish must drop, besides more than
// half of them, to be held back by the safety check.
const shrinkMin = 5

// ShrinkError holds back a publish that would replace your published feed
// with a much smaller one: a stub or an old copy, most likely.
type ShrinkError struct {
	Was int // entries in the feed as last published
	Now int // entries in the local feed
}

func (e *ShrinkError) Error() string {
	return fmt.Sprintf("not published: your published feed has %d twts and follows, and this would replace it with %d", e.Was, e.Now)
}

// publishedKey is the store key of the entry count last published at
// me.url (another URL is another feed).
func (s *Service) publishedKey() string {
	return "published_entries:" + twtxt.NormalizeFeedURL(s.Cfg.Me.URL)
}

func (s *Service) publishedEntries() (int, bool) {
	n, err := strconv.Atoi(s.Store.Get(s.publishedKey()))
	return n, err == nil && n >= 0
}

func (s *Service) setPublishedEntries(n int) {
	_ = s.Store.Set(s.publishedKey(), strconv.Itoa(n))
}

// checkShrink compares the local feed with the one last published, and
// returns a *ShrinkError when publishing would lose more than half of its
// entries. With no record of a publish (a fresh install, a new machine, a
// changed URL) it fetches the published feed once to find out; when that
// isn't possible, it lets the publish go ahead. now is the local count.
func (s *Service) checkShrink(ctx context.Context) (now int, err error) {
	now, err = s.LocalEntries()
	if err != nil {
		return 0, err
	}
	was, ok := s.publishedEntries()
	if !ok {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		p := FetchPublished(ctx, s.Fetcher, s.Cfg.Me.URL, s.AnonymousUA())
		if p.State != Found {
			return now, nil
		}
		was = Entries(p.Feed)
		s.setPublishedEntries(was)
	}
	if was-now >= shrinkMin && now*2 < was {
		return now, &ShrinkError{Was: was, Now: now}
	}
	return now, nil
}
