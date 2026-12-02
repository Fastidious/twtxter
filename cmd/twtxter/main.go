// Command twtxter is a terminal client for twtxt (https://twtxt.dev).
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/ui"
)

// version is twtxter's version. Release builds set it from the tag (-X
// main.version; see the Makefile and .goreleaser.yml). Otherwise run sets
// it from the module version Go recorded when that is a release (go
// install …@v0.1.1, or a build at a tag), else to devVersion.
var version string

// devVersion is the latest release. Builds made between releases report
// it, next to their commit. scripts/release.sh refuses to tag a version
// this doesn't name, so bump it in the commit that gets released.
const devVersion = "0.2.1"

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

	cfg, warnings, err := config.Load(paths.ConfigFile)
	var notes []string
	switch {
	case errors.Is(err, config.ErrNotExist) || err == nil && !cfg.Configured():
		cfg, notes, err = ui.RunSetup(paths, nil)
		if err != nil {
			return err
		}
		if cfg == nil {
			fmt.Println("Setup cancelled. Run twtxter again when you're ready.")
			return nil
		}
	case err != nil:
		return err
	}

	st, err := store.Open(filepath.Join(paths.DataDir, "twtxter.db"))
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer st.Close()

	caps := media.Probe(cfg.Images.Protocol)
	log.Printf("terminal %q: inline=%s overlay=%s cell=%dx%d tmux=%v", caps.Term, caps.Inline, caps.Overlay, caps.CellW, caps.CellH, caps.Tmux)

	svc := core.New(cfg, st, version)
	app := ui.New(ui.Options{
		Service:  svc,
		Config:   cfg,
		Paths:    paths,
		Caps:     caps,
		Version:  version,
		Commit:   commit(),
		Warnings: append(warnings, notes...),
	})
	p := tea.NewProgram(app)
	_, err = p.Run()
	_ = st.Set("session_end", time.Now().Format(time.RFC3339))
	return err
}
