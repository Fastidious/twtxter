package config

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// A server's administrator can give every account on it the same setup in
// a system file: the same TOML as config.toml, read before it. Any setting
// may be in it, as a default the user's own file overrides key by key.
// Its [me] describes where each account's feed is and how it's published,
// with variables:
//
//	%user   the account's login name
//	%home   the account's home folder
//	%twtxt  the base name of the feed file (in url and nick)
//
// for example
//
//	[me]
//	nick = "%user"
//	feed_file = "%home/public_html/twtxt.txt"
//	url = "https://example.com/~%user/%twtxt"
//
// so that every user on the server only has to run twtxter.

// SystemFiles are where the system file can be; the first that exists is
// used.
var SystemFiles = []string{"/etc/twtxter.conf", "/usr/local/etc/twtxter.conf"}

// systemFile, set at link time (-ldflags "-X …/internal/config.systemFile=…"),
// replaces SystemFiles: for trying a server's configuration without root.
var systemFile string

// System is the system file in use.
type System struct {
	Path string
	// Me is its [me] as written, before expanding the variables. Its Nick
	// is "%user" when the file has none.
	Me Me
}

// Complete reports whether the system file says where every account's feed
// is and where it's published.
func (s *System) Complete() bool {
	return s != nil && s.Me.FeedFile != "" && s.Me.URL != ""
}

// Account is a local account, the one the system file's variables are
// expanded for.
type Account struct {
	User string
	Home string
}

// CurrentAccount is the account twtxter runs as, from the system's user
// database ($USER can be stale after su), else from the environment.
func CurrentAccount() Account {
	var a Account
	if u, err := user.Current(); err == nil {
		a = Account{User: u.Username, Home: u.HomeDir}
	}
	if a.User == "" {
		a.User = os.Getenv("USER")
	}
	if a.Home == "" {
		a.Home, _ = os.UserHomeDir()
	}
	return a
}

// For expands the system file's [me] for an account.
func (s *System) For(a Account) Me {
	feed := expandVars(s.Me.FeedFile, a, "")
	if feed == "~" || strings.HasPrefix(feed, "~/") {
		feed = filepath.Join(a.Home, strings.TrimPrefix(feed, "~"))
	}
	base := ""
	if feed != "" {
		base = filepath.Base(feed)
	}
	return Me{
		Nick:     expandVars(s.Me.Nick, a, base),
		URL:      expandVars(s.Me.URL, a, base),
		FeedFile: feed,
	}
}

// expandVars replaces %user, %home and (when twtxt isn't empty) %twtxt.
// Anything else after a % is left as it is, so "%20" in a URL stays.
func expandVars(s string, a Account, twtxt string) string {
	pairs := []string{"%user", a.User, "%home", a.Home}
	if twtxt != "" {
		pairs = append(pairs, "%twtxt", twtxt)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// findSystem returns the system file to use, if any, or why the one found
// can't be.
func findSystem() (path string, err error) {
	paths := SystemFiles
	if systemFile != "" {
		paths = []string{systemFile}
	}
	for _, p := range paths {
		st, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return p, err
		}
		return p, trusted(st)
	}
	return "", nil
}

// trusted refuses a system file another account could change: its publish
// command would run as everyone using it.
func trusted(st os.FileInfo) error {
	switch {
	case !st.Mode().IsRegular():
		return errors.New("it isn't a regular file")
	case st.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("others can change it (mode %v): it must not be group or world writable", st.Mode().Perm())
	}
	if uid, ok := fileOwner(st); ok && uid != 0 && uid != os.Getuid() {
		return fmt.Errorf("it belongs to user %d: it must belong to root", uid)
	}
	return nil
}

// SystemFile is the system file twtxter would use, or "" when there's none
// it can use.
func SystemFile() string {
	p, err := findSystem()
	if err != nil {
		return ""
	}
	return p
}

// userFileHeader starts a config file written while a system file is in
// use: it holds only what the user changed.
func userFileHeader(system string) []string {
	return []string{
		"# twtxter configuration — https://twtxt.dev",
		"# Your settings. Anything not set here comes from " + system + ".",
		"",
	}
}
