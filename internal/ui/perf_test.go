package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// TestPerformance checks the plan's target scale: 500 feeds, 50k twts.
// Run with TWTXTER_PERF=1.
func TestPerformance(t *testing.T) {
	if os.Getenv("TWTXTER_PERF") == "" {
		t.Skip("set TWTXTER_PERF=1")
	}
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Default()
	cfg.Me = config.Me{Nick: "me", URL: "https://me.example/twtxt.txt", FeedFile: filepath.Join(dir, "twtxt.txt")}
	os.WriteFile(cfg.Me.FeedFile, []byte("# nick = me\n"), 0o644)
	svc := core.New(cfg, st, "perf")

	start := time.Now()
	base := time.Now().Add(-100 * 24 * time.Hour)
	var roots []string
	for f := 0; f < 500; f++ {
		u := fmt.Sprintf("https://feed%d.example/twtxt.txt", f)
		fd, err := st.UpsertFeed(u, store.KindFollow, fmt.Sprintf("user%d", f))
		if err != nil {
			t.Fatal(err)
		}
		var in []store.IncomingTwt
		for i := 0; i < 100; i++ {
			ts := base.Add(time.Duration(f*100+i) * 97 * time.Second).UTC().Truncate(time.Second)
			text := fmt.Sprintf("Twt %d of feed %d with **some** markdown and a https://example.com/link", i, f)
			if i%5 == 0 && len(roots) > 0 {
				r := roots[(f*7+i)%len(roots)]
				text = "(#" + r + ") @<user1 https://feed1.example/twtxt.txt> a reply " + text
			}
			h, v := twtxt.Hash(u, ts, text)
			if i%10 == 1 {
				roots = append(roots, h)
			}
			s := twtxt.SubjectOf(text)
			it := store.IncomingTwt{Twt: twtxt.Twt{Created: ts, TSRaw: twtxt.FormatTimestamp(ts), Text: text}, Hash: h, HashVersion: v}
			if s != nil {
				it.Subject = s.Hash
			}
			in = append(in, it)
		}
		if _, err := st.ApplyFeed(context.Background(), fd.ID, twtxt.Metadata{}, u, in, false); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("insert 50k twts: %v", time.Since(start))

	start = time.Now()
	ix, err := svc.BuildIndex()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("BuildIndex: %v (%d twts)", time.Since(start), len(ix.All))

	paths := config.Paths{ConfigFile: filepath.Join(dir, "c.toml"), ThemesDir: dir, DictDir: dir, DataDir: dir, CacheDir: dir}
	app := New(Options{Service: svc, Config: cfg, Paths: paths, Caps: media.Caps{Inline: media.ProtoIdenticon, Overlay: media.ProtoHalfBlock, CellW: 8, CellH: 16}, Version: "perf"})
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 48})
	start = time.Now()
	app.Update(indexMsg{ix: ix})
	t.Logf("applyIndex: %v", time.Since(start))

	start = time.Now()
	_ = app.View()
	t.Logf("first View: %v", time.Since(start))

	start = time.Now()
	const n = 50
	for i := 0; i < n; i++ {
		app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		_ = app.View()
	}
	per := time.Since(start) / n
	t.Logf("key+View: %v per frame", per)
	if per > 50*time.Millisecond {
		t.Errorf("navigation too slow: %v per frame", per)
	}
	start = time.Now()
	app.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	_ = app.View()
	t.Logf("grouped toggle: %v", time.Since(start))
	start = time.Now()
	app.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	_ = app.View()
	t.Logf("threads view: %v", time.Since(start))
}
