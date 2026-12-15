//go:build unix

package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.mills.io/fastidious/twtxter/internal/config"
)

// The feed the system file gives you starts readable by the web server,
// whatever the umask, and the note says whether it's online.
func TestCreateSystemFeed(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)

	home := t.TempDir()
	www := filepath.Join(home, "public_html")
	other := "# nick = someone\n\n2026-01-01T00:00:00Z\thello\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/~me/twtxt.txt":
			http.ServeFile(w, r, filepath.Join(www, "twtxt.txt"))
		case "/other.txt":
			w.Write([]byte(other))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name, url string
		want      []string
	}{
		{"online", srv.URL + "/~me/twtxt.txt", []string{"online at " + srv.URL + "/~me/twtxt.txt"}},
		{"missing", srv.URL + "/~nobody/twtxt.txt", []string{"isn't online at", "administrator"}},
		{"another feed", srv.URL + "/other.txt", []string{"holds another feed, with 1 twt", "/etc/twtxter.conf"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os.RemoveAll(www)
			cfg := config.Default()
			cfg.System = &config.System{Path: "/etc/twtxter.conf"}
			cfg.Me = config.Me{Nick: "me", URL: tc.url, FeedFile: filepath.Join(www, "twtxt.txt")}
			note, err := CreateSystemFeed(context.Background(), cfg, "test")
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tc.want {
				if !strings.Contains(note, w) {
					t.Errorf("note %q lacks %q", note, w)
				}
			}
			for path, want := range map[string]os.FileMode{www: 0o755, cfg.Me.FeedFile: 0o644} {
				if st, err := os.Stat(path); err != nil || st.Mode().Perm() != want {
					t.Errorf("%s: %v %v, want %v", path, st.Mode().Perm(), err, want)
				}
			}
			b, _ := os.ReadFile(cfg.Me.FeedFile)
			if !strings.Contains(string(b), "# nick = me") || !strings.Contains(string(b), "# url = "+tc.url) {
				t.Errorf("feed:\n%s", b)
			}
			// It never replaces a feed.
			if _, err := CreateSystemFeed(context.Background(), cfg, "test"); !os.IsExist(err) {
				t.Errorf("second create: %v", err)
			}
		})
	}
}

// A home folder the web server can't enter gets a hint.
func TestCreateSystemFeedClosedHome(t *testing.T) {
	home := t.TempDir()
	defer func(f func() string) { accountHome = f }(accountHome)
	accountHome = func() string { return home }
	for _, tc := range []struct {
		mode os.FileMode
		hint bool
	}{{0o750, true}, {0o711, false}} {
		os.RemoveAll(filepath.Join(home, "public_html"))
		if err := os.Chmod(home, tc.mode); err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.Me = config.Me{Nick: "me", URL: "http://127.0.0.1:1/twtxt.txt", FeedFile: filepath.Join(home, "public_html", "twtxt.txt")}
		note, err := CreateSystemFeed(context.Background(), cfg, "test")
		if err != nil || strings.Contains(note, "chmod o+x ~") != tc.hint {
			t.Errorf("mode %v: note %q, err %v", tc.mode, note, err)
		}
	}
	os.Chmod(home, 0o700)
}

// On a server whose system file gives you your feed, saving it publishes
// it: no hook is needed, and nothing is left unpublished.
func TestServedInPlace(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	fx.svc.Cfg.Publish.Hook = ""
	ch, err := fx.svc.Post(ctx, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if hr := fx.svc.RunHook(ctx, ch); !hr.Skipped || hr.InPlace || !fx.svc.Unpublished() {
		t.Errorf("without a system file: %+v, unpublished=%v", hr, fx.svc.Unpublished())
	}
	fx.svc.Cfg.System = &config.System{Path: "/etc/twtxter.conf"}
	fx.svc.Cfg.SystemMe = true
	ch, err = fx.svc.Post(ctx, "hello again")
	if err != nil {
		t.Fatal(err)
	}
	if hr := fx.svc.RunHook(ctx, ch); hr.Skipped || !hr.InPlace || hr.Err != nil || fx.svc.Unpublished() {
		t.Errorf("served in place: %+v, unpublished=%v", hr, fx.svc.Unpublished())
	}
}
