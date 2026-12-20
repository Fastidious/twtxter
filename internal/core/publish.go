package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Change describes a mutation of your feed that must be published.
type Change struct {
	Action  string   // post | edit | delete | follow | unfollow | metadata | archive
	Hash    string   // affected twt hash, if any
	Was     string   // edit: the twt's hash before the edit
	Files   []string // changed files (absolute paths)
	Summary string   // human-readable description
	// Confirmed skips the safety check (see ShrinkError): the user chose
	// to publish anyway.
	Confirmed bool
}

// HookResult is the outcome of running the publish hook.
type HookResult struct {
	Change   Change
	Output   string
	Err      error
	Duration time.Duration
	Skipped  bool // no hook configured
	// InPlace: there's no hook because none is needed: saving the feed
	// published it (see ServedInPlace).
	InPlace bool
}

// ServedInPlace reports whether the web server publishes your feed file as
// it is, as on a server whose system file gives you your feed (see
// config.System): saving it is publishing it.
func (s *Service) ServedInPlace() bool { return s.Pod == nil && s.Cfg.SystemMe }

// ErrEmpty is returned for empty twts.
var ErrEmpty = errors.New("nothing to post")

// mutate loads, edits and saves the local feed under the own-feed lock.
// Every save also stamps "# client = twtxter/<version>", so the field names
// the version that last wrote the feed and follows each upgrade. With
// publish.stamp_client off it takes that stamp out instead, and leaves a
// "# client" naming anything else alone.
func (s *Service) mutate(fn func(ff *twtxt.FeedFile) (Change, error)) (Change, error) {
	if s.Pod != nil {
		return Change{}, errors.New("your feed is on " + s.Pod.Host() + ": change that there")
	}
	s.ownMu.Lock()
	defer s.ownMu.Unlock()
	// Only setup creates the feed file. Writing one from nothing here would
	// publish an empty feed over the real one.
	if _, err := os.Stat(s.Cfg.Me.FeedFile); errors.Is(err, os.ErrNotExist) {
		return Change{}, fmt.Errorf("your feed file %s is missing: quit and open twtxter again to restore it", s.Cfg.Me.FeedFile)
	}
	ff, err := s.LoadOwn()
	if err != nil {
		return Change{}, err
	}
	ch, err := fn(ff)
	if err != nil {
		return ch, err
	}
	switch {
	case !s.Cfg.Publish.StampClient:
		ff.RemoveFields("client", func(v string) bool {
			return strings.HasPrefix(v, twtxt.ClientID(""))
		})
	case s.Version != "":
		ff.SetField("client", twtxt.ClientID(s.Version))
	}
	if err := saveFile(s.Cfg.Me.FeedFile, ff.Bytes()); err != nil {
		return ch, err
	}
	ch.Files = append([]string{s.Cfg.Me.FeedFile}, ch.Files...)
	s.gen.Add(1)
	s.setUnpublished(true)
	return ch, nil
}

// Post appends a new twt (and writes an archive of the oldest twts if the
// feed grew past archive.max_twts).
func (s *Service) Post(ctx context.Context, text string) (Change, error) {
	text = twtxt.SanitizeText(text)
	if text == "" {
		return Change{}, ErrEmpty
	}
	if s.Pod != nil {
		return s.podPost(ctx, text)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		now := time.Now()
		hashURL := s.OwnHashURL(ff)
		// Never post two twts with the same second (identical hash input).
		if last := lastTwtTime(ff); !now.Truncate(time.Second).After(last) {
			now = last.Add(time.Second)
		}
		tw := ff.AppendTwt(now, text)
		h, _ := twtxt.Hash(hashURL, tw.Created, tw.Text)
		ch := Change{Action: "post", Hash: h, Summary: "posted"}
		// Past archive.max_twts: write the archive, to be finished once
		// it's online (see FinishArchive).
		if path, ok := s.planArchive(ff, hashURL); ok {
			ch.Files = append(ch.Files, path)
		}
		return ch, nil
	})
	if err != nil {
		return ch, err
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}

func lastTwtTime(ff *twtxt.FeedFile) time.Time {
	var last time.Time
	for _, t := range ff.Parse().Twts {
		if t.Created.After(last) {
			last = t.Created
		}
	}
	return last
}

// OwnTwt finds one of your twts by hash.
func (s *Service) OwnTwt(hash string) (int, twtxt.Twt, *twtxt.FeedFile, error) {
	ff, err := s.LoadOwn()
	if err != nil {
		return 0, twtxt.Twt{}, nil, err
	}
	i, t, ok := ff.FindTwt(s.OwnHashURL(ff), hash)
	if !ok {
		return 0, twtxt.Twt{}, nil, fmt.Errorf("twt %s is not in %s (archived twts can't be edited)", hash, s.Cfg.Me.FeedFile)
	}
	return i, t, ff, nil
}

// Edit replaces the text of one of your twts. The hash changes (it covers
// the text), so replies to the old twt become orphaned.
func (s *Service) Edit(ctx context.Context, hash, text string, keepTimestamp bool) (Change, error) {
	text = twtxt.SanitizeText(text)
	if text == "" {
		return Change{}, ErrEmpty
	}
	if s.Pod != nil {
		return s.podEdit(ctx, hash, text)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		hashURL := s.OwnHashURL(ff)
		i, _, ok := ff.FindTwt(hashURL, hash)
		if !ok {
			return Change{}, fmt.Errorf("twt %s not found in your feed", hash)
		}
		tw, _ := ff.ReplaceTwt(i, text, keepTimestamp, time.Now())
		h, _ := twtxt.Hash(hashURL, tw.Created, tw.Text)
		return Change{Action: "edit", Hash: h, Was: hash, Summary: "edited"}, nil
	})
	if err != nil {
		return ch, err
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// Delete removes one of your twts.
func (s *Service) Delete(ctx context.Context, hash string) (Change, error) {
	if s.Pod != nil {
		return s.podDelete(ctx, hash)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		i, _, ok := ff.FindTwt(s.OwnHashURL(ff), hash)
		if !ok {
			return Change{}, fmt.Errorf("twt %s not found in your feed", hash)
		}
		ff.DeleteLine(i)
		return Change{Action: "delete", Hash: hash, Summary: "deleted"}, nil
	})
	if err != nil {
		return ch, err
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// Follow adds "# follow = nick url" to your feed.
func (s *Service) Follow(ctx context.Context, nick, url string) (Change, error) {
	url = strings.TrimSpace(url)
	nick = strings.Join(strings.Fields(nick), "_")
	if nick == "" {
		nick = store.HostNick(url)
	}
	if !fetch.Supported(url) {
		return Change{}, fmt.Errorf("feed URL must start with https://, http://, gemini:// or gopher://")
	}
	if s.Pod != nil {
		return s.podFollow(ctx, nick, url)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		if IsOwnURL(url, s.OwnURLs(ff)...) {
			return Change{}, fmt.Errorf("that's your own feed")
		}
		if !ff.AddFollow(nick, url) {
			return Change{}, fmt.Errorf("you already follow %s", url)
		}
		return Change{Action: "follow", Summary: "followed " + nick}, nil
	})
	if err != nil {
		return ch, err
	}
	// SyncOwn registers the feed with next_fetch = 0, so the next sync
	// fetches it right away.
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// Unfollow removes a follow line from your feed.
func (s *Service) Unfollow(ctx context.Context, url string) (Change, error) {
	if s.Pod != nil {
		return s.podUnfollow(ctx, url)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		if !ff.RemoveFollow(url) {
			return Change{}, fmt.Errorf("you don't follow %s", url)
		}
		return Change{Action: "unfollow", Summary: "unfollowed " + store.HostNick(url)}, nil
	})
	if err != nil {
		return ch, err
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// AcceptNickChange renames your follow of a feed to its new "# nick".
func (s *Service) AcceptNickChange(ctx context.Context, f *store.Feed) (Change, error) {
	return s.RenameFollow(ctx, f, f.NickChange)
}

// RenameFollow changes the nick you follow a feed by, in its "# follow"
// line. Spaces become underscores, as in Follow.
func (s *Service) RenameFollow(ctx context.Context, f *store.Feed, nick string) (Change, error) {
	nick = strings.Join(strings.Fields(nick), "_")
	if nick == "" {
		return Change{}, fmt.Errorf("a nick can't be empty")
	}
	old := f.DisplayNick()
	if s.Pod != nil {
		return s.podRename(ctx, f, nick)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		if !ff.RenameFollow(f.URL, nick) {
			return Change{}, fmt.Errorf("%s is not in your follow list", f.URL)
		}
		return Change{Action: "follow", Summary: "renamed " + old + " → " + nick}, nil
	})
	if err != nil {
		return ch, err
	}
	_ = s.Store.SetFeedNick(f.ID, nick)
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// AcceptRedirect moves a follow to the URL its server permanently redirects to.
func (s *Service) AcceptRedirect(ctx context.Context, f *store.Feed) (Change, error) {
	to := f.PendingRedirect
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		if !ff.RemoveFollow(f.URL) {
			return Change{}, fmt.Errorf("%s is not in your follow list", f.URL)
		}
		ff.AddFollow(f.DisplayNick(), to)
		return Change{Action: "follow", Summary: "updated " + f.DisplayNick() + "'s URL"}, nil
	})
	if err != nil {
		return ch, err
	}
	if err := s.Store.ChangeFeedURL(f.ID, to); err != nil {
		return ch, err
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// Metadata is the editable part of your feed's header.
type Metadata struct {
	Nick        string
	URLs        []string
	Avatar      string
	Description string
	Links       []string // "text url"
	Refresh     string
	// StampClient, on a pod: whether it names its software in your feed.
	// nil leaves that as it is.
	StampClient *bool
}

// OwnMetadata reads your feed's editable metadata.
func (s *Service) OwnMetadata() (Metadata, error) {
	if s.Pod != nil {
		return s.podMetadata()
	}
	ff, err := s.LoadOwn()
	if err != nil {
		return Metadata{}, err
	}
	m := ff.Parse().Meta
	return Metadata{
		Nick:        m.Nick(),
		URLs:        m.URLs(),
		Avatar:      m.Get("avatar"),
		Description: strings.ReplaceAll(m.Description(), "\u2028", "\n"),
		Links:       m.All("link"),
		Refresh:     m.Get("refresh"),
	}, nil
}

// SetMetadata writes your feed's metadata, preserving everything else.
func (s *Service) SetMetadata(ctx context.Context, md Metadata) (Change, error) {
	if s.Pod != nil {
		return s.podSetMetadata(ctx, md)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		// md.URLs[0] is the hash input: callers must only change it
		// knowingly (it re-hashes every twt).
		ff.SetField("nick", md.Nick)
		ff.SetField("url", md.URLs...)
		ff.SetField("avatar", md.Avatar)
		ff.SetField("description", md.Description)
		ff.SetField("link", md.Links...)
		ff.SetField("refresh", md.Refresh)
		return Change{Action: "metadata", Summary: "updated feed metadata"}, nil
	})
	if err != nil {
		return ch, err
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}

// BroadFeedDir reports whether dir is too broad to publish wholesale: your
// home folder or the filesystem root.
func BroadFeedDir(dir string) bool {
	dir = filepath.Clean(dir)
	if dir == "/" || dir == "." {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == dir {
		return true
	}
	return false
}

// RunHook runs the configured publish command for a change.
func (s *Service) RunHook(ctx context.Context, ch Change) HookResult {
	return s.RunHookWith(ctx, s.Cfg.Publish.Hook, s.Cfg.Publish.Timeout.Duration, ch)
}

// RunHookWith runs hook as the publish command (used to test a command
// before saving it). A success marks the feed as published, and ends a
// hold (see HoldChange): it published the held twts too.
func (s *Service) RunHookWith(ctx context.Context, hook string, timeout time.Duration, ch Change) HookResult {
	res := HookResult{Change: ch}
	if s.Pod != nil {
		res.Skipped = true // the pod publishes
		return res
	}
	gen := s.gen.Load()
	hook = strings.TrimSpace(hook)
	if hook == "" && s.ServedInPlace() {
		if entries, err := s.LocalEntries(); err == nil {
			s.published(gen, entries)
		}
		res.InPlace = true
		return res
	}
	if hook == "" {
		res.Skipped = true
		return res
	}
	if timeout <= 0 {
		timeout = s.Cfg.Publish.Timeout.Duration
	}
	feedDir := filepath.Dir(s.Cfg.Me.FeedFile)
	workDir := feedDir
	broad := BroadFeedDir(feedDir)
	// The feed sits directly in a folder with other things in it (your home
	// folder, /): uploading "the feed's folder" would publish all of it.
	// Refuse hooks that do so, and run the rest in an empty folder so
	// relative paths like "./" can't reach it either.
	if broad && strings.Contains(hook, "TWTXTER_FEED_DIR") {
		res.Err = fmt.Errorf("refusing to run: your feed is directly in %s, so $TWTXTER_FEED_DIR is that whole folder. Use $TWTXTER_FEED_FILE (or $TWTXTER_CHANGED_FILES) instead, or move your feed into its own folder", feedDir)
		return res
	}
	// Never replace the published feed with a much smaller one unasked.
	var entries int
	var err error
	if ch.Confirmed {
		entries, err = s.LocalEntries()
	} else {
		entries, err = s.checkShrink(ctx)
	}
	if err != nil {
		res.Err = err
		return res
	}
	if broad {
		tmp, err := os.MkdirTemp("", "twtxter-hook-")
		if err != nil {
			res.Err = err
			return res
		}
		defer os.RemoveAll(tmp)
		workDir = tmp
	}
	// An archive waiting to be published goes along with every publish
	// until it's online.
	files := ch.Files
	if _, path := s.PendingArchive(); path != "" && !slices.Contains(files, path) {
		files = append(files, path)
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", hook)
	isolate(cmd)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(),
		"TWTXTER_FEED_FILE="+s.Cfg.Me.FeedFile,
		"TWTXTER_FEED_DIR="+filepath.Dir(s.Cfg.Me.FeedFile),
		"TWTXTER_CHANGED_FILES="+strings.Join(files, "\n"),
		"TWTXTER_ACTION="+ch.Action,
		"TWTXTER_TWT_HASH="+ch.Hash,
		"GIT_TERMINAL_PROMPT=0", // never wait for credentials nobody can type
	)
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	res.Duration = time.Since(start)
	res.Output = strings.TrimSpace(out.String())
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("hook timed out after %s", timeout)
	}
	res.Err = err
	if err == nil {
		s.published(gen, entries)
	}
	return res
}
