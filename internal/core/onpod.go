package core

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// A feed that a pod publishes can't be a local feed too: what's written in
// the file here would never be seen, or would fight with the pod over the
// same address. Such a feed is told by the pod accounts connected here,
// without asking anyone, or else by looking: it names an address at a pod
// ("# url", or its own), and the pod serves the same feed there.

// PodFeedError is why a feed can't be the local one: it's on a pod.
type PodFeedError struct {
	URL     string // the feed
	Host    string // the pod
	Account string // the account here that has it, "" when none does
}

func (e *PodFeedError) Error() string {
	_, feed, ok := strings.Cut(e.URL, "://")
	if !ok {
		feed = e.URL
	}
	s := feed + " is on " + e.Host + ", so it can't be a local feed too"
	if e.Account != "" {
		return s + ": open " + e.Account + " to use it"
	}
	return s + ": connect to that pod to use it"
}

// PodCheck tells feeds that are on a pod.
type PodCheck struct {
	// Known are the feeds of the accounts connected here, by normalized
	// URL.
	Known   map[string]config.Account
	Fetcher *fetch.Fetcher
	Version string
}

// NewPodCheck prepares a check, with what the copies in dataDir of the pod
// accounts in list say.
func NewPodCheck(dataDir string, list []config.Account, f *fetch.Fetcher, version string) PodCheck {
	c := PodCheck{Known: map[string]config.Account{}, Fetcher: f, Version: version}
	for _, a := range list {
		if a.Local() {
			continue
		}
		address, err := pod.Address(a.Pod.URL)
		if err != nil {
			continue
		}
		c.Known[twtxt.NormalizeFeedURL(address+"/~"+a.Pod.Nick+"/twtxt.txt")] = a
		path := pod.HomeOf(dataDir, address, a.Pod.Nick).DB()
		if _, err := os.Stat(path); err != nil {
			continue // never copied
		}
		st, err := store.Open(path)
		if err != nil {
			continue
		}
		if own, err := st.Feeds(store.KindOwn); err == nil {
			for _, f := range own {
				for _, u := range append([]string{f.URL, f.HashURL}, f.Meta.URLs()...) {
					if n := twtxt.NormalizeFeedURL(u); n != "" {
						c.Known[n] = a
					}
				}
			}
		}
		st.Close()
	}
	return c
}

// LocalURLs are the addresses that make a local feed the one it is: where
// it's published, and the "# url" its file is hashed with.
func LocalURLs(me config.Me) []string {
	urls := []string{me.URL}
	if b, err := os.ReadFile(config.ExpandHome(me.FeedFile)); err == nil {
		urls = append(urls, identity(twtxt.ParseBytes(b))...)
	}
	return urls
}

// identity is a feed's first "# url", if it has any.
func identity(f *twtxt.Feed) []string {
	urls := f.Meta.URLs()
	return urls[:min(len(urls), 1)]
}

// Connected reports whether an account connected here has one of the
// feeds, asking nobody; nil when none does.
func (c PodCheck) Connected(urls ...string) *PodFeedError {
	for _, u := range urls {
		if a, ok := c.Known[twtxt.NormalizeFeedURL(u)]; ok && u != "" {
			return &PodFeedError{URL: u, Host: pod.Host(a.Pod.URL), Account: a.Name()}
		}
	}
	return nil
}

// podPath is where a pod publishes a feed. Shared servers use the same
// paths, so it's only a hint.
var podPath = regexp.MustCompile(`^/~[^/]+/twtxt\.txt$`)

// maxPodsAsked bounds the sites a check asks whether they're a pod.
const maxPodsAsked = 3

// Find reports the first of the feeds that is on a pod, connected here or
// not, looking for it where it's published. nil means that none is, or
// that it couldn't tell.
func (c PodCheck) Find(ctx context.Context, urls ...string) *PodFeedError {
	if e := c.Connected(urls...); e != nil {
		return e
	}
	var seen []string
	for _, u := range urls {
		n := twtxt.NormalizeFeedURL(u)
		if n == "" || slices.Contains(seen, n) {
			continue
		}
		seen = append(seen, n)
		if host := c.podOf(ctx, u, FetchPublished(ctx, c.Fetcher, u, twtxt.AnonymousUserAgent(c.Version))); host != "" {
			return &PodFeedError{URL: u, Host: host}
		}
	}
	return nil
}

// FindIn is Find for one feed, with pub what was just found at its URL.
func (c PodCheck) FindIn(ctx context.Context, u string, pub Published) *PodFeedError {
	if e := c.Connected(u); e != nil {
		return e
	}
	if host := c.podOf(ctx, u, pub); host != "" {
		return &PodFeedError{URL: u, Host: host}
	}
	return nil
}

// podOf names the pod that publishes the feed at u, where pub was found;
// "" when none does.
func (c PodCheck) podOf(ctx context.Context, u string, pub Published) string {
	ua := twtxt.AnonymousUserAgent(c.Version)
	if pub.State != Found {
		return ""
	}
	asked := map[string]bool{}
	for _, at := range append([]string{u}, pub.Feed.Meta.URLs()...) {
		p, err := url.Parse(at)
		if err != nil || !podPath.MatchString(p.Path) {
			continue
		}
		address, err := pod.Address(p.Scheme + "://" + p.Host)
		if err != nil || asked[address] || len(asked) == maxPodsAsked {
			continue
		}
		asked[address] = true
		info, err := pod.New(address, "", c.Version).Info(ctx)
		if err != nil {
			continue
		}
		// A feed that moved away may still name its old address there, so
		// the pod must have this very feed. It may change between two
		// looks: look again before saying it's another.
		if twtxt.SameFeedURL(at, u) || c.same(ctx, at, u, pub.Body, ua) {
			return pod.Host(info.URL)
		}
	}
	return ""
}

// same reports whether the feed at the address at is the one at u, with
// this body.
func (c PodCheck) same(ctx context.Context, at, u string, body []byte, ua string) bool {
	there := FetchPublished(ctx, c.Fetcher, at, ua)
	if there.State != Found {
		return false
	}
	if bytes.Equal(there.Body, body) {
		return true
	}
	again := FetchPublished(ctx, c.Fetcher, u, ua)
	return again.State == Found && bytes.Equal(there.Body, again.Body)
}
