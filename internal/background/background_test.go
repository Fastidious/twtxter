//go:build unix

package background

import (
	"encoding/json"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary run again as a background twtxter stand-in: it holds
// the data directory in helperDir, says what it was given, and waits.
const (
	helperEnv = "TWTXTER_BACKGROUND_TEST_HELPER"
	helperDir = "TWTXTER_BACKGROUND_TEST_DIR"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		helper(mode)
		return
	}
	os.Exit(m.Run())
}

func helper(mode string) {
	if mode == "stubborn" {
		signal.Ignore(syscall.SIGTERM)
	}
	release, err := Hold(os.Getenv(helperDir))
	if err != nil {
		os.Exit(3)
	}
	defer release()
	t, _ := FromEnv()
	sid, _ := syscall.Getsid(0)
	json.NewEncoder(os.Stdout).Encode(map[string]any{"terminal": t, "sid": sid, "pid": os.Getpid()})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	select {
	case <-sig:
	case <-time.After(30 * time.Second):
	}
}

// startHelper starts the stand-in for dir with Start, returning what it
// says.
func startHelper(t *testing.T, dir, mode string, term Terminal) map[string]any {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnv, mode)
	t.Setenv(helperDir, dir)
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := Start(exe, []string{"-test.run=^$"}, term, out, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if pid, ok := Running(dir); ok && pid > 0 {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	if !WaitStarted(dir, 5*time.Second) {
		t.Fatal("helper didn't start")
	}
	var said map[string]any
	for range 100 {
		b, _ := os.ReadFile(out.Name())
		if json.Unmarshal(b, &said) == nil {
			return said
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("helper said nothing")
	return nil
}

func TestStartAndStop(t *testing.T) {
	dir := t.TempDir()
	want := Terminal{Session: 4242, Term: "ghostty", Tmux: true, Dark: true}
	said := startHelper(t, dir, "plain", want)

	// It got the terminal, in a session of its own.
	b, _ := json.Marshal(said["terminal"])
	var got Terminal
	json.Unmarshal(b, &got)
	if got != want {
		t.Errorf("terminal = %+v, want %+v", got, want)
	}
	if said["sid"] != said["pid"] {
		t.Errorf("sid %v, pid %v: not in a session of its own", said["sid"], said["pid"])
	}
	pid, ok := Running(dir)
	if !ok || float64(pid) != said["pid"] {
		t.Fatalf("Running = %d, %v; helper is %v", pid, ok, said["pid"])
	}

	if err := Stop(dir, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok := Running(dir); ok {
		t.Error("still running after Stop")
	}
	if _, err := os.Stat(filepath.Join(dir, pidFile)); !os.IsNotExist(err) {
		t.Error("pid file left behind")
	}
	if err := Stop(dir, time.Second); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Stop again = %v, want ErrNotRunning", err)
	}
}

func TestStopKillsStubborn(t *testing.T) {
	dir := t.TempDir()
	startHelper(t, dir, "stubborn", Terminal{})
	if err := Stop(dir, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if _, ok := Running(dir); ok {
		t.Error("still running after Stop")
	}
}

func TestHold(t *testing.T) {
	dir := t.TempDir()
	if _, ok := Running(dir); ok {
		t.Fatal("running before anything held it")
	}
	release, err := Hold(dir)
	if err != nil {
		t.Fatal(err)
	}
	if pid, ok := Running(dir); !ok || pid != os.Getpid() {
		t.Errorf("Running = %d, %v", pid, ok)
	}
	if _, err := Hold(dir); !errors.Is(err, ErrRunning) {
		t.Errorf("second Hold = %v, want ErrRunning", err)
	}
	if err := Stop(dir, time.Second); err == nil || !strings.Contains(err.Error(), "this process") {
		t.Errorf("Stop of ourselves = %v", err)
	}
	release()
	if _, ok := Running(dir); ok {
		t.Error("running after release")
	}
}

func TestFromEnv(t *testing.T) {
	if _, ok := FromEnv(); ok {
		t.Fatal("FromEnv without the variable")
	}
	want := Terminal{Session: 7, Term: "kitty", Tmux: false, Dark: true}
	t.Setenv(env, want.encode())
	if got, ok := FromEnv(); !ok || got != want {
		t.Errorf("FromEnv = %+v, %v; want %+v", got, ok, want)
	}
}

func TestGone(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "not-a-terminal"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if !(Terminal{Session: os.Getpid()}).Gone(f) {
		t.Error("a file isn't a terminal: gone")
	}
	if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
		defer tty.Close()
		sid, _ := syscall.Getsid(0)
		if (Terminal{Session: sid}).Gone(tty) {
			t.Error("this terminal is here")
		}
		// A session whose shell has exited: a pid that can't exist.
		if !(Terminal{Session: 1 << 30}).Gone(tty) {
			t.Error("session ended: gone")
		}
	}
}
