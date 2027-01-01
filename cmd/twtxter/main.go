// Command twtxter is a terminal client for twtxt (https://twtxt.dev).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/background"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/ui"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// version is twtxter's version. Release builds set it from the tag (-X
// main.version; see the Makefile and .goreleaser.yml). Otherwise run sets
// it from the module version Go recorded when that is a release (go
// install …@v0.1.1, or a build at a tag), else to devVersion.
var version string

// devVersion is the latest release. Builds made between releases report
// it, next to their commit. scripts/release.sh refuses to tag a version
// this doesn't name, so bump it in the commit that gets released.
const devVersion = "0.12.0"

// pseudoVersion matches the tail of a Go pseudo-version
// (v0.1.1-0.20261202010023-0f99e0f7e878): a build between releases.
var pseudoVersion = regexp.MustCompile(`\d{14}-[0-9a-f]{12}$`)

// releaseVersion returns the release a module version names ("v0.1.1"
// gives "0.1.1"), or false for a pseudo-version, a build with
// uncommitted changes ("+dirty") or no version ("(devel)").
func releaseVersion(v string) (string, bool) {
	if !strings.HasPrefix(v, "v") || strings.Contains(v, "+") || pseudoVersion.MatchString(v) {
		return "", false
	}
	return strings.TrimPrefix(v, "v"), true
}

// appVersion picks the version to report; see version.
func appVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v, ok := releaseVersion(bi.Main.Version); ok {
			return v
		}
	}
	return devVersion
}

// commit is the git commit the binary was built from, as Go records it,
// with "-dirty" when there were uncommitted changes; "" when unknown.
func commit() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var rev string
	var dirty bool
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if rev != "" && dirty {
		rev += "-dirty"
	}
	return rev
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "twtxter:", err)
		os.Exit(1)
	}
}

func run() error {
	version = appVersion()
	paths := config.DefaultPaths()
	cfgPath := flag.String("config", paths.ConfigFile, "path to the config file")
	debug := flag.Bool("debug", false, "write a debug log to the data directory")
	account := flag.String("account", "", "open this account: nick@host, or local")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("twtxter", ui.VersionLabel(version, commit()))
		return nil
	}
	paths.ConfigFile = *cfgPath
	paths.ThemesDir = filepath.Join(filepath.Dir(*cfgPath), "themes")
	paths.DictDir = filepath.Join(filepath.Dir(*cfgPath), "dictionaries")

	log.SetOutput(io.Discard)
	if *debug {
		if err := os.MkdirAll(paths.DataDir, 0o755); err != nil {
			return err
		}
		f, err := tea.LogToFile(filepath.Join(paths.DataDir, "debug.log"), "twtxter")
		if err != nil {
			return err
		}
		defer f.Close()
	}

	if t, ok := background.FromEnv(); ok {
		return runBackground(paths, *account, t)
	}
	// Switching accounts, or adding or removing one, opens another.
	p := program{paths: paths, debug: *debug}
	next := ui.Switch{Account: *account}
	for {
		sw, again, err := p.open(next)
		if err != nil || !again {
			return err
		}
		if next = sw; sw.After != nil {
			go sw.After()
		}
	}
}

// program is what stays the same while accounts come and go.
type program struct {
	paths config.Paths
	debug bool
	// caps is what the terminal can do, with images.protocol set to
	// capsFor: asking it takes a moment, so it's asked once.
	caps    *media.Caps
	capsFor string
}

func (p *program) probe(protocol string) media.Caps {
	if p.caps == nil || p.capsFor != protocol {
		c := media.Probe(protocol)
		log.Printf("terminal %q: inline=%s overlay=%s cell=%dx%d tmux=%v", c.Term, c.Inline, c.Overlay, c.CellW, c.CellH, c.Tmux)
		p.caps, p.capsFor = &c, protocol
	}
	return *p.caps
}

// choose picks the account to open: the one asked for, else the one used
// last. A local feed that's on a pod can't be opened (see core.PodCheck):
// that's an error when it was asked for, else another account is picked,
// and refused says why. ok is false when there's none to open.
//
// Whether a local feed is on a pod is looked up where it's published when
// it wasn't the account used last. Otherwise only the accounts connected
// here are asked, so an ordinary start waits for nothing.
func (p *program) choose(cfg *config.Config, list []config.Account, sw ui.Switch) (acc config.Account, refused []string, ok bool, err error) {
	recent := config.Recent(p.paths.DataDir, p.paths.ConfigFile)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	check := p.podCheck(cfg, list)
	onPod := func(acc config.Account) *core.PodFeedError {
		switch urls := core.LocalURLs(acc.Me); {
		case !acc.Local() || acc.System || sw.Checked:
			return nil
		case len(recent) > 0 && acc.Is(recent[0]):
			return check.Connected(urls...)
		default:
			return check.Find(ctx, urls...)
		}
	}
	if sw.Account != "" {
		if acc, err = config.FindAccount(list, sw.Account); err != nil {
			return acc, nil, false, err
		}
		if e := onPod(acc); e != nil {
			return acc, nil, false, e
		}
		return acc, nil, true, nil
	}
	rest := slices.Clone(list)
	if sw.Skip != "" {
		rest = slices.DeleteFunc(rest, func(a config.Account) bool { return a.Is(sw.Skip) })
	}
	for {
		if acc, ok = config.ChooseAccount(rest, recent); !ok {
			return acc, refused, false, nil
		}
		e := onPod(acc)
		if e == nil {
			return acc, refused, true, nil
		}
		refused = append(refused, e.Error())
		rest = slices.DeleteFunc(rest, func(a config.Account) bool { return a.Is(acc.Name()) })
	}
}

func (p *program) podCheck(cfg *config.Config, list []config.Account) core.PodCheck {
	return core.NewPodCheck(p.paths.DataDir, list, fetch.New(5*time.Second, cfg.Sync.MaxFeedBytes), version)
}

// setUp shows the setup, and says what to open then. Only a local feed is
// set up when there are other accounts, and leaving that goes back to the
// one used last.
func (p *program) setUp(cfg *config.Config, list []config.Account, local bool, why []string) (next ui.Switch, again bool, err error) {
	added, notes, ok, err := ui.RunSetup(p.paths, version, ui.SetupOptions{
		Local: local, OnPod: len(why) > 0, Note: strings.Join(why, ".\n\n"), Accounts: list, Check: p.podCheck(cfg, list),
	})
	switch {
	case err != nil:
		return next, false, err
	case !ok && local:
		return next, true, nil
	case !ok:
		fmt.Println("Setup cancelled. Run twtxter again when you're ready.")
		return next, false, nil
	}
	return ui.Switch{Account: added.Name(), Checked: true, Fresh: added.Local(), Notes: notes}, true, nil
}

// openAccount opens the account the configuration is for (see config.Use),
// the local feed or one on a pod, each with a database of its own.
func openAccount(cfg *config.Config, paths config.Paths) (*core.Service, *store.Store, error) {
	if !cfg.OnPod() {
		db := cfg.Account.LocalDB(paths.DataDir)
		if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
			return nil, nil, err
		}
		st, err := store.Open(db)
		if err != nil {
			return nil, nil, fmt.Errorf("opening database: %w", err)
		}
		return core.New(cfg, st, version), st, nil
	}
	address, err := pod.Address(cfg.Pod.URL)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: [pod] url: %w", cfg.Path, err)
	}
	cfg.Pod.URL = address
	home := pod.HomeOf(paths.DataDir, address, cfg.Pod.Nick)
	if err := os.MkdirAll(filepath.Dir(home.DB()), 0o700); err != nil {
		return nil, nil, err
	}
	token, err := home.Token()
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(home.DB())
	if err != nil {
		return nil, nil, fmt.Errorf("opening database: %w", err)
	}
	return core.NewOnPod(cfg, st, pod.New(address, token, version), version), st, nil
}

// openAlone opens an account with a configuration of its own, apart from
// the one shown.
func openAlone(paths config.Paths, acc config.Account) (*core.Service, error) {
	cfg, _, err := config.Load(paths.ConfigFile)
	if err != nil {
		return nil, err
	}
	cfg.Use(acc)
	svc, _, err := openAccount(cfg, paths)
	return svc, err
}

// open shows the interface for an account, setting one up first if there's
// none. again reports that it quit to open something else, and next what.
func (p *program) open(sw ui.Switch) (next ui.Switch, again bool, err error) {
	paths, notes := p.paths, sw.Notes
	var removeErr error
	if sw.Remove != nil {
		if removeErr = config.RemoveLocal(paths.ConfigFile, *sw.Remove); removeErr != nil {
			notes = nil
		}
	}
	cfg, warnings, err := config.Load(paths.ConfigFile)
	missing := errors.Is(err, config.ErrNotExist)
	if err != nil && !missing {
		return next, false, err
	}
	list, more := cfg.Accounts()
	warnings = append(warnings, more...)
	if removeErr != nil {
		warnings = append(warnings, sw.Remove.Label()+" wasn't removed: "+removeErr.Error())
	}
	if missing && len(list) > 0 {
		// The accounts' files are there without a config.toml: give the
		// settings a place.
		if err := config.WriteNew(paths.ConfigFile, config.Me{}, ""); err != nil {
			return next, false, err
		}
	}
	if sw.Setup {
		return p.setUp(cfg, list, true, nil)
	}
	acc, refused, ok, err := p.choose(cfg, list, sw)
	if err != nil {
		return next, false, err
	}
	if !ok {
		return p.setUp(cfg, list, false, refused)
	}
	warnings = append(warnings, refused...)
	cfg.Use(acc)
	// On a server whose system file gives you a feed, the web server
	// publishes the file itself: a missing one is a feed not started yet.
	_, statErr := os.Stat(cfg.Me.FeedFile)
	if !cfg.OnPod() && cfg.SystemMe && errors.Is(statErr, os.ErrNotExist) {
		note, err := core.CreateSystemFeed(context.Background(), cfg, twtxt.AnonymousUserAgent(version))
		if err != nil {
			return next, false, fmt.Errorf("creating your feed: %w", err)
		}
		notes = append(notes, note)
		statErr = nil
	}
	// A feed file that went missing is fetched back from where it's
	// published, never replaced by an empty one.
	if !cfg.OnPod() && errors.Is(statErr, os.ErrNotExist) {
		restored, ok, err := ui.RunRecover(cfg, version, len(list) > 1)
		if err != nil {
			return next, false, err
		}
		if !ok && len(list) > 1 {
			return ui.Switch{Skip: acc.Name(), Notes: []string{acc.Label() + " isn't open: its feed file is missing"}}, true, nil
		}
		if !ok {
			fmt.Println("twtxter needs your feed file to start. Run twtxter again when you're ready.")
			return next, false, nil
		}
		notes = append(notes, restored...)
	}

	// Opening twtxter stops the one syncing in the background (ctrl+z).
	if err := background.Stop(paths.DataDir, 10*time.Second); err != nil && !errors.Is(err, background.ErrNotRunning) {
		warnings = append(warnings, err.Error())
	}

	svc, st, err := openAccount(cfg, paths)
	if err != nil {
		return next, false, err
	}
	defer st.Close()
	if sw.Fresh {
		if err := svc.StartFresh(context.Background()); err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	if err := config.Remember(paths.DataDir, paths.ConfigFile, acc.Name()); err != nil {
		warnings = append(warnings, "This account won't be the one that opens next time: "+err.Error())
	}

	app := ui.New(ui.Options{
		Service:  svc,
		Config:   cfg,
		Paths:    paths,
		Caps:     p.probe(cfg.Images.Protocol),
		Version:  version,
		Commit:   commit(),
		Warnings: warnings,
		Notes:    notes,
		Hide: func(t background.Terminal) error {
			return hide(paths, p.debug, acc.Name(), t)
		},
		Open: func(other config.Account) (*core.Service, error) { return openAlone(paths, other) },
	})
	_, err = tea.NewProgram(app).Run()
	app.Close()
	_ = st.Set("session_end", time.Now().Format(time.RFC3339))
	if err == nil && app.Hidden() {
		fmt.Println("twtxter keeps syncing in the background: run twtxter to open it.")
	}
	next, again = app.Switched()
	return next, again && err == nil, err
}

// hide starts the twtxter that keeps syncing in this terminal once the
// interface quits (ctrl+z), account having been open: this executable
// again, detached, replacing any other.
func hide(paths config.Paths, debug bool, account string, t background.Terminal) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cfgPath, err := filepath.Abs(paths.ConfigFile)
	if err != nil {
		return err
	}
	if err := background.Stop(paths.DataDir, 10*time.Second); err != nil && !errors.Is(err, background.ErrNotRunning) {
		return err
	}
	args := []string{"-config", cfgPath, "-account", account}
	if debug {
		args = append(args, "-debug")
	}
	// Its panics, if any, land in background.log.
	logPath := filepath.Join(paths.DataDir, "background.log")
	errLog, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		defer errLog.Close()
	}
	if err := background.Start(exe, args, t, os.Stdout, errLog); err != nil {
		return err
	}
	if !background.WaitStarted(paths.DataDir, 3*time.Second) {
		_ = background.Stop(paths.DataDir, 2*time.Second)
		return errors.New("it didn't start; see " + logPath)
	}
	return nil
}

// runBackground is the twtxter that syncs on once the interface is hidden,
// printing new twts and mentions to the terminal t (see package
// background): every account, the one that was open first.
func runBackground(paths config.Paths, account string, t background.Terminal) error {
	cfg, _, err := config.Load(paths.ConfigFile)
	if err != nil {
		return err
	}
	list, _ := cfg.Accounts()
	acc, err := config.FindAccount(list, account)
	if err != nil {
		return err
	}
	release, err := background.Hold(paths.DataDir)
	if errors.Is(err, background.ErrRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	// Let the interface that started us finish quitting.
	background.WaitParent(5 * time.Second)

	var accounts []ui.Options
	for i, acc := range append([]config.Account{acc}, ui.OtherAccounts(paths.DataDir, list, acc.Name(), version)...) {
		svc, err := openAlone(paths, acc)
		if err != nil && i == 0 {
			return err
		}
		if err != nil {
			log.Printf("%s: %v", acc.Label(), err)
			continue
		}
		defer svc.Store.Close()
		accounts = append(accounts, ui.Options{
			Service: svc,
			Config:  svc.Cfg,
			Paths:   paths,
			Caps:    media.Caps{Term: t.Term, Tmux: t.Tmux},
			Version: version,
		})
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	return ui.RunBackground(ctx, accounts, t.Dark, func() bool { return t.Gone(os.Stdout) })
}
