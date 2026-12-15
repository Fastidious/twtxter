package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// NewFeed is the file a new feed starts as.
func NewFeed(nick, u string) []byte {
	ff := twtxt.LoadFeedFile([]byte("# twtxt feed of " + nick + " — https://twtxt.dev\n"))
	ff.SetField("nick", nick)
	ff.SetField("url", u)
	return ff.Bytes()
}

// CreateSystemFeed starts the feed a server's system file gives this
// account (see config.System) when its file doesn't exist yet. The web
// server publishes that file as it is, so nothing can be published
// that would need fetching back first. The file and any folder made for it
// can be read by everyone, whatever the umask, since the web server must
// read them. It then looks for the feed at its URL, and the note says
// whether it's online, and if not, the likely reason.
func CreateSystemFeed(ctx context.Context, cfg *config.Config, ua string) (string, error) {
	path := cfg.Me.FeedFile
	if err := mkdirReadable(filepath.Dir(path)); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(NewFeed(cfg.Me.Nick, cfg.Me.URL)); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o644); err != nil {
		return "", err
	}
	note := "Created your feed, " + homePath(path)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pub := FetchPublished(ctx, fetch.New(5*time.Second, cfg.Sync.MaxFeedBytes), cfg.Me.URL, ua)
	switch {
	case pub.State == Found && len(pub.Feed.Twts) == 0:
		return note + ", online at " + cfg.Me.URL, nil
	case pub.State == Found:
		twts := "twts"
		if len(pub.Feed.Twts) == 1 {
			twts = "twt"
		}
		where := "the system configuration"
		if cfg.System != nil {
			where = cfg.System.Path
		}
		return note + fmt.Sprintf(", but %s holds another feed, with %d %s: the URL in %s may not be where your feed is published. Ask the server's administrator.",
			cfg.Me.URL, len(pub.Feed.Twts), twts, where), nil
	}
	note += ", but it isn't online at " + cfg.Me.URL + " (" + pub.Err.Error() + ")."
	if home := accountHome(); home != "" && strings.HasPrefix(path, home+string(filepath.Separator)) {
		if st, err := os.Stat(home); err == nil && st.Mode().Perm()&0o001 == 0 {
			return note + " The web server may not be allowed into your home folder: chmod o+x ~ lets it in (without listing it).", nil
		}
	}
	return note + " If it isn't soon, ask the server's administrator.", nil
}

// accountHome is your home folder (a variable for tests).
var accountHome = func() string { return config.CurrentAccount().Home }

// mkdirReadable makes dir and any missing parent, each readable by
// everyone (0755) whatever the umask. Folders that exist are left alone.
func mkdirReadable(dir string) error {
	var made []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		made = append(made, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, d := range made {
		if err := os.Chmod(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// homePath writes a path in your home folder as "~/…".
func homePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
