package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"git.mills.io/fastidious/twtxter/internal/pod"
)

// The accounts twtxter can open, one at a time: the local feed of [me], and
// any number of accounts on pods. The first of those is config.toml's [pod].
// Each of the others has a file of its own in the accounts folder next to
// config.toml, holding just a [pod] table. Which one was opened last isn't
// configuration, so it's kept in the data directory (see Recent).

// LocalName is what the local feed's account is called.
const LocalName = "local"

// Account is one twtxter can open.
type Account struct {
	Pod  Pod    // the account on a pod; zero for the local feed
	Me   Me     // the local feed's identity; zero for an account on a pod
	File string // its file in the accounts folder; "" when config.toml has it
}

// Local reports whether it's the local feed.
func (a Account) Local() bool { return a.Pod == Pod{} }

// Name is what the account is called, and picked by: "local", or
// "nick@host" on a pod.
func (a Account) Name() string {
	if a.Local() {
		return LocalName
	}
	return a.Pod.Name()
}

// Is reports whether name is the account's. Pods don't tell nicks apart by
// case.
func (a Account) Is(name string) bool { return strings.EqualFold(a.Name(), name) }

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

// Accounts lists what a configuration just loaded has: config.toml's pod
// account, those with files, by file name, and the local feed last. Files
// that can't be used are left out, with a warning.
func (c *Config) Accounts() (list []Account, warnings []string) {
	add := func(a Account) {
		if !slices.ContainsFunc(list, func(b Account) bool { return b.Is(a.Name()) }) {
			list = append(list, a)
		}
	}
	if c.OnPod() {
		add(Account{Pod: c.Pod})
	}
	dir := AccountsDir(c.Path)
	entries, err := os.ReadDir(dir) // sorted
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		warnings = append(warnings, err.Error())
	}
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
	if c.HasLocal() {
		add(Account{Me: c.Me})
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
	var f struct {
		Pod Pod `toml:"pod"`
	}
	err = toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(&f)
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) {
		for _, e := range strict.Errors {
			warnings = append(warnings, fmt.Sprintf("%s: %q ignored: an account's file has only [pod] url and nick", path, strings.Join(e.Key(), ".")))
		}
		err = toml.Unmarshal(b, &f)
	}
	switch {
	case err != nil:
		return Account{}, nil, fmt.Errorf("%s: %w", path, err)
	case f.Pod.URL == "" || f.Pod.Nick == "":
		return Account{}, nil, fmt.Errorf("%s: it needs [pod] url and nick", path)
	}
	if _, err := pod.Address(f.Pod.URL); err != nil {
		return Account{}, nil, fmt.Errorf("%s: [pod] url: %w", path, err)
	}
	return Account{Pod: f.Pod, File: path}, warnings, nil
}

// Use makes the configuration the one for an account, in memory.
func (c *Config) Use(a Account) { c.Pod = a.Pod }

// FindAccount looks an account up by name, or by nick alone when only one
// has it.
func FindAccount(list []Account, name string) (Account, error) {
	var byNick []Account
	names := make([]string, len(list))
	for i, a := range list {
		if a.Is(name) {
			return a, nil
		}
		if !a.Local() && strings.EqualFold(a.Pod.Nick, name) {
			byNick = append(byNick, a)
		}
		names[i] = a.Name()
	}
	switch {
	case len(byNick) == 1:
		return byNick[0], nil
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
	dir := AccountsDir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	base := strings.TrimLeft(unsafeFile.ReplaceAllString(strings.ToLower(p.Name()), "_"), ".")
	body := "# An account for twtxter to open, next to those in config.toml.\n[pod]\nurl = " + tomlString(p.URL) + "\nnick = " + tomlString(p.Nick) + "\n"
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
			return err
		}
		_, err = f.WriteString(body)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(f.Name())
		}
		return err
	}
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
