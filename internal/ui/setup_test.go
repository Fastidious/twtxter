package ui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
)

// feedServer serves body at /twtxt.txt with the given status, counting
// requests.
type feedServer struct {
	*httptest.Server
	status atomic.Int32
	body   atomic.Value
	hits   atomic.Int32
}

func newFeedServer(t *testing.T, status int, body string) *feedServer {
	s := &feedServer{}
	s.status.Store(int32(status))
	s.body.Store(body)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		w.WriteHeader(int(s.status.Load()))
		fmt.Fprint(w, s.body.Load().(string))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *feedServer) feedURL() string { return s.URL + "/twtxt.txt" }

// drive delivers cmd's messages to m, as the runtime would, until nothing
// is left or m quits. It reports whether m quit.
func drive(m *setupModel, cmd tea.Cmd) (quit bool) {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case nil, setupTickMsg:
		return false
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		for _, c := range msg {
			if drive(m, c) {
				quit = true
			}
		}
		return quit
	default:
		_, next := m.Update(msg)
		return drive(m, next)
	}
}

func press(m *setupModel, key string) bool {
	var msg tea.KeyPressMsg
	switch key {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "ctrl+s":
		msg = tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	case "ctrl+n":
		msg = tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}
	default:
		msg = tea.KeyPressMsg{Code: []rune(key)[0], Text: key}
	}
	_, cmd := m.Update(msg)
	return drive(m, cmd)
}

type setupFixture struct {
	t     *testing.T
	m     *setupModel
	paths config.Paths
	file  string
}

func newSetupFixture(t *testing.T) *setupFixture {
	return newSetupFixtureWith(t, nil)
}

// newSetupFixtureWith sets up with the twtxt client's configuration.
func newSetupFixtureWith(t *testing.T, other *core.OtherClient) *setupFixture {
	dir := t.TempDir()
	paths := config.Paths{ConfigFile: filepath.Join(dir, "config", "config.toml")}
	m := newSetup(paths, "test", nil, other)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return &setupFixture{t: t, m: m, paths: paths, file: filepath.Join(dir, "feed", "twtxt.txt")}
}

// where fills in step 1 and continues.
func (f *setupFixture) where(feedURL string) {
	f.m.where.fields[0].input.SetValue(feedURL)
	f.m.where.fields[1].input.SetValue(f.file)
	if press(f.m, "ctrl+s") {
		f.t.Fatalf("the first form quits the setup: %s", f.screen())
	}
}

// screen is the text on screen, without the box around it, as one line.
func (f *setupFixture) screen() string {
	text := strings.NewReplacer("│", " ", "─", " ", "╭", " ", "╮", " ", "╰", " ", "╯", " ").Replace(ansi.Strip(f.m.render()))
	return strings.Join(strings.Fields(text), " ")
}

func (f *setupFixture) feedFile() string {
	b, err := os.ReadFile(f.file)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

const existingFeed = "# nick = alice\n# url = %s\n# follow = bob https://bob.example/twtxt.txt\n\n2026-01-01T00:00:00Z\thello\n2026-01-02T00:00:00Z\tworld\n"

// An existing published feed is imported over any scheme, and step 2 takes
// the nick from it.
func TestSetupImportsPublishedFeed(t *testing.T) {
	f := newSetupFixture(t)
	srv := newFeedServer(t, 200, "")
	body := fmt.Sprintf(existingFeed, srv.feedURL())
	srv.body.Store(body)

	f.where(srv.feedURL())
	if f.m.step != stepYou {
		t.Fatalf("step %d after finding the feed; screen: %s", f.m.step, f.screen())
	}
	if got := f.m.you.fields[0].value(); got != "alice" {
		t.Errorf("nick = %q, want the feed's", got)
	}
	if s := f.screen(); !strings.Contains(s, "Found your feed at") || !strings.Contains(s, "2 twts, 1 follow") || strings.Contains(s, "gives its URL") {
		t.Errorf("step 2 screen: %s", s)
	}
	f.m.you.fields[1].input.SetValue(`'cd "$TWTXTER_FEED_DIR" && true'`)
	if press(f.m, "ctrl+s") || !strings.Contains(f.m.you.err, "Remove the '") || f.m.result != nil {
		t.Errorf("a publish command in quotes: %q", f.m.you.err)
	}
	f.m.you.fields[1].input.SetValue("")
	if !press(f.m, "ctrl+s") {
		t.Fatalf("not done: %s", f.m.you.err)
	}
	if got := f.feedFile(); got != body {
		t.Errorf("feed file = %q, want the published feed", got)
	}
	if f.m.result == nil || f.m.result.Me.Nick != "alice" || f.m.result.Me.URL != srv.feedURL() || f.m.result.Me.FeedFile != f.file {
		t.Errorf("config: %+v", f.m.result)
	}
	if len(f.m.notes) != 1 || f.m.notes[0] != "Imported your published feed: 2 twts, 1 follow" {
		t.Errorf("notes: %q", f.m.notes)
	}
}

// A feed that names another URL says so: its twt hashes use that one.
func TestSetupNotesOtherFeedURL(t *testing.T) {
	f := newSetupFixture(t)
	srv := newFeedServer(t, 200, fmt.Sprintf(existingFeed, "https://old.example/twtxt.txt"))
	f.where(srv.feedURL())
	if s := f.screen(); !strings.Contains(s, "Your feed gives its URL as https://old.example/twtxt.txt") {
		t.Errorf("no URL note: %s", s)
	}
}

// Nothing published there: a new feed is one key away.
func TestSetupNewFeedWhenNothingPublished(t *testing.T) {
	f := newSetupFixture(t)
	srv := newFeedServer(t, 404, "")
	f.where(srv.feedURL())
	if f.m.step != stepProblem || !strings.Contains(f.screen(), "Nothing is published at") {
		t.Fatalf("step %d: %s", f.m.step, f.screen())
	}
	press(f.m, "enter")
	if f.m.step != stepYou || !strings.Contains(f.screen(), "Starting a new feed in") {
		t.Fatalf("step %d: %s", f.m.step, f.screen())
	}
	f.m.you.fields[0].input.SetValue("dana")
	if !press(f.m, "ctrl+s") {
		t.Fatalf("not done: %s", f.m.you.err)
	}
	if got := f.feedFile(); !strings.Contains(got, "# nick = dana\n") || !strings.Contains(got, "# url = "+srv.feedURL()+"\n") {
		t.Errorf("new feed file: %q", got)
	}
}

// When the URL can't be read, a feed may be there: enter tries again, and
// only ctrl+n starts a new one.
func TestSetupUnreachableNeedsExplicitNewFeed(t *testing.T) {
	f := newSetupFixture(t)
	srv := newFeedServer(t, 503, "")
	f.where(srv.feedURL())
	if f.m.step != stepProblem || !strings.Contains(f.screen(), "Couldn't fetch") || !strings.Contains(f.screen(), "ctrl+n") {
		t.Fatalf("step %d: %s", f.m.step, f.screen())
	}
	press(f.m, "enter")
	if f.m.step != stepProblem || srv.hits.Load() != 2 {
		t.Fatalf("enter didn't retry: step %d, %d requests", f.m.step, srv.hits.Load())
	}
	if _, err := os.Stat(f.file); !os.IsNotExist(err) {
		t.Fatalf("a feed file was written: %v", err)
	}

	// It comes back on the next try.
	srv.status.Store(200)
	srv.body.Store(fmt.Sprintf(existingFeed, srv.feedURL()))
	press(f.m, "enter")
	if f.m.step != stepYou || f.m.src != srcPublished {
		t.Fatalf("retry didn't find the feed: step %d", f.m.step)
	}

	// esc goes back; ctrl+n starts afresh from the problem screen.
	press(f.m, "esc")
	srv.status.Store(500)
	press(f.m, "ctrl+s")
	press(f.m, "ctrl+n")
	if f.m.step != stepYou || f.m.src != srcNew {
		t.Fatalf("ctrl+n: step %d, source %d", f.m.step, f.m.src)
	}
}

// An existing local file is used as is, whatever is published: that's only
// looked at to tell whether the feed is on a pod.
func TestSetupUsesLocalFile(t *testing.T) {
	f := newSetupFixture(t)
	srv := newFeedServer(t, 200, "")
	local := "# nick = carol\n\n2026-01-01T00:00:00Z\tmine\n"
	os.MkdirAll(filepath.Dir(f.file), 0o755)
	os.WriteFile(f.file, []byte(local), 0o644)

	f.where(srv.feedURL())
	if f.m.step != stepYou || f.m.you.fields[0].value() != "carol" || !strings.Contains(f.screen(), "Using") {
		t.Fatalf("step %d: %s", f.m.step, f.screen())
	}
	if !press(f.m, "ctrl+s") {
		t.Fatal(f.m.you.err)
	}
	if srv.hits.Load() != 1 || f.feedFile() != local {
		t.Errorf("%d requests; feed file %q", srv.hits.Load(), f.feedFile())
	}
	if len(f.m.notes) != 1 || !strings.HasPrefix(f.m.notes[0], "Using your feed at ") {
		t.Errorf("notes: %q", f.m.notes)
	}
}

// A configured feed file that went missing is fetched back.
func TestRecoverMissingFeedFile(t *testing.T) {
	srv := newFeedServer(t, 200, "")
	body := fmt.Sprintf(existingFeed, srv.feedURL())
	srv.body.Store(body)
	cfg := config.Default()
	cfg.Me = config.Me{Nick: "alice", URL: srv.feedURL(), FeedFile: filepath.Join(t.TempDir(), "twtxt.txt")}

	m := newSetup(config.Paths{}, "test", cfg, nil)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	drive(m, m.Init())
	if m.step != stepRestore {
		t.Fatalf("step %d", m.step)
	}
	if !press(m, "enter") {
		t.Fatal("not done")
	}
	if b, _ := os.ReadFile(cfg.Me.FeedFile); string(b) != body {
		t.Errorf("restored %q", b)
	}
	if m.result != cfg || len(m.notes) != 1 || !strings.HasPrefix(m.notes[0], "Restored your feed from") {
		t.Errorf("result %v, notes %q", m.result, m.notes)
	}

	// Nothing published either: a new feed, with the configured identity.
	srv.status.Store(404)
	os.Remove(cfg.Me.FeedFile)
	m = newSetup(config.Paths{}, "test", cfg, nil)
	drive(m, m.Init())
	if m.step != stepProblem {
		t.Fatalf("step %d", m.step)
	}
	press(m, "enter")
	if b, _ := os.ReadFile(cfg.Me.FeedFile); !strings.Contains(string(b), "# nick = alice\n") {
		t.Errorf("new feed %q", b)
	}

	// Giving up leaves no file behind.
	os.Remove(cfg.Me.FeedFile)
	m = newSetup(config.Paths{}, "test", cfg, nil)
	drive(m, m.Init())
	if !press(m, "esc") || m.result != nil {
		t.Fatal("esc didn't give up")
	}
	if _, err := os.Stat(cfg.Me.FeedFile); !os.IsNotExist(err) {
		t.Errorf("feed file written: %v", err)
	}
}

// A publish held back by the safety check asks before going ahead.
func TestPublishAnyway(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	h.app.hooksRunning++
	h.app.onHook(core.HookResult{Change: core.Change{Action: "post", Summary: "posted"}, Err: &core.ShrinkError{Was: 120, Now: 3}})
	c, ok := h.app.overlays[len(h.app.overlays)-1].(*confirmOverlay)
	if !ok || c.title != "Publish anyway?" || c.yesSel {
		t.Fatalf("overlay %+v", h.app.overlays[len(h.app.overlays)-1])
	}
	if !strings.Contains(c.text, "Posted locally, but not published") || !strings.Contains(c.text, "120") {
		t.Errorf("text: %q", c.text)
	}
	if h.app.lastChange == nil || h.app.lastChange.Confirmed {
		t.Errorf("retry would skip the check: %+v", h.app.lastChange)
	}
	var got *core.HookResult
	var run func(tea.Cmd)
	run = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				run(c)
			}
		case hookMsg:
			r := core.HookResult(msg)
			got = &r
		}
	}
	run(c.run())
	if got == nil || !got.Change.Confirmed {
		t.Fatalf("publish anyway ran %+v", got)
	}
}

// Importing a feed brings its archives along, where its "prev" chain names
// them, keeping files already there.
func TestSetupImportsArchives(t *testing.T) {
	f := newSetupFixture(t)
	files := map[string]string{
		"/twtxt.txt":           "# nick = alice\n# prev = h2 archive/twtxt-2.txt\n\n2026-01-03T00:00:00Z\tnew\n",
		"/archive/twtxt-2.txt": "# prev = h1 twtxt-1.txt\n\n2025-01-02T00:00:00Z\tolder\n2025-01-03T00:00:00Z\told\n",
		"/archive/twtxt-1.txt": "2024-01-01T00:00:00Z\toldest\n",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, b)
	}))
	t.Cleanup(srv.Close)
	dir := filepath.Dir(f.file)
	os.MkdirAll(filepath.Join(dir, "archive"), 0o755)
	os.WriteFile(filepath.Join(dir, "archive", "twtxt-1.txt"), []byte("2024-01-01T00:00:00Z\tmine\n"), 0o644)

	f.where(srv.URL + "/twtxt.txt")
	const summary = "1 twt, 0 follows, and 2 archives with 3 older twts"
	if s := f.screen(); !strings.Contains(s, summary) {
		t.Errorf("step 2: %s", s)
	}
	if !press(f.m, "ctrl+s") {
		t.Fatal(f.m.you.err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "archive", "twtxt-2.txt")); string(b) != files["/archive/twtxt-2.txt"] {
		t.Errorf("archive not imported: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "archive", "twtxt-1.txt")); string(b) != "2024-01-01T00:00:00Z\tmine\n" {
		t.Errorf("local archive replaced: %q", b)
	}
	if len(f.m.notes) != 1 || f.m.notes[0] != "Imported your published feed: "+summary {
		t.Errorf("notes: %q", f.m.notes)
	}

	// A chain that breaks says so, and imports what it could.
	f = newSetupFixture(t)
	delete(files, "/archive/twtxt-1.txt")
	f.where(srv.URL + "/twtxt.txt")
	if s := f.screen(); !strings.Contains(s, "1 archive with 2 older twts") || !strings.Contains(s, "archive/twtxt-1.txt") || !strings.Contains(s, "stay on your server") {
		t.Errorf("broken chain: %s", s)
	}
}

// An archive waiting to be published is mentioned once a session; a
// finished one is published like any change.
func TestArchiveWaiting(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	w := &core.ArchiveWaiting{Name: "twtxt-2026-12-02.txt", URL: "https://me.example/twtxt-2026-12-02.txt", Err: fmt.Errorf("HTTP 404")}
	n := len(h.app.toasts)
	h.app.onFinishArchive(finishArchiveMsg{err: w})
	h.app.onFinishArchive(finishArchiveMsg{err: w})
	if len(h.app.toasts) != n+1 || !strings.Contains(h.app.toasts[n].text, "twtxt-2026-12-02.txt is online") {
		t.Fatalf("toasts: %+v", h.app.toasts[n:])
	}
	if got := h.app.toasts[n].text; !strings.Contains(got, "Publishing settings… (ctrl+p/:)") {
		t.Errorf("toast doesn't say where to turn archiving off: %q", got)
	}
	running := h.app.hooksRunning
	if cmd := h.app.onFinishArchive(finishArchiveMsg{ch: core.Change{Action: "archive", Summary: "archived 8 old twts into x.txt"}}); cmd == nil || h.app.hooksRunning != running+1 {
		t.Errorf("finished archive not published")
	}
}

// twtxtClient is the twtxt client's configuration for a feed at feedURL,
// with its feed file in dir. It follows that feed too, as people do to
// see their own twts, with https for http.
func twtxtClient(t *testing.T, feedURL, dir string) *core.OtherClient {
	t.Helper()
	cfg := fmt.Sprintf(`[twtxt]
nick = buckket
twtfile = %s
twturl = %s
post_tweet_hook = "scp {twtfile} me@host:www/twtxt.txt"

[following]
bob = https://bob.example/twtxt.txt
carol = https://carol.example/twtxt.txt
dave = https://dave.example/twtxt.txt
buckket = %s
`, filepath.Join(dir, "twtxt.txt"), feedURL, strings.Replace(feedURL, "http://", "https://", 1))
	return core.ParseTwtxtConfig(filepath.Join(dir, "config"), []byte(cfg))
}

// With the twtxt client's configuration around, setup takes its URL and
// publish command, and offers the feeds it follows that the feed lacks.
func TestSetupFromTwtxtClient(t *testing.T) {
	srv := newFeedServer(t, 200, "")
	srv.body.Store(fmt.Sprintf(existingFeed, srv.feedURL())) // follows bob
	f := newSetupFixtureWith(t, twtxtClient(t, srv.feedURL(), t.TempDir()))
	if got := f.m.where.fields[0].value(); got != srv.feedURL() {
		t.Fatalf("URL field %q", got)
	}
	if s := f.screen(); !strings.Contains(s, "Found the twtxt client's configuration") || !strings.Contains(s, "bring its 4 follows along") {
		t.Errorf("step 1: %s", s)
	}
	f.m.where.fields[1].input.SetValue(f.file)
	press(f.m, "ctrl+s")
	if f.m.step != stepFollows {
		t.Fatalf("step %d: %s", f.m.step, f.screen())
	}
	// Not your own feed, however the twtxt client wrote it down.
	if s := f.screen(); !strings.Contains(s, "follows 2 feeds your feed doesn't list: carol (carol.example), dave (dave.example).") || !strings.Contains(s, "become public") {
		t.Errorf("follows: %s", s)
	}
	press(f.m, "enter")
	if f.m.step != stepYou || f.m.you.fields[0].value() != "alice" || f.m.you.fields[1].value() != `scp "$TWTXTER_FEED_FILE" me@host:www/twtxt.txt` {
		t.Fatalf("step 2: %q %q", f.m.you.fields[0].value(), f.m.you.fields[1].value())
	}
	if s := f.screen(); !strings.Contains(s, "+ the 2 feeds the twtxt client follows") {
		t.Errorf("step 2: %s", s)
	}
	if !press(f.m, "ctrl+s") {
		t.Fatal(f.m.you.err)
	}
	feed := f.feedFile()
	for _, want := range []string{"# follow = bob https://bob.example/twtxt.txt", "# follow = carol https://carol.example/twtxt.txt", "# follow = dave https://dave.example/twtxt.txt", "2026-01-02T00:00:00Z\tworld"} {
		if !strings.Contains(feed, want) {
			t.Errorf("feed lacks %q:\n%s", want, feed)
		}
	}
	if len(f.m.notes) != 1 || !strings.Contains(f.m.notes[0], "followed the 2 feeds the twtxt client follows") {
		t.Errorf("notes: %q", f.m.notes)
	}
	if f.m.result.Publish.Hook != `scp "$TWTXTER_FEED_FILE" me@host:www/twtxt.txt` {
		t.Errorf("hook %q", f.m.result.Publish.Hook)
	}
}

// When the published feed can't be fetched, the twtxt client's feed file
// can be copied instead; declining its follows leaves the copy as it was.
func TestSetupCopiesTwtxtFeed(t *testing.T) {
	srv := newFeedServer(t, 503, "")
	dir := t.TempDir()
	const local = "2025-06-01T00:00:00Z\tfrom twtxt\n"
	os.WriteFile(filepath.Join(dir, "twtxt.txt"), []byte(local), 0o644)
	f := newSetupFixtureWith(t, twtxtClient(t, srv.feedURL(), dir))
	f.where(srv.feedURL())
	if s := f.screen(); f.m.step != stepProblem || !strings.Contains(s, "twtxt.txt: 1 twt, 0 follows. twtxter can start from a copy of it instead") || !strings.Contains(s, "c copy it · enter try again") {
		t.Fatalf("problem: %s", s)
	}
	press(f.m, "c")
	if f.m.step != stepFollows || len(f.m.offer) != 3 {
		t.Fatalf("step %d, offer %d", f.m.step, len(f.m.offer))
	}
	press(f.m, "n")
	if s := f.screen(); !strings.Contains(s, "✓ Copied") || f.m.you.fields[0].value() != "buckket" || !strings.Contains(s, "From the twtxt client's configuration") {
		t.Errorf("step 2 (nick %q): %s", f.m.you.fields[0].value(), s)
	}
	if !press(f.m, "ctrl+s") {
		t.Fatal(f.m.you.err)
	}
	if got := f.feedFile(); got != local {
		t.Errorf("feed %q", got)
	}
	if len(f.m.notes) != 1 || !strings.HasPrefix(f.m.notes[0], "Copied your feed from") {
		t.Errorf("notes: %q", f.m.notes)
	}
}

// The palette's "Import follows…" reads a list, and follows what's new in
// one change after asking.
func TestImportFollows(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	p := filepath.Join(home, ".config", "twtxt", "config")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("[following]\nnew1 = https://new1.example/twtxt.txt\nnew2 = https://new2.example/twtxt.txt\n"), 0o644)

	h.app.importFollows()
	pr, ok := h.app.overlays[len(h.app.overlays)-1].(*promptOverlay)
	if !ok || pr.input.Value() != "~/.config/twtxt/config" {
		t.Fatalf("prompt: %+v", h.app.overlays)
	}
	h.app.overlays = nil
	for _, msg := range runCmd(pr.done(pr.input.Value())) {
		h.app.Update(msg)
	}
	c, ok := h.app.overlays[len(h.app.overlays)-1].(*confirmOverlay)
	if !ok || c.title != "Follow 2 feeds?" || !strings.Contains(c.text, "new1 (new1.example), new2 (new2.example)") {
		t.Fatalf("confirm: %+v", h.app.overlays)
	}
	msgs := runCmd(c.run())
	if cm, ok := msgs[0].(changeMsg); !ok || cm.err != nil || cm.ch.Summary != "followed 2 feeds" {
		t.Fatalf("change: %+v", msgs)
	}
	if b, _ := os.ReadFile(h.app.cfg.Me.FeedFile); !strings.Contains(string(b), "# follow = new2 https://new2.example/twtxt.txt") {
		t.Errorf("feed:\n%s", b)
	}

	n := len(h.app.toasts)
	for _, msg := range runCmd(pr.done(p)) {
		h.app.Update(msg)
	}
	if len(h.app.toasts) != n+1 || !strings.Contains(h.app.toasts[n].text, "You follow all 2 feeds") {
		t.Errorf("toasts: %+v", h.app.toasts[n:])
	}
}

// The setup forms fit a short terminal too (see form.view).
func TestSetupFormsFitShortTerminals(t *testing.T) {
	m := newSetup(config.Paths{ConfigFile: "/tmp/config.toml", DataDir: "/tmp"}, "test", nil, nil)
	m.step = stepWhere
	full := lipgloss.Height(m.render())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: full - 3})
	for _, want := range []string{"Your feed's public URL", "Local feed file"} {
		v := ansi.Strip(m.render())
		if got := lipgloss.Height(v); got != m.h {
			t.Errorf("%d rows on a terminal of %d", got, m.h)
		}
		if !strings.Contains(v, "▌ "+want) || !strings.Contains(v, "enter continue") {
			t.Errorf("no focused %q, or no keys, in\n%s", want, v)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	}
}
