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
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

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
const devVersion = "0.8.0"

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
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("twtxter", ui.VersionLabel(version, commit()))
		return nil
	}
	paths.ConfigFile = *cfgPath
	paths.ThemesDir = filepath.Join(filepath.Dir(*cfgPath), "themes")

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
		cfg, _, err := config.Load(paths.ConfigFile)
		if err != nil || !cfg.Configured() {
			return err
		}
		return runBackground(cfg, paths, t)
	}
	// Connecting to a pod, or disconnecting, opens the other account.
	var notes []string
	for {
		note, again, err := open(paths, *debug, notes)
		if err != nil || !again {
			return err
		}
		notes = []string{note}
	}
}

// openAccount opens the account the configuration names, the local feed or
// one on a pod, each with a database of its own.
func openAccount(cfg *config.Config, paths config.Paths) (*core.Service, *store.Store, error) {
	if !cfg.OnPod() {
		st, err := store.Open(filepath.Join(paths.DataDir, "twtxter.db"))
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

// open shows the interface for the configured account, setting one up
// first if there's none. again reports that it quit to open another, note
// what to say there.
func open(paths config.Paths, debug bool, notes []string) (note string, again bool, err error) {
	cfg, warnings, err := config.Load(paths.ConfigFile)
	switch {
	case errors.Is(err, config.ErrNotExist) || err == nil && !cfg.Configured():
		var found []string
		cfg, found, err = ui.RunSetup(paths, version)
		if err != nil {
			return "", false, err
		}
		if cfg == nil {
			fmt.Println("Setup cancelled. Run twtxter again when you're ready.")
			return "", false, nil
		}
		notes = append(notes, found...)
	case err != nil:
		return "", false, err
	}
	// On a server whose system file gives you a feed, the web server
	// publishes the file itself: a missing one is a feed not started yet.
	_, statErr := os.Stat(cfg.Me.FeedFile)
	if !cfg.OnPod() && cfg.SystemMe && errors.Is(statErr, os.ErrNotExist) {
		note, err := core.CreateSystemFeed(context.Background(), cfg, twtxt.AnonymousUserAgent(version))
		if err != nil {
			return "", false, fmt.Errorf("creating your feed: %w", err)
		}
		notes = append(notes, note)
		statErr = nil
	}
	// A feed file that went missing is fetched back from where it's
	// published, never replaced by an empty one.
	if !cfg.OnPod() && errors.Is(statErr, os.ErrNotExist) {
		restored, ok, err := ui.RunRecover(cfg, version)
		if err != nil {
			return "", false, err
		}
		if !ok {
			fmt.Println("twtxter needs your feed file to start. Run twtxter again when you're ready.")
			return "", false, nil
		}
		notes = append(notes, restored...)
	}

	// Opening twtxter stops the one syncing in the background (ctrl+z).
	if err := background.Stop(paths.DataDir, 10*time.Second); err != nil && !errors.Is(err, background.ErrNotRunning) {
		warnings = append(warnings, err.Error())
	}

	svc, st, err := openAccount(cfg, paths)
	if err != nil {
		return "", false, err
	}
	defer st.Close()

	caps := media.Probe(cfg.Images.Protocol)
	log.Printf("terminal %q: inline=%s overlay=%s cell=%dx%d tmux=%v", caps.Term, caps.Inline, caps.Overlay, caps.CellW, caps.CellH, caps.Tmux)

	app := ui.New(ui.Options{
		Service:  svc,
		Config:   cfg,
		Paths:    paths,
		Caps:     caps,
		Version:  version,
		Commit:   commit(),
		Warnings: warnings,
		Notes:    notes,
		Hide: func(t background.Terminal) error {
			return hide(paths, debug, t)
		},
	})
	p := tea.NewProgram(app)
	_, err = p.Run()
	app.Close()
	_ = st.Set("session_end", time.Now().Format(time.RFC3339))
	if err == nil && app.Hidden() {
		fmt.Println("twtxter keeps syncing in the background: run twtxter to open it.")
	}
	note, again = app.Switched()
	return note, again && err == nil, err
}

// hide starts the twtxter that keeps syncing in this terminal once the
// interface quits (ctrl+z): this executable again, detached, replacing
// any other.
func hide(paths config.Paths, debug bool, t background.Terminal) error {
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
	args := []string{"-config", cfgPath}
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
// background).
func runBackground(cfg *config.Config, paths config.Paths, t background.Terminal) error {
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

	svc, st, err := openAccount(cfg, paths)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	o := ui.Options{
		Service: svc,
		Config:  cfg,
		Paths:   paths,
		Caps:    media.Caps{Term: t.Term, Tmux: t.Tmux},
		Version: version,
	}
	return ui.RunBackground(ctx, o, t.Dark, func() bool { return t.Gone(os.Stdout) })
}
