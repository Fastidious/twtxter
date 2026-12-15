package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// A system file on this computer mustn't change what the tests see.
	SystemFiles, systemFile = nil, ""
	os.Exit(m.Run())
}

// useSystem makes content the system file for one test.
func useSystem(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "twtxter.conf")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	SystemFiles = []string{filepath.Join(t.TempDir(), "missing.conf"), p}
	t.Cleanup(func() { SystemFiles = nil })
	return p
}

const tilde = `[me]
feed_file = "%home/public_html/twtxt.txt"
url = "https://example.com/~%user/%twtxt?x=%20"

[ui]
theme = "gruvbox"

[sync]
interval = "30m"
`

func TestSystemOnly(t *testing.T) {
	sys := useSystem(t, tilde)
	userFile := filepath.Join(t.TempDir(), "config.toml")
	cfg, warns, err := Load(userFile)
	if err != nil || len(warns) > 0 {
		t.Fatalf("load: %v %v", err, warns)
	}
	a := CurrentAccount()
	want := Me{
		Nick:     a.User,
		URL:      "https://example.com/~" + a.User + "/twtxt.txt?x=%20",
		FeedFile: filepath.Join(a.Home, "public_html", "twtxt.txt"),
	}
	if cfg.Me != want {
		t.Errorf("me = %+v, want %+v", cfg.Me, want)
	}
	if !cfg.HasLocal() || !cfg.SystemMe || cfg.System.Path != sys || cfg.Path != userFile {
		t.Errorf("systemMe=%v system=%+v path=%s", cfg.SystemMe, cfg.System, cfg.Path)
	}
	if cfg.UI.Theme != "gruvbox" || cfg.Sync.Interval.Duration != 30*time.Minute || cfg.UI.Mode != "auto" {
		t.Errorf("defaults: theme=%s interval=%v mode=%s", cfg.UI.Theme, cfg.Sync.Interval, cfg.UI.Mode)
	}
	if !cfg.Discovery.Local {
		t.Error("discovery.local is off by default")
	}
}

func TestSystemThenUser(t *testing.T) {
	useSystem(t, tilde)
	userFile := filepath.Join(t.TempDir(), "config.toml")
	// An empty nick is one the user didn't set; the theme is theirs.
	os.WriteFile(userFile, []byte("[me]\nnick = \"\"\nurl = \"\"\n[ui]\ntheme = \"ansi\"\n"), 0o644)
	cfg, warns, err := Load(userFile)
	if err != nil || len(warns) > 0 {
		t.Fatalf("load: %v %v", err, warns)
	}
	if cfg.Me.Nick != CurrentAccount().User || !strings.HasPrefix(cfg.Me.URL, "https://example.com/~") || !cfg.SystemMe {
		t.Errorf("me = %+v, systemMe=%v", cfg.Me, cfg.SystemMe)
	}
	if cfg.UI.Theme != "ansi" || cfg.Sync.Interval.Duration != 30*time.Minute {
		t.Errorf("theme=%s interval=%v", cfg.UI.Theme, cfg.Sync.Interval)
	}

	// A nick of their own: the feed is still the system's.
	os.WriteFile(userFile, []byte("[me]\nnick = \"dc\"\n"), 0o644)
	cfg, _, _ = Load(userFile)
	if cfg.Me.Nick != "dc" || !strings.HasSuffix(cfg.Me.FeedFile, "public_html/twtxt.txt") || cfg.SystemMe {
		t.Errorf("me = %+v, systemMe=%v", cfg.Me, cfg.SystemMe)
	}
}

func TestSystemWithoutMe(t *testing.T) {
	useSystem(t, "[ui]\ntheme = \"gruvbox\"\n")
	cfg, warns, err := Load(filepath.Join(t.TempDir(), "config.toml"))
	if err != nil || len(warns) > 0 {
		t.Fatalf("load: %v %v", err, warns)
	}
	if cfg.Configured() || cfg.SystemMe || cfg.Me != (Me{}) || cfg.UI.Theme != "gruvbox" {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestSystemRefused(t *testing.T) {
	cases := map[string]struct {
		content string
		mode    os.FileMode
		warn    string
	}{
		"world writable": {tilde, 0o666, "others can change it"},
		"group writable": {tilde, 0o664, "others can change it"},
		"broken":         {"[me\n", 0o644, "ignoring"},
		"unknown key":    {tilde + "bogus = 1\n", 0o644, "unknown setting"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := useSystem(t, c.content)
			if err := os.Chmod(p, c.mode); err != nil {
				t.Fatal(err)
			}
			cfg, warns, err := Load(filepath.Join(t.TempDir(), "config.toml"))
			joined := strings.Join(warns, "\n")
			if !strings.Contains(joined, c.warn) || !strings.Contains(joined, p) {
				t.Errorf("warnings = %q", joined)
			}
			if c.warn == "unknown setting" {
				if err != nil || !cfg.SystemMe {
					t.Errorf("err=%v systemMe=%v", err, cfg.SystemMe)
				}
				return
			}
			if err != ErrNotExist || cfg.System != nil || cfg.UI.Theme != "twtxter" {
				t.Errorf("err=%v system=%+v theme=%s", err, cfg.System, cfg.UI.Theme)
			}
		})
	}
}

func TestExpandVars(t *testing.T) {
	s := &System{Me: Me{Nick: "%user", FeedFile: "~/www/%user.txt", URL: "gopher://h/0/~%user/%twtxt/%nick%"}}
	got := s.For(Account{User: "ann", Home: "/home/ann"})
	want := Me{Nick: "ann", FeedFile: "/home/ann/www/ann.txt", URL: "gopher://h/0/~ann/ann.txt/%nick%"}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestEditWithoutUserFile(t *testing.T) {
	sys := useSystem(t, tilde)
	userFile := filepath.Join(t.TempDir(), "sub", "config.toml")
	if err := SetTheme(userFile, "tokyonight"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(userFile)
	s := string(b)
	if !strings.Contains(s, "theme = \"tokyonight\"") || strings.Contains(s, "interval") || strings.Contains(s, "[me]") || !strings.Contains(s, sys) {
		t.Errorf("user file:\n%s", s)
	}
	cfg, warns, err := Load(userFile)
	if err != nil || len(warns) > 0 || cfg.UI.Theme != "tokyonight" || cfg.Sync.Interval.Duration != 30*time.Minute || !cfg.SystemMe {
		t.Errorf("load: %v %v %+v", err, warns, cfg)
	}

	// Connecting to a pod keeps the system's settings in effect.
	other := filepath.Join(t.TempDir(), "config.toml")
	if err := SetPod(other, Pod{URL: "https://pod.example", Nick: "ann"}); err != nil {
		t.Fatal(err)
	}
	cfg, _, _ = Load(other)
	if !cfg.OnPod() || cfg.UI.Theme != "gruvbox" || cfg.Sync.Interval.Duration != 30*time.Minute {
		t.Errorf("after SetPod: %+v", cfg)
	}

	// Without a system file, a missing file is still an error.
	SystemFiles = nil
	if err := SetTheme(filepath.Join(t.TempDir(), "config.toml"), "ansi"); err == nil {
		t.Error("edited a missing file")
	}
}

func TestWriteNewWithSystem(t *testing.T) {
	useSystem(t, "[ui]\ntheme = \"gruvbox\"\n")
	p := filepath.Join(t.TempDir(), "config.toml")
	me := Me{Nick: "ann", URL: "https://ann.example/twtxt.txt", FeedFile: "/tmp/ann/twtxt.txt"}
	if err := WriteNew(p, me, "rsync x y"); err != nil {
		t.Fatal(err)
	}
	cfg, warns, err := Load(p)
	if err != nil || len(warns) > 0 {
		t.Fatalf("load: %v %v", err, warns)
	}
	if cfg.Me != me || cfg.Publish.Hook != "rsync x y" || cfg.UI.Theme != "gruvbox" || cfg.SystemMe {
		t.Errorf("cfg = %+v", cfg)
	}
}
