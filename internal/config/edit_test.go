package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetPublish(t *testing.T) {
	cases := map[string]string{
		"rendered template": Render(Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/twtxt.txt"}, "old hook"),
		"no publish table":  "# my config\n[me]\nnick = \"me\"\n",
		"multi-line hook":   "[publish]\nhook = \"\"\"\nline one\nline two\n\"\"\"\ntimeout = \"10s\"\n\n[ui]\nmode = \"dark\" # keep me\n",
	}
	hook := `rsync -az "$TWTXTER_FEED_DIR/" me@host:/var/www/ && echo 'done'`
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.toml")
			os.WriteFile(p, []byte(content), 0o600)
			want := Publish{Hook: hook, Timeout: dur(90 * time.Second), Delay: true, DelayFor: dur(5 * time.Minute)}
			if err := SetPublish(p, want); err != nil {
				t.Fatal(err)
			}
			cfg, warnings, err := Load(p)
			if err != nil || len(warnings) > 0 {
				t.Fatal(err, warnings)
			}
			if cfg.Publish != want {
				t.Errorf("got %+v, want %+v", cfg.Publish, want)
			}
			b, _ := os.ReadFile(p)
			s := string(b)
			assignments := 0
			for _, l := range strings.Split(s, "\n") {
				if strings.HasPrefix(strings.TrimSpace(l), "hook =") {
					assignments++
				}
			}
			if assignments != 1 || strings.Contains(s, "line two") || strings.Contains(s, "old hook") {
				t.Errorf("old hook not cleanly replaced:\n%s", s)
			}
			// Everything else is untouched.
			for _, keep := range []string{"# keep me", "# my config", "# Runs after every change"} {
				if strings.Contains(content, keep) && !strings.Contains(s, keep) {
					t.Errorf("lost %q:\n%s", keep, s)
				}
			}
			if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
				t.Errorf("file mode changed to %v", st.Mode().Perm())
			}
		})
	}
}

func TestSetSync(t *testing.T) {
	cases := map[string]string{
		"rendered template": Render(Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/twtxt.txt"}, ""),
		"no tables":         "# my config\n[me]\nnick = \"me\"\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.toml")
			os.WriteFile(p, []byte(content), 0o600)
			if err := SetSync(p, 90*time.Minute, false, 6*time.Hour); err != nil {
				t.Fatal(err)
			}
			cfg, warnings, err := Load(p)
			if err != nil || len(warnings) > 0 {
				t.Fatal(err, warnings)
			}
			if cfg.Sync.Interval.Duration != 90*time.Minute || cfg.Sync.RespectRefresh || cfg.Discovery.PeekInterval.Duration != 6*time.Hour {
				t.Errorf("got %+v %+v", cfg.Sync, cfg.Discovery)
			}
			b, _ := os.ReadFile(p)
			s := string(b)
			assignments := 0
			for _, l := range strings.Split(s, "\n") {
				if strings.HasPrefix(strings.TrimSpace(l), "interval =") {
					assignments++
				}
			}
			if assignments != 1 || !strings.Contains(s, "interval = '90m'") || !strings.Contains(s, "peek_interval = '6h'") {
				t.Errorf("intervals not cleanly set:\n%s", s)
			}
			// Everything else is untouched.
			for _, keep := range []string{"# my config", "# minimum time between fetches of a feed", "concurrency = 8"} {
				if strings.Contains(content, keep) && !strings.Contains(s, keep) {
					t.Errorf("lost %q:\n%s", keep, s)
				}
			}
		})
	}
}

func TestSetMeURL(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte(Render(Me{Nick: "me", URL: "https://tilde.town", FeedFile: "/tmp/t.txt"}, "")), 0o644)
	if err := SetMeURL(p, "https://tilde.town/~me/twtxt.txt"); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(p)
	if err != nil || cfg.Me.URL != "https://tilde.town/~me/twtxt.txt" || cfg.Me.Nick != "me" {
		t.Errorf("cfg.Me = %+v, err %v", cfg.Me, err)
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		60 * time.Second: "60s", 90 * time.Second: "90s", 2 * time.Minute: "2m",
		time.Hour: "1h", 90 * time.Minute: "90m", 1500 * time.Millisecond: "1.5s",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestTomlString(t *testing.T) {
	for in, want := range map[string]string{
		`rsync "$X"`:  `'rsync "$X"'`,
		`echo 'hi'`:   `"echo 'hi'"`,
		"a\nb":        `"a\nb"`,
		`back\slash'`: `"back\\slash'"`,
	} {
		if got := tomlString(in); got != want {
			t.Errorf("tomlString(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestSetTimeline(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte(Render(Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/t.txt"}, "")), 0o644)
	if err := SetTimeline(p, "grouped"); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(p)
	if err != nil || cfg.UI.Timeline != "grouped" || cfg.UI.ThreadView != "tree" {
		t.Fatalf("cfg.UI = %+v, err %v", cfg.UI, err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "\ntimeline = \"grouped\" # chronological | grouped\n") {
		t.Errorf("timeline line not updated in place, comment kept:\n%s", b)
	}
}

func TestTrailingComment(t *testing.T) {
	for in, want := range map[string]string{
		` "chronological" # chronological | grouped`: ` # chronological | grouped`,
		` "twtxter"         # a | b`:                 `         # a | b`,
		` "a#b"`:                                     ``,
		` "a#b" # c#d`:                               ` # c#d`,
		` 'x # y'	# z`:                               "\t# z",
		` 280`:                                       ``,
		` 280 # chars`:                               ` # chars`,
	} {
		if got := trailingComment(in); got != want {
			t.Errorf("trailingComment(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetTheme(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte(Render(Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/t.txt"}, "")), 0o644)
	if err := SetTheme(p, "gruvbox"); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(p)
	if err != nil || cfg.UI.Theme != "gruvbox" || cfg.UI.ThreadView != "tree" {
		t.Fatalf("cfg.UI = %+v, err %v", cfg.UI, err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "\ntheme = \"gruvbox\"         # twtxter | catppuccin") {
		t.Errorf("theme line not updated in place, comment kept:\n%s", b)
	}
}

func TestSetHideBots(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte(Render(Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/t.txt"}, "")), 0o644)
	if err := SetHideBots(p, true); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(p)
	if err != nil || !cfg.UI.HideBots || cfg.UI.ShowDomain != "always" {
		t.Fatalf("cfg.UI = %+v, err %v", cfg.UI, err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "\nhide_bots = true\n") || strings.Contains(string(b), "hide_bots = false") {
		t.Errorf("hide_bots line not updated in place:\n%s", b)
	}
	if err := SetHideBots(p, false); err != nil {
		t.Fatal(err)
	}
	if cfg, _, _ := Load(p); cfg.UI.HideBots {
		t.Error("hide_bots still true after setting it back to false")
	}
}

func TestSetThreadView(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte(Render(Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/t.txt"}, "")), 0o644)
	if err := SetThreadView(p, "flat"); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(p)
	if err != nil || cfg.UI.ThreadView != "flat" || cfg.UI.Timeline != "chronological" {
		t.Fatalf("cfg.UI = %+v, err %v", cfg.UI, err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "\nthread_view = \"flat\"      # tree | flat\n") {
		t.Errorf("thread_view line not updated in place, comment kept:\n%s", b)
	}
}

func TestDelayDefaultsAndBounds(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte(Render(Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "/tmp/t.txt"}, "")), 0o644)
	cfg, warnings, err := Load(p)
	if err != nil || len(warnings) > 0 {
		t.Fatal(err, warnings)
	}
	if cfg.Publish.Delay || cfg.Publish.DelayFor.Duration != 3*time.Minute {
		t.Errorf("template: delay %v for %v, want off for 3m", cfg.Publish.Delay, cfg.Publish.DelayFor)
	}
	os.WriteFile(p, []byte("[publish]\ndelay = true\ndelay_for = \"2s\"\n"), 0o644)
	cfg, warnings, _ = Load(p)
	if !cfg.Publish.Delay || cfg.Publish.DelayFor.Duration != 3*time.Minute || len(warnings) != 1 {
		t.Errorf("2s: delay %v for %v, warnings %q", cfg.Publish.Delay, cfg.Publish.DelayFor, warnings)
	}
}
