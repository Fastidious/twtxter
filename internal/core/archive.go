package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"git.mills.io/fastidious/twtxter/twtxt"
)

// Archiving your feed (the Archive Feeds extension) takes two steps, so that
// your published feed never points at an archive that isn't published. A
// post that grows the feed past archive.max_twts writes the archive file
// next to it and leaves the feed whole; every publish then lists that file
// in $TWTXTER_CHANGED_FILES. Once the archive is online at its public URL,
// FinishArchive removes its twts from the feed and adds "# prev".

// ArchiveWaiting is FinishArchive's answer while the pending archive isn't
// online yet.
type ArchiveWaiting struct {
	Name string // the archive's file name, relative to your feed
	URL  string // where it should be online
	Err  error  // what fetching it gave
}

func (e *ArchiveWaiting) Error() string {
	return fmt.Sprintf("%s isn't online at %s yet: %v", e.Name, e.URL, e.Err)
}

func (s *Service) pendingKey() string {
	return "archive_pending:" + s.Cfg.Me.FeedFile
}

// PendingArchive returns the archive waiting to be published: its file
// name (relative to your feed) and path, or "" when there's none. Turning
// archiving off drops it: the feed stays whole and the file is left where
// it is.
func (s *Service) PendingArchive() (name, path string) {
	name = s.Store.Get(s.pendingKey())
	if name == "" {
		return "", ""
	}
	if !s.Cfg.Archive.Enabled {
		_ = s.Store.Set(s.pendingKey(), "")
		return "", ""
	}
	path = filepath.Join(filepath.Dir(s.Cfg.Me.FeedFile), filepath.FromSlash(name))
	if _, err := os.Stat(path); err != nil {
		// Removed by hand: the next post plans a new one.
		_ = s.Store.Set(s.pendingKey(), "")
		return "", ""
	}
	return name, path
}

// planArchive writes an archive of ff's oldest twts when ff has grown past
// archive.max_twts and no archive is pending already. It returns the
// archive's path.
func (s *Service) planArchive(ff *twtxt.FeedFile, hashURL string) (string, bool) {
	if !s.Cfg.Archive.Enabled {
		return "", false
	}
	if name, _ := s.PendingArchive(); name != "" {
		return "", false
	}
	arc := ff.PlanArchive(s.Cfg.Archive.MaxTwts, s.Cfg.Archive.Keep, hashURL)
	if arc == nil {
		return "", false
	}
	dir := filepath.Dir(s.Cfg.Me.FeedFile)
	date := time.Now().Format("2006-01-02")
	name := ""
	for n := 1; n < 100; n++ {
		name = twtxt.ArchiveName(date, n)
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	path := filepath.Join(dir, name)
	if err := saveFile(path, arc.Bytes()); err != nil {
		return "", false // try again on the next post
	}
	_ = s.Store.Set(s.pendingKey(), name)
	return path, true
}

// FinishArchive completes a pending archive once it's online: it removes
// the archived twts from your feed and points "# prev" at the archive,
// returning the change to publish. With nothing pending it returns an
// empty Change; while the archive isn't online, an *ArchiveWaiting.
func (s *Service) FinishArchive(ctx context.Context) (Change, error) {
	name, path := s.PendingArchive()
	if name == "" {
		return Change{}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Change{}, err
	}
	arc := twtxt.LoadFeedFile(b)
	url := twtxt.ResolveURL(s.Cfg.Me.URL, name)
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	p := FetchPublished(fctx, s.Fetcher, url, s.AnonymousUA())
	cancel()
	if now, _ := s.PendingArchive(); now != name {
		return Change{}, nil // archiving was turned off meanwhile
	}
	if p.State != Found {
		return Change{}, &ArchiveWaiting{Name: name, URL: url, Err: p.Err}
	}
	if !sameTwts(p.Feed, arc.Parse()) {
		return Change{}, &ArchiveWaiting{Name: name, URL: url, Err: errors.New("the file there is another one")}
	}
	var moved []string
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		hashURL := s.OwnHashURL(ff)
		for _, t := range arc.Parse().Twts {
			h, _ := twtxt.Hash(hashURL, t.Created, t.Text)
			moved = append(moved, h)
		}
		n := ff.TrimArchived(arc, hashURL, name)
		return Change{Action: "archive", Files: []string{path}, Summary: fmt.Sprintf("archived %d old twts into %s", n, name)}, nil
	})
	if err != nil {
		return ch, err
	}
	_ = s.Store.Set(s.pendingKey(), "")
	// The twts leave your feed for the archive: they aren't gone, so the
	// sync below must not forget them.
	if own, err := s.Store.FeedByURL(s.Cfg.Me.URL); err == nil && own != nil {
		if err := s.Store.MarkArchived(own.ID, moved...); err != nil {
			return ch, err
		}
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// sameTwts reports whether two feeds hold the same twts, as far as
// telling an archive from an older file of the same name goes.
func sameTwts(a, b *twtxt.Feed) bool {
	if len(a.Twts) != len(b.Twts) || len(a.Twts) == 0 {
		return len(a.Twts) == len(b.Twts)
	}
	x, y := a.Twts[len(a.Twts)-1], b.Twts[len(b.Twts)-1]
	return x.Created.Equal(y.Created) && x.Text == y.Text
}
