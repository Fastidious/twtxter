package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// The accounts twtxter can open, one at a time: any number of local feeds,
// and any number of accounts on pods. The first of each is in config.toml,
// as [me] and [pod]. Each of the others has a file of its own in the
// accounts folder next to it: just [pod] for one on a pod, or [me],
// [publish] and [archive] for a local feed, which takes nothing of those
// from config.toml (one feed's publish command would upload over another).
// Everything else is config.toml's, for all of them. Which one was opened
// last isn't configuration, so it's kept in the data directory (see Recent).

// LocalName is what the local feed in config.toml is called.
const LocalName = "local"

// localPrefix goes before the name of a local feed's file to name it.
const localPrefix = LocalName + ":"

// Account is one twtxter can open.
type Account struct {
	Pod    Pod    // the account on a pod; zero for a local feed
	Me     Me     // a local feed's identity; zero for an account on a pod
	File   string // its file in the accounts folder; "" when config.toml has it
	System bool   // the local feed is the one the system file gives

	publish Publish // a local feed's, when it has a file
	archive Archive
	long    bool // its label needs more than the host to tell it apart
}

// Local reports whether it's a local feed.
func (a Account) Local() bool { return a.Pod == Pod{} }

// Name identifies the account: "nick@host" on a pod, "local" for the local
// feed in config.toml, and "local:" and its file's name for another one, so
// it stays the same when the feed's address changes. See Label for what to
// show.
func (a Account) Name() string {
	switch {
	case !a.Local():
		return a.Pod.Name()
	case a.File != "":
		return localPrefix + a.slug()
	}
	return LocalName
}

func (a Account) slug() string { return strings.TrimSuffix(filepath.Base(a.File), ".toml") }

// Label is how the account is shown: "nick@host", with the path of a local
// feed's address when another account would read the same.
func (a Account) Label() string {
	if !a.Local() {
		return a.Pod.Name()
	}
	s := a.Me.Nick + "@" + pod.Host(a.Me.URL)
	if u, err := url.Parse(a.Me.URL); err == nil && a.long {
		s += strings.TrimSuffix(u.Path, "/twtxt.txt")
	}
	return s
}

// Is reports whether name is the account's. Pods don't tell nicks apart by
// case.
func (a Account) Is(name string) bool { return strings.EqualFold(a.Name(), name) }

// LocalDB is where a local feed's database is, in dataDir.
func (a Account) LocalDB(dataDir string) string {
	if a.File == "" {
		return filepath.Join(dataDir, "twtxter.db")
	}
	return filepath.Join(dataDir, "feeds", a.slug(), "twtxter.db")
}

// Name is the account's name: "nick@host".
func (p Pod) Name() string { return p.Nick + "@" + pod.Host(podAddress(p.URL)) }

// podAddress is u the way connecting saves it, also when typed by hand.
func podAddress(u string) string {
	if a, err := pod.Address(u); err == nil {
		return a
	}
	return u
}

// AccountsDir is where the accounts' files are, for the config file at path.
func AccountsDir(path string) string { return filepath.Join(filepath.Dir(path), "accounts") }

// Accounts lists what a configuration just loaded has: the pod accounts,
// then the local feeds, config.toml's first and those with files by file
// name. Files that can't be used are left out, with a warning, and so is a
// local feed that another one here has already.
func (c *Config) Accounts() (list []Account, warnings []string) {
	var locals []Account
	add := func(a Account) {
		if !a.Local() {
			if !slices.ContainsFunc(list, func(b Account) bool { return b.Is(a.Name()) }) {
				list = append(list, a)
			}
			return
		}
		for _, b := range locals {
			what := ""
			switch {
			case SameFile(a.Me.FeedFile, b.Me.FeedFile):
				what = "feed file"
			case twtxt.SameFeedURL(a.Me.URL, b.Me.URL):
				what = "address"
			default:
				continue
			}
			where := b.File
			if where == "" {
				where = c.Path
			}
			warnings = append(warnings, fmt.Sprintf("ignoring %s: it has the same %s as %s", a.File, what, where))
			return
		}
		locals = append(locals, a)
	}
	if c.OnPod() {
		add(Account{Pod: c.Pod})
	}
	if c.HasLocal() {
		add(Account{Me: c.Me, System: c.SystemMe})
	}
	dir := AccountsDir(c.Path)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		warnings = append(warnings, err.Error())
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { // "x" before "x-2", unlike with their extension
		return strings.Compare(strings.TrimSuffix(a.Name(), ".toml"), strings.TrimSuffix(b.Name(), ".toml"))
	})
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || filepath.Ext(e.Name()) != ".toml" {
			continue
		}
		a, w, err := readAccount(filepath.Join(dir, e.Name()))
		warnings = append(warnings, w...)
		if err != nil {
			warnings = append(warnings, "ignoring "+err.Error())
			continue
		}
		add(a)
	}
	list = append(list, locals...)
	count := map[string]int{}
	for _, a := range list {
		count[strings.ToLower(a.Label())]++
	}
	for i, a := range list {
		list[i].long = a.Local() && count[strings.ToLower(a.Label())] > 1
	}
	return list, warnings
}

// readAccount reads an account's file.
func readAccount(path string) (Account, []string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Account{}, nil, err
	}
	var warnings []string
	c := Default()
	c.Path = path
	f := struct {
		Pod     *Pod     `toml:"pod"`
		Me      *Me      `toml:"me"`
		Publish *Publish `toml:"publish"`
		Archive *Archive `toml:"archive"`
	}{&c.Pod, &c.Me, &c.Publish, &c.Archive}
	err = toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(&f)
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) {
		for _, e := range strict.Errors {
			warnings = append(warnings, fmt.Sprintf("%s: %q ignored: an account's file has only [pod], or [me], [publish] and [archive]", path, strings.Join(e.Key(), ".")))
		}
		err = toml.Unmarshal(b, &f)
	}
	switch {
	case err != nil:
		return Account{}, nil, fmt.Errorf("%s: %w", path, err)
	case c.Me != Me{} && c.Pod != Pod{}:
		return Account{}, nil, fmt.Errorf("%s: it has both [me] and [pod], and an account is one or the other", path)
	case c.HasLocal():
		return Account{Me: c.Me, File: path, publish: c.Publish, archive: c.Archive}, append(warnings, c.validateFeed()...), nil
	case c.Me != Me{}:
		return Account{}, nil, fmt.Errorf("%s: it needs [me] nick, url and feed_file", path)
	case !c.OnPod():
		return Account{}, nil, fmt.Errorf("%s: it needs [pod] url and nick, or [me] nick, url and feed_file", path)
	}
	if _, err := pod.Address(c.Pod.URL); err != nil {
		return Account{}, nil, fmt.Errorf("%s: [pod] url: %w", path, err)
	}
	return Account{Pod: c.Pod, File: path}, warnings, nil
}

// Use makes the configuration the one for an account, in memory.
func (c *Config) Use(a Account) {
	c.Account, c.Pod = a, a.Pod
	if a.Local() && a.File != "" {
		c.Me, c.Publish, c.Archive, c.SystemMe = a.Me, a.publish, a.archive, false
	}
}

// FeedPath is the file with the local feed's settings, [me], [publish] and
// [archive], once Use has picked the feed.
func (c *Config) FeedPath() string {
	if c.Account.Local() && c.Account.File != "" {
		return c.Account.File
	}
	return c.Path
}

// FindAccount looks an account up by its name, or what's shown for it, or
// its nick alone when only one has it. "local" is also the only local feed
// there is.
func FindAccount(list []Account, name string) (Account, error) {
	var byLabel, byNick, local []Account
	names := make([]string, len(list))
	for i, a := range list {
		if a.Is(name) {
			return a, nil
		}
		nick := a.Pod.Nick
		if a.Local() {
			nick, local = a.Me.Nick, append(local, a)
		}
		if strings.EqualFold(a.Label(), name) {
			byLabel = append(byLabel, a)
		}
		if strings.EqualFold(nick, name) {
			byNick = append(byNick, a)
		}
		names[i] = a.Label()
	}
	switch {
	case len(byLabel) == 1:
		return byLabel[0], nil
	case strings.EqualFold(name, LocalName) && len(local) == 1:
		return local[0], nil
	case len(byNick) == 1:
		return byNick[0], nil
	case strings.EqualFold(name, LocalName) && len(local) > 1:
		return Account{}, fmt.Errorf("more than one local feed: use one of %s", strings.Join(names, ", "))
	case len(list) == 0:
		return Account{}, fmt.Errorf("no account %q: there are none yet", name)
	case len(byNick) > 1:
		return Account{}, fmt.Errorf("more than one account is called %q: use one of %s", name, strings.Join(names, ", "))
	}
	return Account{}, fmt.Errorf("no account %q: there's %s", name, strings.Join(names, ", "))
}

// ChooseAccount picks the account to open: the last one used that's still
// there, else the first; false when there's none.
func ChooseAccount(list []Account, recent []string) (Account, bool) {
	for _, name := range recent {
		for _, a := range list {
			if a.Is(name) {
				return a, true
			}
		}
	}
	if len(list) == 0 {
		return Account{}, false
	}
	return list[0], true
}

var unsafeFile = regexp.MustCompile(`[^a-z0-9._@-]+`)

// AddPod adds an account on a pod to the configuration at path: in its
// [pod] when that's free, else in a file of its own. One that's there
// already stays as it is.
func AddPod(path string, p Pod) error {
	cfg, _, err := Load(path)
	if err != nil && !errors.Is(err, ErrNotExist) {
		return err
	}
	list, _ := cfg.Accounts()
	if slices.ContainsFunc(list, func(a Account) bool { return a.Is(p.Name()) }) {
		return nil
	}
	if !cfg.OnPod() {
		return SetPod(path, p)
	}
	_, err = writeAccount(path, p.Name(), "# An account for twtxter to open, next to those in config.toml.\n[pod]\nurl = "+tomlString(p.URL)+"\nnick = "+tomlString(p.Nick)+"\n")
	return err
}

// AddLocal adds a local feed to the configuration at path, with its publish
// command: as its [me] when that's free, else in a file of its own.
func AddLocal(path string, me Me, hook string) (Account, error) {
	cfg, _, err := Load(path)
	if err != nil && !errors.Is(err, ErrNotExist) {
		return Account{}, err
	}
	file := ""
	if cfg.HasLocal() {
		file, err = writeAccount(path, Account{Me: me}.Label(), renderFeed(me, hook))
	} else if _, serr := os.Stat(path); serr == nil {
		err = SetMe(path, me, hook) // keeping the rest of it
	} else {
		err = WriteNew(path, me, hook)
	}
	if err != nil {
		return Account{}, err
	}
	if cfg, _, err = Load(path); err != nil {
		return Account{}, err
	}
	list, warnings := cfg.Accounts()
	for _, a := range list {
		if a.Local() && a.File == file {
			return a, nil
		}
	}
	return Account{}, fmt.Errorf("the feed was saved, but can't be used: %s", strings.Join(warnings, "; "))
}

// RemoveLocal takes a local feed out of the configuration at path. Its feed
// file and database stay.
func RemoveLocal(path string, a Account) error {
	switch {
	case a.System:
		return errors.New("this server's setup gives you that feed")
	case a.File != "":
		if err := os.Remove(a.File); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return ClearMe(path)
}

// writeAccount writes a new account's file, named after the account, and
// returns its path.
func writeAccount(path, account, body string) (string, error) {
	dir := AccountsDir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := strings.TrimLeft(unsafeFile.ReplaceAllString(strings.ToLower(account), "_"), ".")
	for n := 1; ; n++ {
		name := base + ".toml"
		if n > 1 { // the name is taken by a file for something else
			name = fmt.Sprintf("%s-%d.toml", base, n)
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) && n < 100 {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(body)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(f.Name())
			return "", err
		}
		return f.Name(), nil
	}
}

// SameFile reports whether two paths are one file or folder, also through
// symbolic links, and also when it doesn't exist yet.
func SameFile(a, b string) bool {
	a, b = filepath.Clean(ExpandHome(a)), filepath.Clean(ExpandHome(b))
	if a == b {
		return true
	}
	sa, erra := os.Stat(a)
	sb, errb := os.Stat(b)
	if erra == nil && errb == nil {
		return os.SameFile(sa, sb)
	}
	return (erra == nil) == (errb == nil) && filepath.Base(a) == filepath.Base(b) && filepath.Dir(a) != a && filepath.Dir(b) != b && SameFile(filepath.Dir(a), filepath.Dir(b))
}

// InUse says why a feed can't be added next to those in list: one of them
// has its address (urls: the one entered, and those the feed gives itself),
// its file or its folder. nil when it can.
func InUse(list []Account, file string, urls ...string) error {
	for _, a := range list {
		if !a.Local() {
			continue
		}
		for _, u := range urls {
			if u != "" && twtxt.SameFeedURL(u, a.Me.URL) {
				return fmt.Errorf("%s is the feed of %s already", u, a.Label())
			}
		}
		if file == "" {
			continue
		}
		if SameFile(file, a.Me.FeedFile) {
			return fmt.Errorf("%s is the feed file of %s already", file, a.Label())
		}
		if dir := filepath.Dir(file); SameFile(dir, filepath.Dir(ExpandHome(a.Me.FeedFile))) {
			return fmt.Errorf("%s is the folder of %s already. Each feed needs its own: archives have the same names in all of them, and a publish command can upload the whole folder", dir, a.Label())
		}
	}
	return nil
}

// RemovePod takes an account on a pod out of the configuration at path.
func RemovePod(path string, p Pod) error {
	cfg, _, err := Load(path)
	if err != nil {
		return err
	}
	if cfg.OnPod() && strings.EqualFold(cfg.Pod.Name(), p.Name()) {
		if err := ClearPod(path); err != nil {
			return err
		}
		cfg.Pod = Pod{} // a file may have the same account
	}
	list, _ := cfg.Accounts()
	for _, a := range list {
		if a.File != "" && a.Is(p.Name()) {
			if err := os.Remove(a.File); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// recentFile, in the data directory, has the names of the accounts used
// with each config file, the last one first.
const recentFile = "recent-accounts.json"

// maxRecent is how many names it keeps for each.
const maxRecent = 20

func readRecent(dataDir string) map[string][]string {
	all := map[string][]string{}
	if b, err := os.ReadFile(filepath.Join(dataDir, recentFile)); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	if all == nil { // the file says null
		all = map[string][]string{}
	}
	return all
}

func recentKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// Recent returns the names of the accounts used with the config file at
// path, the last one first. Some may be gone.
func Recent(dataDir, path string) []string { return readRecent(dataDir)[recentKey(path)] }

// Remember notes that the account called name was opened.
func Remember(dataDir, path, name string) error {
	all, key := readRecent(dataDir), recentKey(path)
	was := all[key]
	if len(was) > 0 && was[0] == name {
		return nil
	}
	now := append([]string{name}, slices.DeleteFunc(slices.Clone(was), func(s string) bool { return strings.EqualFold(s, name) })...)
	all[key] = now[:min(len(now), maxRecent)]
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dataDir, recentFile), append(b, '\n'))
}
