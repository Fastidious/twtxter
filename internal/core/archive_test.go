package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// A post past archive.max_twts writes the archive but leaves the feed
// whole; the feed is trimmed only once the archive is online.
func TestArchiveWaitsUntilOnline(t *testing.T) {
	fx := newFixture(t) // archive.max_twts = 10, keep = 3
	fx.svc.Cfg.Me.URL = fx.url("/twtxt.txt")
	ctx := context.Background()
	var ch Change
	for i := range 11 {
		var err error
		if ch, err = fx.svc.Post(ctx, fmt.Sprintf("twt %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	name, path := fx.svc.PendingArchive()
	if name == "" || !slices.Contains(ch.Files, path) {
		t.Fatalf("no pending archive: %q, change files %v", name, ch.Files)
	}
	feed := func() *twtxt.Feed {
		ff, _ := fx.svc.LoadOwn()
		return ff.Parse()
	}
	if f := feed(); len(f.Twts) != 11 || f.Meta.Get("prev") != "" {
		t.Fatalf("feed trimmed before its archive is online: %d twts, prev %q", len(f.Twts), f.Meta.Get("prev"))
	}

	// Every publish lists the archive until it's online.
	res := fx.svc.RunHookWith(ctx, `printf '%s' "$TWTXTER_CHANGED_FILES"`, 5*time.Second, Change{Action: "edit", Files: []string{fx.svc.Cfg.Me.FeedFile}})
	if want := fx.svc.Cfg.Me.FeedFile + "\n" + path; res.Err != nil || res.Output != want {
		t.Errorf("TWTXTER_CHANGED_FILES = %q (%v), want %q", res.Output, res.Err, want)
	}

	var waiting *ArchiveWaiting
	if _, err := fx.svc.FinishArchive(ctx); !errors.As(err, &waiting) || waiting.URL != fx.url("/"+name) {
		t.Fatalf("archive not online: %v", err)
	}
	fx.serve("/"+name, "2020-01-01T00:00:00Z\tsomething else\n")
	if _, err := fx.svc.FinishArchive(ctx); !errors.As(err, &waiting) {
		t.Fatalf("another file of that name: %v", err)
	}
	// One more post meanwhile doesn't start a second archive.
	if ch, err := fx.svc.Post(ctx, "twt 11"); err != nil || len(ch.Files) != 1 {
		t.Fatalf("post while pending: %+v %v", ch, err)
	}

	fx.serve("/"+name, read(t, path))
	ch, err := fx.svc.FinishArchive(ctx)
	if err != nil || ch.Action != "archive" || !slices.Equal(ch.Files, []string{fx.svc.Cfg.Me.FeedFile, path}) {
		t.Fatalf("finish: %+v %v", ch, err)
	}
	f := feed()
	p, _ := f.Meta.Prev()
	if len(f.Twts) != 4 || p.File != name {
		t.Errorf("after archiving: %d twts, prev %+v", len(f.Twts), p)
	}
	if n, _ := fx.svc.PendingArchive(); n != "" {
		t.Errorf("still pending: %s", n)
	}
	if n, _ := fx.svc.LocalEntries(); n != 12 {
		t.Errorf("local entries = %d, want 12", n)
	}
	// The store keeps the archived twts as archived, not as gone.
	all, _ := fx.svc.Store.AllTwts()
	archived := 0
	for _, tw := range all {
		if tw.Archived {
			archived++
		} else if !tw.Present {
			t.Errorf("archived twt %q left behind as gone", tw.Text)
		}
	}
	if len(all) != 12 || archived != 8 {
		t.Errorf("store holds %d twts, %d archived; want 12, 8", len(all), archived)
	}
}

// Turning archiving off drops the archive waiting to be published, also
// while FinishArchive is fetching it: the feed stays whole, publishes don't
// list the file, and turning it on again starts a new archive.
func TestArchiveOffDropsPending(t *testing.T) {
	for _, during := range []bool{false, true} {
		t.Run(fmt.Sprintf("during fetch %v", during), func(t *testing.T) {
			fx := newFixture(t) // archive.max_twts = 10, keep = 3
			ctx := context.Background()
			var body string
			off := func() { fx.svc.Cfg.Archive.Enabled = false }
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if during {
					off()
				}
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			fx.svc.Cfg.Me.URL = srv.URL + "/twtxt.txt"
			for i := range 11 {
				if _, err := fx.svc.Post(ctx, fmt.Sprintf("twt %d", i)); err != nil {
					t.Fatal(err)
				}
			}
			name, path := fx.svc.PendingArchive()
			if name == "" {
				t.Fatal("no pending archive")
			}
			body = read(t, path)
			if !during {
				off()
			}
			if ch, err := fx.svc.FinishArchive(ctx); err != nil || ch.Action != "" {
				t.Fatalf("finish with archiving off: %+v %v", ch, err)
			}
			ff, _ := fx.svc.LoadOwn()
			if f := ff.Parse(); len(f.Twts) != 11 || f.Meta.Get("prev") != "" {
				t.Errorf("feed changed: %d twts, prev %q", len(f.Twts), f.Meta.Get("prev"))
			}
			res := fx.svc.RunHookWith(ctx, `printf '%s' "$TWTXTER_CHANGED_FILES"`, 5*time.Second, Change{Action: "edit", Files: []string{fx.svc.Cfg.Me.FeedFile}})
			if res.Err != nil || res.Output != fx.svc.Cfg.Me.FeedFile {
				t.Errorf("TWTXTER_CHANGED_FILES = %q (%v)", res.Output, res.Err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("archive file removed: %v", err)
			}

			fx.svc.Cfg.Archive.Enabled = true
			if n, _ := fx.svc.PendingArchive(); n != "" {
				t.Errorf("%s is pending again", n)
			}
			if _, err := fx.svc.Post(ctx, "twt 11"); err != nil {
				t.Fatal(err)
			}
			if n, _ := fx.svc.PendingArchive(); n == "" || n == name {
				t.Errorf("new archive = %q, the dropped one was %q", n, name)
			}
		})
	}
}

// Importing a feed follows its archive chain within its folder.
func TestFetchArchives(t *testing.T) {
	fx := newFixture(t)
	day := func(d int) string { return twtxt.FormatTimestamp(time.Date(2024, 1, d, 0, 0, 0, 0, time.UTC)) }
	fx.serve("/feeds/archive/twtxt-1.txt", day(1)+"\toldest\n")
	fx.serve("/feeds/archive/twtxt-2.txt", "# prev = h1 twtxt-1.txt\n\n"+day(2)+"\tolder\n"+day(3)+"\told\n")
	main := twtxt.ParseBytes([]byte("# prev = h2 archive/twtxt-2.txt\n\n" + day(4) + "\tnew\n"))
	f := fetch.New(5*time.Second, 1<<20)

	arcs, err := FetchArchives(context.Background(), f, fx.url("/feeds/twtxt.txt"), main, "test", 10)
	if err != nil || len(arcs) != 2 || arcs[0].Name != "archive/twtxt-2.txt" || arcs[1].Name != "archive/twtxt-1.txt" || arcs[0].Twts != 2 {
		t.Fatalf("archives %+v, err %v", arcs, err)
	}

	// Stored where they were, they count for the safety check.
	fx.writeFeed(1)
	b, _ := os.ReadFile(fx.svc.Cfg.Me.FeedFile)
	os.WriteFile(fx.svc.Cfg.Me.FeedFile, append([]byte("# prev = h2 archive/twtxt-2.txt\n"), b...), 0o644)
	for _, a := range arcs {
		p := filepath.Join(fx.dir, filepath.FromSlash(a.Name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, a.Body, 0o644)
	}
	if n, _ := fx.svc.LocalEntries(); n != 4 {
		t.Errorf("local entries = %d, want 4", n)
	}

	// A missing link stops the chain, saying where.
	fx.serve("/feeds/archive/twtxt-2.txt", "# prev = h1 gone.txt\n\n"+day(2)+"\tolder\n")
	arcs, err = FetchArchives(context.Background(), f, fx.url("/feeds/twtxt.txt"), main, "test", 10)
	if len(arcs) != 1 || err == nil || !strings.Contains(err.Error(), "archive/gone.txt") {
		t.Errorf("broken chain: %+v, %v", arcs, err)
	}
	// Archives outside the feed's folder, or on another server, aren't ours
	// to copy.
	for _, prev := range []string{"h ../elsewhere.txt", "h https://other.example/twtxt-1.txt"} {
		other := twtxt.ParseBytes([]byte("# prev = " + prev + "\n\n" + day(4) + "\tnew\n"))
		if arcs, err := FetchArchives(context.Background(), f, fx.url("/feeds/twtxt.txt"), other, "test", 10); len(arcs) != 0 || err != nil {
			t.Errorf("prev %q: %+v, %v", prev, arcs, err)
		}
	}
}
