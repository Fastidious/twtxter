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
	"runtime/debug"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/ui"
)

// version is the release version. Builds made at a release tag set it from
// the tag (see the Makefile).
var version = "0.1.0"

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
