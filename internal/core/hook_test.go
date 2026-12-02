package core

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/store"
)

// A feed kept directly in the home folder must never get the whole home
// folder published.
func TestHookRefusesBroadFeedDir(t *testing.T) {
	fx := newFixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.WriteFile(filepath.Join(home, "secret.txt"), []byte("private"), 0o600)
	fx.svc.Cfg.Me.FeedFile = filepath.Join(home, "twtxt.txt")
	os.WriteFile(fx.svc.Cfg.Me.FeedFile, []byte("# nick = me\n"), 0o644)
	ctx := context.Background()
	ch := Change{Action: "post", Files: []string{fx.svc.Cfg.Me.FeedFile}}

	res := fx.svc.RunHookWith(ctx, `ls "$TWTXTER_FEED_DIR/"`, 5*time.Second, ch)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "refusing to run") || strings.Contains(res.Output, "secret.txt") {
		t.Fatalf("hook using the home folder ran: %+v", res)
	}
	// Relative paths can't reach the home folder either.
	res = fx.svc.RunHookWith(ctx, `ls -A ./`, 5*time.Second, ch)
	if res.Err != nil || strings.Contains(res.Output, "secret.txt") || strings.Contains(res.Output, "twtxt.txt") {
		t.Fatalf("relative hook saw the home folder: %+v", res)
	}
	// Uploading just the feed file is fine.
	res = fx.svc.RunHookWith(ctx, `cat "$TWTXTER_FEED_FILE"`, 5*time.Second, ch)
	if res.Err != nil || res.Output != "# nick = me" {
		t.Fatalf("feed-file hook failed: %+v", res)
	}
}

// A timeout stops everything the hook started, not just the shell.
func TestHookTimeoutKillsChildren(t *testing.T) {
	fx := newFixture(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	hook := `sleep 30 & echo $! > "` + pidFile + `"; wait`
	start := time.Now()
	res := fx.svc.RunHookWith(context.Background(), hook, time.Second, Change{Action: "post"})
	if res.Err == nil || !strings.Contains(res.Err.Error(), "timed out") {
		t.Fatalf("expected a timeout, got %+v", res)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("timeout took %v", time.Since(start))
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("hook child %d survived the timeout", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Changing me.url must not leave a stale copy of your feed behind.
func TestSyncOwnAfterURLChange(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	if _, err := fx.svc.Post(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	fx.svc.Cfg.Me.URL = "https://me.example/new/twtxt.txt"
	if _, err := fx.svc.SyncOwn(ctx); err != nil {
		t.Fatal(err)
	}
	owns, _ := fx.svc.Store.Feeds(store.KindOwn)
	if len(owns) != 1 || owns[0].URL != "https://me.example/new/twtxt.txt" {
		t.Fatalf("own feed records = %+v", owns)
	}
	if n := len(fx.index().Timeline()); n != 1 {
		t.Errorf("timeline shows %d twts, want 1", n)
	}
}
