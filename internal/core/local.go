package core

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Local feeds: on a server whose system file says where every account's
// feed is (see config.System), twtxter lists the accounts, and the feeds of
// those that have one are "local". You don't need to follow them: they are
// peeked at like the feeds discovery finds, but on the sync interval, they
// fill the Local view, and the ones you don't follow are suggested in
// Discover. Your own feed is local too.
//
// They are fetched at their public URLs like any feed, so the web server
// decides what can be read. (Reading the files directly would be faster,
// but would need to check each belongs to its account: a link in someone's
// public_html could otherwise make you read your own private files as
// their feed.)

// localRefresh is how often the accounts are listed again.
const localRefresh = 10 * time.Minute

// localFeeds are the feeds of the accounts on this server.
type localFeeds struct {
	mu   sync.Mutex
	urls map[string]serverFeed // by normalized URL
	at   time.Time             // when they were last listed
}

// serverFeed is the feed of an account on this server.
type serverFeed struct {
	URL  string // as the system file gives it
	User string // the account's login name
}

// passwdAccount is an account from the system's user database.
type passwdAccount struct {
	Name string
	UID  int
	Home string
}

// passwdFile, set at link time (-ldflags "-X …/internal/core.passwdFile=…"),
// stands in for the user database: for trying a server's configuration
// (with config's systemFile) on a computer that isn't one.
var passwdFile string

// readPasswd returns the user database: getent's (which includes accounts
// from LDAP and the like), else /etc/passwd's (OpenBSD has no getent). A
// variable for tests.
var readPasswd = func(ctx context.Context) ([]byte, error) {
	if passwdFile != "" {
		return os.ReadFile(passwdFile)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if b, err := exec.CommandContext(ctx, "getent", "passwd").Output(); err == nil && len(b) > 0 {
		return b, nil
	}
	return os.ReadFile("/etc/passwd")
}

// accountName is the shape of a login name that a URL or a path can hold.
var accountName = regexp.MustCompile(`^[a-z_][a-z0-9_.-]*$`)

// parsePasswd reads the people's accounts in a passwd file: user IDs from
// 1000 on (below are the system's own), except nobody.
func parsePasswd(b []byte) []passwdAccount {
	var out []passwdAccount
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Split(sc.Text(), ":")
		if len(f) < 7 {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		name, home := f[0], f[5]
		if err != nil || uid < 1000 || uid >= 65534 || name == "nobody" || !accountName.MatchString(name) || home == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, passwdAccount{Name: name, UID: uid, Home: home})
	}
	return out
}

// findLocal lists the feeds the system file gives the accounts in passwd:
// those whose feed file exists and isn't empty.
func findLocal(sys *config.System, accounts []passwdAccount) map[string]serverFeed {
	out := map[string]serverFeed{}
	for _, a := range accounts {
		me := sys.For(config.Account{User: a.Name, Home: a.Home})
		if me.URL == "" || me.FeedFile == "" || !fetch.Supported(me.URL) {
			continue
		}
		st, err := os.Stat(me.FeedFile)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			continue
		}
		out[twtxt.NormalizeFeedURL(me.URL)] = serverFeed{URL: me.URL, User: a.Name}
	}
	return out
}

// LocalActive reports whether twtxter shows this server's local feeds:
// there's a system file saying where they are, discovery.local is on, and
// the account isn't on a pod.
func (s *Service) LocalActive() bool {
	return s.Pod == nil && s.Cfg.Discovery.Local && s.Cfg.System.Complete()
}

// localURLs returns the local feeds found last, by normalized URL.
func (s *Service) localURLs() map[string]serverFeed {
	s.local.mu.Lock()
	defer s.local.mu.Unlock()
	return s.local.urls
}

// LocalHost names this server: the host of its feeds' URLs, without the
// account's name when each account has a host of its own.
func (s *Service) LocalHost() string {
	if !s.Cfg.System.Complete() {
		return ""
	}
	u := s.Cfg.System.Me.URL
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndex(u, "@"); i >= 0 {
		u = u[i+1:]
	}
	u = strings.NewReplacer("%user.", "", "%user-", "", "%user", "").Replace(u)
	return strings.Trim(u, ".-")
}

// syncLocal lists the local feeds again, when they're due, and keeps every
// one you don't follow as a peek feed. A peek feed that was local but
// isn't any more (its account or file is gone) is forgotten. It runs in
// the sync goroutine.
func (s *Service) syncLocal(ctx context.Context, force bool) error {
	if !s.LocalActive() {
		return nil
	}
	s.local.mu.Lock()
	due := force || time.Since(s.local.at) >= localRefresh
	old := s.local.urls
	s.local.mu.Unlock()
	if !due {
		return nil
	}
	b, err := readPasswd(ctx)
	if err != nil {
		return err
	}
	urls := findLocal(s.Cfg.System, parsePasswd(b))
	s.local.mu.Lock()
	s.local.urls, s.local.at = urls, time.Now()
	s.local.mu.Unlock()

	feeds, err := s.Store.Feeds()
	if err != nil {
		return err
	}
	// Your feed and the ones you follow go by every URL they name; a peek
	// feed only by the one it's fetched from.
	known := declaredBy(feeds)
	for _, f := range feeds {
		if key := twtxt.NormalizeFeedURL(f.URL); f.Kind == store.KindPeek && known[key] == nil {
			known[key] = f
		}
	}
	for key, lf := range urls {
		if known[key] == nil {
			if _, err := s.Store.UpsertFeed(lf.URL, store.KindPeek, ""); err != nil {
				return err
			}
		}
	}
	for key := range old {
		if _, still := urls[key]; still {
			continue
		}
		if f := known[key]; f != nil && f.Kind == store.KindPeek && twtxt.NormalizeFeedURL(f.URL) == key {
			if err := s.Store.DeleteFeed(f.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// isLocal reports whether a feed is one of this server's.
func (s *Service) isLocal(f *store.Feed) bool {
	_, ok := localOf(s.localURLs(), f)
	return ok
}

// localOf finds a feed among this server's (urls). A feed you don't follow
// is only by the URL it's fetched from: the URLs a feed names itself by
// count for yours and the ones you follow, not for any feed that could
// name a local one to get into the Local view.
func localOf(urls map[string]serverFeed, f *store.Feed) (serverFeed, bool) {
	if len(urls) == 0 {
		return serverFeed{}, false
	}
	if lf, ok := urls[twtxt.NormalizeFeedURL(f.URL)]; ok || f.Kind == store.KindPeek {
		return lf, ok
	}
	for _, u := range feedURLs(f) {
		if lf, ok := urls[u]; ok {
			return lf, true
		}
	}
	return serverFeed{}, false
}
