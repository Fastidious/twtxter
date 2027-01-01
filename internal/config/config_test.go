package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTemplateRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := WriteNew(p, Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: "~/twtxt.txt"}, `rsync -az "$TWTXTER_FEED_DIR/" host:/x/`); err != nil {
		t.Fatal(err)
	}
	cfg, warns, err := Load(p)
	if err != nil || len(warns) > 0 {
		t.Fatalf("load: %v %v", err, warns)
	}
	if cfg.Me.Nick != "me" || !filepath.IsAbs(cfg.Me.FeedFile) || cfg.Sync.Interval.Duration != 10*time.Minute {
		t.Errorf("cfg = %+v", cfg)
	}
	if cfg.Publish.Hook != `rsync -az "$TWTXTER_FEED_DIR/" host:/x/` {
		t.Errorf("hook = %q", cfg.Publish.Hook)
	}
}

func TestWarnings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte("[ui]\nmode = \"purple\"\nbogus = 1\n[sync]\ninterval = \"5s\"\n[[filters]]\nkind = \"regex\"\nvalue = \"(\"\n"), 0o644)
	cfg, warns, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(warns, "\n")
	for _, want := range []string{"bogus", "ui.mode", "sync.interval", "regex"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing warning about %s in:\n%s", want, joined)
		}
	}
	if cfg.UI.Mode != "auto" || cfg.Sync.Interval.Duration != time.Minute || len(cfg.Filters) != 0 {
		t.Errorf("fallbacks not applied: %+v", cfg.UI)
	}
}

func TestSyntaxError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte("[ui\n"), 0o644)
	if _, _, err := Load(p); err == nil || !strings.Contains(err.Error(), ":1:") {
		t.Errorf("err = %v", err)
	}
	if _, _, err := Load(filepath.Join(t.TempDir(), "missing.toml")); err != ErrNotExist {
		t.Errorf("missing: %v", err)
	}
}

// The languages in the config replace the default one.
func TestSpellingLanguages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for text, want := range map[string]string{
		"": "true [en_GB]",
		"[spelling]\nlanguages = [\"es_ES\", \"de_DE\"]\n": "true [es_ES de_DE]",
		"[spelling]\nenabled = false\n":                    "false [en_GB]",
	} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, warnings, err := Load(path)
		if err != nil || len(warnings) > 0 {
			t.Fatal(warnings, err)
		}
		if got := fmt.Sprint(cfg.Spelling.Enabled, " ", cfg.Spelling.Languages); got != want {
			t.Errorf("%q gives %s, want %s", text, got, want)
		}
	}
}
