//go:build unix

package background

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Supported reports whether twtxter can hide in the background now: it
// prints to a terminal, and a shell will have that terminal back.
func Supported() error {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("twtxter isn't printing to a terminal")
	}
	if sid, err := unix.Getsid(0); err != nil || sid == os.Getpid() {
		return ErrNoShell
	}
	return nil
}

// Here describes the terminal of this process, as far as the system
// knows; the interface adds what it detected.
func Here() Terminal {
	sid, _ := unix.Getsid(0)
	return Terminal{Session: sid}
}

// Start runs exe with args in the background for t: in a session of its
// own, so the shell's job control leaves it alone, with stdout on out
// (the terminal it prints to), stdin on /dev/null and stderr on errLog
// (nil: /dev/null), where a panic would land.
func Start(exe string, args []string, t Terminal, out, errLog *os.File) error {
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), env+"="+t.encode())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout = out
	if errLog != nil {
		cmd.Stderr = errLog
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reaped if it ends while this process runs; once this one exits, it
	// carries on as init's.
	go func() { _ = cmd.Wait() }()
	return nil
}

// Hold takes the data directory dir for this background twtxter, failing
// with ErrRunning if another has it. release gives it up.
func Hold(dir string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrRunning
		}
		return nil, err
	}
	if err := writePid(dir); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = os.Remove(filepath.Join(dir, pidFile))
		f.Close() // unlocks
	}, nil
}

// lockHeld reports whether someone holds the lock at path.
func lockHeld(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	switch {
	case err == nil:
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		return false, nil
	case errors.Is(err, unix.EWOULDBLOCK):
		return true, nil
	}
	return false, err
}

// WaitParent waits up to d for the process that started this one to exit
// (the interface, quitting), so that nothing is printed over its last
// frame and only one of them uses the database.
func WaitParent(d time.Duration) {
	parent := os.Getppid()
	deadline := time.Now().Add(d)
	for os.Getppid() == parent && parent != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
}

// Gone reports whether the terminal t is gone: its session ended (the
// shell exited, as when the window closes), or out, the terminal, fails.
func (t Terminal) Gone(out *os.File) bool {
	if t.Session > 1 {
		if err := syscall.Kill(t.Session, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
	}
	_, _, err := term.GetSize(int(out.Fd()))
	return err != nil
}

func terminate(pid int, kill bool) error {
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	return syscall.Kill(pid, sig)
}
