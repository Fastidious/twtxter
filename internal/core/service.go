// Package core implements twtxter's application logic on top of the twtxt
// spec library, the store and the fetcher: syncing, threads, discovery and
// publishing your own feed. It is UI-agnostic.
package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Service bundles the application's dependencies.
type Service struct {
	Cfg     *config.Config
	Store   *store.Store
	Fetcher *fetch.Fetcher
	Version string

	// Pod is the pod whose account this is, nil for a local feed: your
	// twts, follows and marks are then the pod's, and the store a copy
	// (see podsync.go and podwrite.go).
	Pod      *pod.Client
	podMu    sync.Mutex // guards podState
	podState podState

	ownMu   sync.Mutex // serializes edits of the local feed file
	syncMu  sync.Mutex // one sync at a time
	peekMu  sync.Mutex
	peeking map[string]bool

	lastDiscover time.Time  // last discoverPeeks run (sync goroutine only)
	local        localFeeds // this server's feeds (see local.go)

	// gen counts the changes saved to your feed, so a publish that
	// finishes after another change knows it didn't publish that one.
	gen atomic.Uint64

	holdMu     sync.Mutex // guards hold (see HoldChange)
	hold       *Hold
	holdLoaded bool
}

// New wires a Service.
func New(cfg *config.Config, st *store.Store, version string) *Service {
	f := fetch.New(cfg.Sync.Timeout.Duration, cfg.Sync.MaxFeedBytes)
	if st != nil {
		f.Pins = st // Gemini certificates stay trusted across runs
	}
	return &Service{
		Cfg:     cfg,
		Store:   st,
		Fetcher: f,
		Version: version,
		peeking: map[string]bool{},
	}
}

// FollowerUA is the identifying User-Agent used for feeds you follow.
func (s *Service) FollowerUA() string {
	if s.Pod != nil {
		return s.AnonymousUA() // the pod is the one that follows
	}
	return twtxt.FollowerUserAgent(s.Version, s.Cfg.Me.URL, s.Cfg.Me.Nick)
}

// AnonymousUA is used for peeks at feeds you don't follow.
func (s *Service) AnonymousUA() string { return twtxt.AnonymousUserAgent(s.Version) }

// LoadOwn reads the local feed file. A missing file yields an empty feed,
// and so does an account on a pod, which keeps its own.
func (s *Service) LoadOwn() (*twtxt.FeedFile, error) {
	if s.Pod != nil {
		return &twtxt.FeedFile{}, nil
	}
	b, err := os.ReadFile(s.Cfg.Me.FeedFile)
	if errors.Is(err, os.ErrNotExist) {
		return &twtxt.FeedFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	return twtxt.LoadFeedFile(b), nil
}

// OwnModTime returns the local feed file's modification time.
func (s *Service) OwnModTime() time.Time {
	if s.Pod != nil {
		return time.Time{}
	}
	st, err := os.Stat(s.Cfg.Me.FeedFile)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// saveFile writes data atomically (temp file + rename), preserving the
// existing file mode.
func saveFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// OwnHashURL is the URL your own twts are hashed with.
func (s *Service) OwnHashURL(ff *twtxt.FeedFile) string {
	return ff.Parse().HashURL(s.Cfg.Me.URL)
}

// OwnURLs are all URLs that identify you (normalized), for mention detection.
func (s *Service) OwnURLs(ff *twtxt.FeedFile) []string {
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		n := twtxt.NormalizeFeedURL(u)
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	add(s.Cfg.Me.URL)
	if ff != nil {
		for _, u := range ff.Parse().Meta.URLs() {
			add(u)
		}
	}
	return out
}

// Unpublished reports whether local changes still await a successful hook.
func (s *Service) Unpublished() bool { return s.Store.Get("unpublished") == "1" }

// StartFresh is for a feed just set up: when the database was another
// feed's, it forgets what that one had waiting to be published, and its
// twts and follows.
func (s *Service) StartFresh(ctx context.Context) error {
	own, err := s.Store.Feeds(store.KindOwn)
	if err != nil {
		return err
	}
	for _, f := range own {
		if twtxt.SameFeedURL(f.URL, s.Cfg.Me.URL) {
			return nil // it was here before
		}
	}
	s.setUnpublished(false)
	s.holdMu.Lock()
	s.saveHold(nil)
	s.holdMu.Unlock()
	_, err = s.SyncOwn(ctx)
	return err
}

func (s *Service) setUnpublished(on bool) {
	v := ""
	if on {
		v = "1"
	}
	_ = s.Store.Set("unpublished", v)
}
