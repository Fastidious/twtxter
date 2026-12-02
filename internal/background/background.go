// Package background keeps twtxter syncing once its interface is hidden
// (ctrl+z): the same executable, started again detached, syncs your feeds
// and prints new twts and mentions to the terminal twtxter was hidden in.
// Running twtxter again stops it and opens the interface; it also stops
// when that terminal closes.
//
// background.lock in the data directory, flocked by the background
// twtxter for as long as it runs, keeps it single; background.pid then
// says its pid. A process that dies gives the lock up with it.
package background

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	lockFile = "background.lock"
	pidFile  = "background.pid"
	// env marks a twtxter started to run in the background; its value is
	// the encoded Terminal.
	env = "TWTXTER_BACKGROUND"
)

var (
	// ErrRunning means another background twtxter has the data directory.
	ErrRunning = errors.New("twtxter is already running in the background")
	// ErrNotRunning is what Stop says when nothing ran in the background.
	ErrNotRunning = errors.New("twtxter isn't running in the background")
	// ErrNoShell means twtxter isn't running under a shell, so hiding it
	// would close its terminal (it is a tmux pane's or a terminal
	// window's only command, or ran with exec).
	ErrNoShell = errors.New("there's no shell to go back to")
	// ErrUnsupported is returned on systems without the needed calls.
	ErrUnsupported = errors.New("not supported on this system")
)

// Terminal is what the background twtxter needs to know of the terminal
// it prints to, from the interface that detected it: it can't query the
// terminal itself, which the shell is using.
type Terminal struct {
	// Session is the terminal's session (the pid of its shell): when it
	// ends, the terminal is gone and so is the background twtxter.
	Session int
	Term    string // the terminal program, as media.Caps.Term
	Tmux    bool
	Dark    bool // the interface ran in dark mode
}

func (t Terminal) encode() string {
	return fmt.Sprintf("session=%d term=%s tmux=%t dark=%t", t.Session, t.Term, t.Tmux, t.Dark)
}

// FromEnv reports whether this process was started to run in the
// background, and for which terminal.
func FromEnv() (Terminal, bool) {
	v, ok := os.LookupEnv(env)
	if !ok {
		return Terminal{}, false
	}
	var t Terminal
	for _, kv := range strings.Fields(v) {
		k, val, _ := strings.Cut(kv, "=")
		switch k {
		case "session":
			t.Session, _ = strconv.Atoi(val)
		case "term":
			t.Term = val
		case "tmux":
			t.Tmux = val == "true"
		case "dark":
			t.Dark = val == "true"
		}
	}
	return t, true
}

// Running reports the background twtxter for the data directory dir: its
// pid (0 if it hasn't said yet), when there is one.
func Running(dir string) (pid int, ok bool) {
	held, err := lockHeld(filepath.Join(dir, lockFile))
	if err != nil || !held {
		return 0, false
	}
	// One that has only just taken the lock may not have written its pid.
	for range 20 {
		if pid, err := readPid(dir); err == nil {
			return pid, true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return 0, true
}

// Stop ends the background twtxter for the data directory dir, waiting up
// to wait for it to go (then killing it).
func Stop(dir string, wait time.Duration) error {
	pid, ok := Running(dir)
	if !ok {
		return ErrNotRunning
	}
	if pid == 0 {
		return errors.New("the background twtxter didn't say its pid (" + filepath.Join(dir, pidFile) + ")")
	}
	if pid == os.Getpid() {
		return errors.New("the background twtxter is this process")
	}
	if err := terminate(pid, false); err != nil {
		return fmt.Errorf("stopping the background twtxter (pid %d): %w", pid, err)
	}
	if gone(dir, wait) {
		return nil
	}
	_ = terminate(pid, true)
	if gone(dir, 2*time.Second) {
		return nil
	}
	return fmt.Errorf("the background twtxter (pid %d) didn't stop", pid)
}

// WaitStarted waits up to d for a background twtxter started for dir to
// hold its lock.
func WaitStarted(dir string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if _, ok := Running(dir); ok {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// gone waits up to d for the lock to be free.
func gone(dir string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if _, ok := Running(dir); !ok {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func writePid(dir string) error {
	path := filepath.Join(dir, pidFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, fmt.Appendf(nil, "%d\n", os.Getpid()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readPid(dir string) (int, error) {
	b, err := os.ReadFile(filepath.Join(dir, pidFile))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return 0, fmt.Errorf("bad %s: %q", pidFile, b)
	}
	return pid, nil
}
