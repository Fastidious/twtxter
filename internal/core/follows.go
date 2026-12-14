package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// Bringing your follows over from elsewhere: the original twtxt client's
// configuration (https://twtxt.readthedocs.io), or any file or URL that
// lists feeds.

// OtherClient is what the original twtxt client's configuration says
// about your feed.
type OtherClient struct {
	Config   string         // the configuration file
	Nick     string         // [twtxt] nick
	URL      string         // [twtxt] twturl
	FeedFile string         // [twtxt] twtfile, "~" expanded; "" when unset
	Hook     string         // [twtxt] post_tweet_hook as a publish command, or ""
	Follows  []twtxt.Follow // [following]
}

// TwtxtConfigPaths are where the twtxt client keeps its configuration,
// click.get_app_dir("twtxt")/config: under $XDG_CONFIG_HOME or ~/.config,
// and on macOS in ~/Library/Application Support.
func TwtxtConfigPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	dirs := []string{filepath.Join(home, ".config"), filepath.Join(home, "Library", "Application Support")}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		dirs = append([]string{x}, dirs...)
	}
	var out []string
	for _, d := range dirs {
		p := filepath.Join(d, "twtxt", "config")
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	return out
}

// FindOtherClient reads the twtxt client's configuration, or returns nil
// when there's none.
func FindOtherClient() *OtherClient {
	for _, p := range TwtxtConfigPaths() {
		if b, err := readCapped(p, 1<<20); err == nil {
			return ParseTwtxtConfig(p, b)
		}
	}
	return nil
}

// ParseTwtxtConfig reads the twtxt client's configuration file, found at
// path.
func ParseTwtxtConfig(path string, b []byte) *OtherClient {
	c := &OtherClient{Config: path}
	opts := map[string]string{}
	for _, o := range parseINI(b) {
		switch o.section {
		case "twtxt":
			opts[strings.ToLower(o.key)] = o.value
		case "following":
			if fetch.Supported(o.value) {
				c.Follows = appendFollow(c.Follows, o.key, o.value)
			}
		}
	}
	c.Nick, c.URL = opts["nick"], opts["twturl"]
	if f := opts["twtfile"]; f != "" {
		c.FeedFile = config.ExpandHome(f)
	}
	c.Hook = twtxtHook(opts["post_tweet_hook"], opts)
	return c
}

// iniOption is a "key = value" line of an INI file.
type iniOption struct{ section, key, value string }

// parseINI reads an INI file as Python's configparser does, as far as the
// twtxt client's configuration goes: "[section]" headers, options split at
// their first "=" or ":", and "#" or ";" comment lines. Values lose the
// "%" escaping of configparser's interpolation.
func parseINI(b []byte) []iniOption {
	var out []iniOption
	section := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
			continue
		case line[0] == '[' && strings.HasSuffix(line, "]"):
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		i := strings.IndexAny(line, "=:")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		value := strings.ReplaceAll(strings.TrimSpace(line[i+1:]), "%%", "%")
		out = append(out, iniOption{section, key, value})
	}
	return out
}

// twtxtHook turns the twtxt client's post_tweet_hook into a publish
// command. twtxt fills in "{name}" from its [twtxt] options, splits the
// result like a shell and runs the first word with sh -c, so a working
// hook is one quoted word. Only a hook that uploads {twtfile} is carried
// over, with "$TWTXTER_FEED_FILE" in its place: any other hook doesn't
// know about twtxter's feed file.
func twtxtHook(hook string, opts map[string]string) string {
	words, ok := shellWords(hook)
	if !ok || len(words) != 1 || !strings.Contains(words[0], "{twtfile}") {
		return ""
	}
	cmd := strings.NewReplacer(`'{twtfile}'`, "{twtfile}", `"{twtfile}"`, "{twtfile}").Replace(words[0])
	var b strings.Builder
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case (c == '{' || c == '}') && i+1 < len(cmd) && cmd[i+1] == c:
			b.WriteByte(c) // "{{" and "}}" are literal braces
			i++
		case c == '{':
			j := strings.IndexByte(cmd[i:], '}')
			if j < 0 {
				return ""
			}
			name := cmd[i+1 : i+j]
			v, ok := opts[name]
			switch {
			case name == "twtfile":
				v = `"$TWTXTER_FEED_FILE"`
			case !ok:
				return "" // twtxt itself refuses such a hook
			}
			b.WriteString(v)
			i += j
		default:
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// shellWords splits s into words as Python's shlex.split does (POSIX
// rules, no comments). ok is false for an unfinished quote or escape.
func shellWords(s string) (words []string, ok bool) {
	var w strings.Builder
	in := false // a word is under way
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case ' ', '\t', '\r', '\n':
			if in {
				words = append(words, w.String())
				w.Reset()
				in = false
			}
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, false
			}
			w.WriteString(s[i+1 : i+1+j])
			i += j + 1
			in = true
		case '"':
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
				}
				w.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, false
			}
			in = true
		case '\\':
			if i+1 >= len(s) {
				return nil, false
			}
			i++
			w.WriteByte(s[i])
			in = true
		default:
			w.WriteByte(c)
			in = true
		}
	}
	if in {
		words = append(words, w.String())
	}
	return words, true
}

// ParseFollowList reads the feeds listed in b, whatever its format:
//   - a twtxt feed: its "# follow" lines;
//   - a file in sections, like the twtxt client's configuration
//     ([following]) or twet's (a "following:" map): that section only;
//   - otherwise one feed a line: "nick url", "nick = url", "nick: url", or
//     the URL alone.
//
// URLs twtxter can't fetch are skipped, and so are repeats.
func ParseFollowList(b []byte) []twtxt.Follow {
	var out []twtxt.Follow
	if feed := twtxt.ParseBytes(b); len(feed.Twts) > 0 || len(feed.Meta.Follows()) > 0 {
		for _, f := range feed.Meta.Follows() {
			if fetch.Supported(f.URL) {
				out = appendFollow(out, f.Nick, f.URL)
			}
		}
		return out
	}
	lines := strings.Split(string(b), "\n")
	sectioned := false
	for _, l := range lines {
		if _, ok := sectionName(l); ok {
			sectioned = true
			break
		}
	}
	inside := !sectioned
	for _, l := range lines {
		if name, ok := sectionName(l); ok {
			inside = strings.EqualFold(name, "following")
			continue
		}
		if !inside {
			continue
		}
		if nick, u, ok := followLine(l); ok {
			out = appendFollow(out, nick, u)
		}
	}
	return out
}

// sectionName recognises a section header: "[name]", or an unindented
// "name:" with nothing after it (YAML).
func sectionName(line string) (string, bool) {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
		return strings.TrimSpace(t[1 : len(t)-1]), true
	}
	if t != "" && line[0] != ' ' && line[0] != '\t' && strings.HasSuffix(t, ":") && !strings.ContainsAny(t, " \t#") {
		return strings.TrimSuffix(t, ":"), true
	}
	return "", false
}

// followLine reads a feed from one line of a list: an optional nick, then
// its URL.
func followLine(line string) (nick, u string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' || line[0] == ';' {
		return "", "", false
	}
	start := -1
	for _, scheme := range []string{"https://", "http://", "gemini://", "gopher://"} {
		if i := strings.Index(line, scheme); i >= 0 && (start < 0 || i < start) {
			start = i
		}
	}
	if start < 0 {
		return "", "", false
	}
	u = line[start:]
	if i := strings.IndexAny(u, " \t"); i >= 0 {
		u = u[:i]
	}
	u = strings.TrimRight(u, `"',>`)
	nick = strings.TrimSpace(line[:start])
	if nick == "-" || strings.HasPrefix(nick, "- ") {
		nick = nick[1:] // a YAML list item
	}
	nick = strings.TrimSpace(strings.TrimRight(nick, `=:"' `))
	nick = strings.Trim(nick, `"'<@`)
	return nick, u, fetch.Supported(u)
}

// appendFollow adds a feed to a list unless it's there already. A feed
// without a nick is named after its host; spaces in nicks become
// underscores, as in Follow.
func appendFollow(list []twtxt.Follow, nick, u string) []twtxt.Follow {
	for _, f := range list {
		if twtxt.SameFeedURL(f.URL, u) {
			return list
		}
	}
	nick = strings.Join(strings.Fields(nick), "_")
	if nick == "" {
		nick = store.HostNick(u)
	}
	return append(list, twtxt.Follow{Nick: nick, URL: u})
}

// LoadFollowList reads the feeds listed in a file (as ParseFollowList
// does), or at a URL.
func (s *Service) LoadFollowList(ctx context.Context, src string) ([]twtxt.Follow, error) {
	src = strings.TrimSpace(src)
	limit := s.Cfg.Sync.MaxFeedBytes
	if limit <= 0 {
		limit = 10 << 20
	}
	if fetch.Supported(src) {
		res := s.Fetcher.Fetch(ctx, fetch.Request{URL: src, UserAgent: s.AnonymousUA()})
		if res.Err != nil {
			return nil, res.Err
		}
		return ParseFollowList(res.Body), nil
	}
	b, err := readCapped(config.ExpandHome(src), limit)
	if err != nil {
		return nil, err
	}
	return ParseFollowList(b), nil
}

// readCapped reads a file of at most limit bytes.
func readCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is too big (over %d bytes)", path, limit)
	}
	return b, nil
}

// AddFollows adds follows to a feed file, except feeds it follows already,
// your own feed and URLs twtxter can't fetch. Your feed is any of own and
// the file's own "# url" values (see IsOwnURL). It returns those it added.
func AddFollows(ff *twtxt.FeedFile, follows []twtxt.Follow, own ...string) []twtxt.Follow {
	own = append(own, ff.Parse().Meta.URLs()...)
	var added []twtxt.Follow
	for _, f := range follows {
		if !fetch.Supported(f.URL) || IsOwnURL(f.URL, own...) {
			continue
		}
		if ff.AddFollow(f.Nick, f.URL) {
			added = append(added, f)
		}
	}
	return added
}

// IsOwnURL reports whether u is one of your feed's URLs, own. Ways of
// writing the same address count as one: http or https, and "~" or
// "%7E", so your feed is yours however another client wrote it down.
func IsOwnURL(u string, own ...string) bool {
	k := ownKey(u)
	for _, o := range own {
		if o != "" && ownKey(o) == k {
			return true
		}
	}
	return false
}

func ownKey(u string) string {
	u = twtxt.NormalizeFeedURL(u)
	if rest, ok := strings.CutPrefix(u, "http://"); ok {
		u = "https://" + rest
	}
	return strings.NewReplacer("%7E", "~", "%7e", "~").Replace(u)
}

// WithFollows is feed content b with follows added, as AddFollows does,
// and how many were added.
func WithFollows(b []byte, follows []twtxt.Follow, own ...string) ([]byte, int) {
	ff := twtxt.LoadFeedFile(b)
	n := len(AddFollows(ff, follows, own...))
	if n == 0 {
		return b, 0
	}
	return ff.Bytes(), n
}

// AddFollowsToFile adds follows to the feed file at path, as AddFollows
// does, and returns how many it added.
func AddFollowsToFile(path string, follows []twtxt.Follow, own ...string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	out, n := WithFollows(b, follows, own...)
	if n == 0 {
		return 0, nil
	}
	return n, saveFile(path, out)
}

// NewFollows returns those of follows your feed doesn't follow yet.
func (s *Service) NewFollows(follows []twtxt.Follow) ([]twtxt.Follow, error) {
	if s.Pod != nil {
		return s.podNewFollows(follows)
	}
	b, err := os.ReadFile(s.Cfg.Me.FeedFile)
	if err != nil {
		return nil, err
	}
	return AddFollows(twtxt.LoadFeedFile(b), follows, s.Cfg.Me.URL), nil
}

// ErrFollowAll is FollowMany's answer when there's nothing new to follow.
var ErrFollowAll = errors.New("you follow all of them already")

// FollowMany follows several feeds in one change (one publish), skipping
// those you follow already and your own feed.
func (s *Service) FollowMany(ctx context.Context, follows []twtxt.Follow) (Change, error) {
	if s.Pod != nil {
		return s.podFollowMany(ctx, follows)
	}
	ch, err := s.mutate(func(ff *twtxt.FeedFile) (Change, error) {
		n := len(AddFollows(ff, follows, s.Cfg.Me.URL))
		switch n {
		case 0:
			return Change{}, ErrFollowAll
		case 1:
			return Change{Action: "follow", Summary: "followed 1 feed"}, nil
		}
		return Change{Action: "follow", Summary: fmt.Sprintf("followed %d feeds", n)}, nil
	})
	if err != nil {
		return ch, err
	}
	_, err = s.SyncOwn(ctx)
	return ch, err
}
