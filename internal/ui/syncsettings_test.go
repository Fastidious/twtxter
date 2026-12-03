package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/store"
)

func TestSyncSettings(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(cfgPath, h.app.cfg.Me, ""); err != nil {
		t.Fatal(err)
	}
	h.app.cfg.Path = cfgPath

	// The palette offers it.
	h.key("ctrl+p")
	h.key([]string{"s", "y", "n", "c", " ", "s", "e", "t"}...)
	h.key("enter")
	o, ok := h.app.overlays[len(h.app.overlays)-1].(*formOverlay)
	if !ok || o.fm.title != "Sync settings" {
		t.Fatalf("palette didn't open Sync settings: %T", h.app.overlays[len(h.app.overlays)-1])
	}
	view := o.View(h.app)
	for _, want := range []string{"Fetch feeds you follow every", "10m", "● On", "1h"} {
		if !strings.Contains(view, want) {
			t.Errorf("form lacks %q:\n%s", want, view)
		}
	}

	// Too short: the form says so and stays open.
	o.fm.fields[0].input.SetValue("30s")
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if len(h.app.overlays) != 1 || !strings.Contains(o.fm.err, "at least 1m") {
		t.Fatalf("30s accepted: err %q", o.fm.err)
	}

	o.fm.fields[0].input.SetValue("2h")
	h.key("tab", "left")
	o.fm.fields[2].input.SetValue("3h")
	_, cmd := h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if len(h.app.overlays) != 0 {
		t.Fatalf("form didn't close on save: err=%q", o.fm.err)
	}
	cfg, warnings, err := config.Load(cfgPath)
	if err != nil || len(warnings) > 0 || cfg.Sync.Interval.Duration != 2*time.Hour || cfg.Sync.RespectRefresh || cfg.Discovery.PeekInterval.Duration != 3*time.Hour {
		t.Fatalf("config: %+v %+v %v %v", cfg.Sync, cfg.Discovery, warnings, err)
	}
	if h.app.cfg.Sync.Interval.Duration != 2*time.Hour || h.app.cfg.Sync.RespectRefresh {
		t.Error("not applied")
	}

	// Saving reschedules the feeds already fetched with the new intervals.
	// (The batch also holds the toast's expiry tick, so run it alongside.)
	got := make(chan tea.Msg, 4)
	for _, c := range cmd().(tea.BatchMsg) {
		go func() { got <- c() }()
	}
	var m rescheduledMsg
	for ok := false; !ok; {
		select {
		case msg := <-got:
			m, ok = msg.(rescheduledMsg)
		case <-time.After(10 * time.Second):
			t.Fatal("feeds not rescheduled")
		}
	}
	if m.err != nil {
		t.Fatal(m.err)
	}
	feeds, _ := h.svc.Store.Feeds(store.KindFollow, store.KindPeek)
	for _, f := range feeds {
		if f.LastFetch.IsZero() || f.Failures > 0 {
			continue
		}
		want := 2 * time.Hour
		if f.Kind == store.KindPeek {
			want = 3 * time.Hour
		}
		if d := f.NextFetch.Sub(f.LastFetch).Round(time.Second); d != want {
			t.Errorf("%s (%v): next fetch in %v, want %v", f.DisplayNick(), f.Kind, d, want)
		}
	}
}
