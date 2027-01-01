package ui

import (
	"context"
	"fmt"
	"image"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/fixtures"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/twtxt"
)

type harness struct {
	t   *testing.T
	app *App
	fx  *fixtures.Server
	svc *core.Service

	// loads are the image-load commands updates requested; settle runs
	// them. The harness drops every other command Update returns.
	loads []tea.Cmd
}

func newHarness(t *testing.T, proto media.Protocol) *harness {
	t.Helper()
	fx := fixtures.NewVirtual("https://me.example/twtxt.txt", time.Now())
	srv := httptest.NewServer(fx.Handler())
	t.Cleanup(srv.Close)
	// Route every fixture host (prologic.example, …) to the test server.
	orig := http.DefaultTransport
	addr := srv.Listener.Addr().String()
	var d net.Dialer
	http.DefaultTransport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}}
	t.Cleanup(func() { http.DefaultTransport = orig })

	dir := t.TempDir()
	feed := filepath.Join(dir, "twtxt.txt")
	if err := os.WriteFile(feed, fx.OwnFeed("me"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Me = config.Me{Nick: "me", URL: fx.MeURL, FeedFile: feed}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := core.New(cfg, st, "test")
	ch := make(chan core.SyncEvent, 64)
	go svc.Sync(context.Background(), false, ch)
	for range ch {
	}
	// Second pass picks up peek feeds discovered in the first.
	ch = make(chan core.SyncEvent, 64)
	go svc.Sync(context.Background(), false, ch)
	for range ch {
	}
	paths := config.Paths{ConfigFile: filepath.Join(dir, "config.toml"), ThemesDir: dir, DictDir: dir, DataDir: dir, CacheDir: dir}
	caps := media.Caps{Inline: proto, Overlay: proto, CellW: 8, CellH: 16, Term: "test"}
	app := New(Options{Service: svc, Config: cfg, Paths: paths, Caps: caps, Version: "test"})
	h := &harness{t: t, app: app, fx: fx, svc: svc}
	app.imageLoads = func(c tea.Cmd) { h.loads = append(h.loads, c) }
	ix, err := svc.BuildIndex()
	if err != nil {
		t.Fatal(err)
	}
	app.Update(indexMsg{ix: ix})
	return h
}

func (h *harness) size(w, ht int) {
	h.app.Update(tea.WindowSizeMsg{Width: w, Height: ht})
}

func (h *harness) key(keys ...string) {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "up":
			msg = tea.KeyPressMsg{Code: tea.KeyUp}
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		case "right":
			msg = tea.KeyPressMsg{Code: tea.KeyRight}
		case "left":
			msg = tea.KeyPressMsg{Code: tea.KeyLeft}
		case "ctrl+p":
			msg = tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
		case "ctrl+b":
			msg = tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}
		case "home":
			msg = tea.KeyPressMsg{Code: tea.KeyHome}
		case "end":
			msg = tea.KeyPressMsg{Code: tea.KeyEnd}
		case "pgup":
			msg = tea.KeyPressMsg{Code: tea.KeyPgUp}
		case "pgdown":
			msg = tea.KeyPressMsg{Code: tea.KeyPgDown}
		default:
			r := []rune(k)[0]
			msg = tea.KeyPressMsg{Code: r, Text: k}
		}
		h.app.Update(msg)
	}
}

// settle loads the images the screen wants, as the runtime would: it runs
// the requested loads and delivers their results, until no more are
// requested.
func (h *harness) settle() {
	h.t.Helper()
	for i := 0; ; i++ {
		if i > 50 {
			h.t.Fatal("image loads never settled")
		}
		// Render, then ask for images as the runtime's next update would:
		// ensureMedia works from what the last frame showed.
		_ = h.app.View()
		h.app.mediaCmd(h.app.ensureMedia())
		if len(h.loads) == 0 {
			return
		}
		loads := h.loads
		h.loads = nil
		for _, c := range loads {
			for _, msg := range runCmd(c) {
				h.app.Update(msg)
			}
		}
	}
}

// runCmd runs cmd and every command it batches, returning their messages.
// Only for commands known not to block, such as image loads.
func runCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range b {
			out = append(out, runCmd(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

// screen returns the screen once its images have loaded.
func (h *harness) screen() string {
	h.settle()
	return ansi.Strip(h.app.View().Content)
}

func (h *harness) dump(name string) string {
	s := h.screen()
	if dir := os.Getenv("TWTXTER_SNAPSHOTS"); dir != "" {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, name+".txt"), []byte(s), 0o644)
		os.WriteFile(filepath.Join(dir, name+".ansi"), []byte(h.app.View().Content), 0o644)
	}
	return s
}

func TestScreens(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	for _, sz := range [][2]int{{160, 48}, {120, 40}, {80, 30}} {
		h.size(sz[0], sz[1])
		s := h.dump("timeline-" + itoa(sz[0]))
		lines := strings.Split(s, "\n")
		if len(lines) != sz[1] {
			t.Errorf("%dx%d: got %d lines", sz[0], sz[1], len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w > sz[0] {
				t.Errorf("%dx%d: line %d is %d wide: %q", sz[0], sz[1], i, w, l)
				break
			}
		}
		if !strings.Contains(s, "Timeline") {
			t.Errorf("%dx%d: no timeline title", sz[0], sz[1])
		}
	}
	h.size(160, 48)
	// Navigate to prologic's root twt and open the deep thread.
	for i := 0; i < 40; i++ {
		if tw := h.app.selectedTwt(); tw != nil && strings.Contains(tw.Text, "Anyone tried") && tw.Subject == "" {
			break
		}
		h.key("down")
	}
	h.key("enter")
	s := h.dump("thread-tree")
	if !strings.Contains(s, "deeper") {
		t.Errorf("expected depth cap row in thread:\n%s", s)
	}
	h.key("t")
	h.dump("thread-flat")
	h.key("t")
	// zoom into the deeper branch
	for i := 0; i < 12; i++ {
		if r := h.app.thread.selected(); r != nil && r.kind == rowDeeper {
			break
		}
		h.key("down")
	}
	h.key("enter")
	s = h.dump("thread-zoomed")
	if !strings.Contains(s, "zoomed") {
		t.Errorf("expected breadcrumbs:\n%s", s)
	}
	h.key("esc", "esc")
	h.key("2")
	s = h.dump("mentions")
	if !strings.Contains(s, "stranger") || !strings.Contains(s, "bender") {
		t.Errorf("mentions missing entries:\n%s", s)
	}
	h.key("6")
	s = h.dump("feeds")
	if !strings.Contains(s, "moved permanently") || !strings.Contains(s, "404") {
		t.Errorf("feeds health missing:\n%s", s)
	}
	h.key("5")
	h.dump("discover")
	h.key("7")
	h.dump("me")
	h.key("1", "g")
	h.dump("grouped")
	h.key("g", "n")
	h.dump("composer")
	h.key("esc", "ctrl+p")
	h.dump("palette")
	h.key("esc", "?")
	h.dump("help")
}

func itoa(n int) string {
	return strings.TrimSpace(strings.Replace(time.Duration(n).String(), "ns", "", 1))
}

// A reply's box hides the subject but shows the mention of whom it
// answers, so the reply can read on from it.
func TestReplyComposerHidesAddressing(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	// Find prologic's root twt and reply to it.
	var root *store.Twt
	for _, tw := range h.app.ix.Timeline() {
		if strings.Contains(tw.Text, "Anyone tried") && tw.Subject == "" {
			root = tw
		}
	}
	if root == nil {
		t.Fatal("root twt not found")
	}
	h.app.openReply(root, false)
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	if c.ta.Value() != "@prologic" {
		t.Fatalf("reply box should start with the mention, got %q", c.ta.Value())
	}
	if strings.Contains(ansi.Strip(h.app.View().Content), "(#"+root.Hash) {
		t.Errorf("subject hash visible in the composer")
	}
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if h.app.overlays[len(h.app.overlays)-1] != c {
		t.Fatalf("a reply that is only the mention was sent")
	}
	if got := c.draftText(h.app); got != "" {
		t.Errorf("a reply that is only the mention keeps the draft %q", got)
	}
	for _, r := range " Great news @prol" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if len(c.sugg) == 0 {
		t.Fatalf("no @-suggestions for @prol")
	}
	h.app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if got := c.ta.Value(); got != "@prologic Great news @prologic " {
		t.Errorf("autocomplete inserted %q, want a short @nick", got)
	}
	h.dump("reply-composer")
	final := c.finalText(h.app)
	want := "(#" + root.Hash + ") @<prologic " + root.FeedURL + "> Great news @<prologic " + root.FeedURL + ">"
	if final != want {
		t.Errorf("final text\n got %q\nwant %q", final, want)
	}
	h.key("esc")

	// The reply reads on from the mention, and its preview keeps it.
	h.app.openReply(root, false)
	c = h.app.overlays[len(h.app.overlays)-1].(*composer)
	for _, r := range ", that looks great!" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	final = c.finalText(h.app)
	if want := "(#" + root.Hash + ") @<prologic " + root.FeedURL + ">, that looks great!"; final != want {
		t.Errorf("final text\n got %q\nwant %q", final, want)
	}
	sent := &store.Twt{ID: -103, Hash: "previewtest3", Subject: root.Hash, Text: final, FeedURL: h.app.cfg.Me.URL}
	if got, want := h.app.snippet(sent), "@prologic, that looks great!"; got != want {
		t.Errorf("preview of the reply = %q, want %q", got, want)
	}
	h.key("esc")

	// Deleting the mention leaves a reply that mentions nobody.
	h.app.openReply(root, false)
	c = h.app.overlays[len(h.app.overlays)-1].(*composer)
	c.ta.SetValue("Just a thought")
	if want := "(#" + root.Hash + ") Just a thought"; c.finalText(h.app) != want {
		t.Errorf("final text\n got %q\nwant %q", c.finalText(h.app), want)
	}
	h.key("esc")

	// Editing an own reply hides its subject and shows its mentions short.
	var mine *store.Twt
	for _, tw := range h.app.ix.All {
		if tw.FeedKind == store.KindOwn && tw.Subject != "" {
			mine = tw
		}
	}
	if mine == nil {
		t.Fatal("own reply not found")
	}
	subject, body := twtxt.SplitEdit(mine.Text)
	h.app.openComposer(composeEdit, mine, strings.ReplaceAll(body, "\u2028", "\n"), subject)
	c = h.app.overlays[len(h.app.overlays)-1].(*composer)
	if strings.Contains(c.ta.Value(), "(#") || strings.Contains(c.ta.Value(), "@<") {
		t.Errorf("edit box shows the subject or a long mention: %q", c.ta.Value())
	}
	if got := c.finalText(h.app); got != mine.Text {
		t.Errorf("unchanged edit must round-trip\n got %q\nwant %q", got, mine.Text)
	}
}

// "r" on a reply starts the box with a quote of it, which the sent twt
// carries on its own line; "R" and the conversation's first twt get none.
func TestReplyQuotesTheTwt(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	var reply *store.Twt
	for i := 0; i < 60 && reply == nil; i++ {
		if tw := h.app.selectedTwt(); tw != nil && !h.app.ix.IsOwn(tw) && h.app.ix.RootOf(tw) != tw.Hash &&
			len(twtxt.QuoteLines(tw.Text, 2, 120)) > 0 {
			reply = tw
			break
		}
		h.key("down")
	}
	if reply == nil {
		t.Fatal("no reply in the timeline")
	}
	h.app.do(ActReply)
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	quote := core.ReplyQuote(h.app.ix, reply)
	_, mention := twtxt.SplitEdit(core.ReplyText(h.app.ix, reply, false))
	mention = c.shortenMentions(strings.TrimRight(mention, " "))
	if !strings.HasPrefix(quote, "> ") || !strings.HasPrefix(mention, "@") || c.ta.Value() != mention+"\n"+c.shortenMentions(quote) {
		t.Fatalf("reply box = %q, want the mention %q and the quote %q", c.ta.Value(), mention, quote)
	}
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if h.app.overlays[len(h.app.overlays)-1] != c {
		t.Fatalf("a reply that is only the quote was sent")
	}
	for _, r := range "Agreed" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.dump("reply-quote")
	final := c.finalText(h.app)
	prefix := strings.TrimRight(core.ReplyText(h.app.ix, reply, false), " ")
	if !strings.HasSuffix(prefix, ">") {
		t.Fatalf("reply prefix %q doesn't end with a mention", prefix)
	}
	want := prefix + ", re:\u2028" + strings.ReplaceAll(strings.TrimSuffix(quote, "\n\n"), "\n", "\u2028") + "\u2028\u2028Agreed"
	if final != want {
		t.Errorf("final text\n got %q\nwant %q", final, want)
	}
	// Previews show the reply's own words, not the quote or the intro.
	sent := &store.Twt{ID: -101, Hash: "previewtest", Subject: reply.Subject, Text: final, FeedURL: h.app.cfg.Me.URL}
	if got := h.app.snippet(sent); got != "Agreed" {
		t.Errorf("preview of the reply = %q, want %q", got, "Agreed")
	}
	quoteOnly := &store.Twt{ID: -102, Hash: "previewtest2", Subject: reply.Subject, Text: prefix + "\u2028> only a quote", FeedURL: h.app.cfg.Me.URL}
	if got := h.app.snippet(quoteOnly); got != "only a quote" {
		t.Errorf("preview of a twt that is only a quote = %q, want the quote", got)
	}
	doc := twtxt.ParseText(final)
	quoted := false
	for _, tk := range doc.Tokens {
		quoted = quoted || tk.Quote
	}
	if !quoted {
		t.Errorf("the quote doesn't parse as one: %q", final)
	}
	h.key("esc")

	h.app.do(ActBranch)
	if c := h.app.overlays[len(h.app.overlays)-1].(*composer); c.ta.Value() != mention {
		t.Errorf("branch box = %q, want only the mention %q", c.ta.Value(), mention)
	}
}

// When the status bar is short of room, the thread's reply and branch
// hints outlast the others.
func TestHintsKeepReply(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	for i := 0; i < 40; i++ {
		if tw := h.app.selectedTwt(); tw != nil && strings.Contains(tw.Text, "Anyone tried") && tw.Subject == "" {
			break
		}
		h.key("down")
	}
	h.key("enter")
	if h.app.focus != paneThread {
		t.Fatalf("thread not focused")
	}
	for _, w := range []int{160, 120, 90} {
		h.size(w, 48)
		hints := ansi.Strip(h.app.hints())
		for _, want := range []string{"r reply", "R branch"} {
			if !strings.Contains(hints, want) {
				t.Errorf("%d wide: hints %q lack %q", w, hints, want)
			}
		}
		if w < 160 && strings.Contains(hints, "tree/flat") {
			t.Errorf("%d wide: hints %q kept tree/flat over others", w, hints)
		}
	}
}

func TestNickDisambiguation(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	s := h.dump("domains")
	for _, want := range []string{"xuu xuu.example", "movq movq.example"} {
		if !strings.Contains(s, want) {
			t.Errorf("timeline rows lack %q", want)
		}
	}
	// movq's reply mentions the *other* xuu: the mention carries its domain.
	var reply *store.Twt
	for _, tw := range h.app.ix.All {
		if strings.Contains(tw.Text, "Ha, two of you!") {
			reply = tw
		}
	}
	if reply == nil {
		t.Fatal("fixture reply not found")
	}
	body := ansi.Strip(strings.Join(h.app.renderBody(reply, bodyOpts{width: 80}).lines, "\n"))
	if !strings.Contains(body, "@xuu@pod.example") {
		t.Errorf("ambiguous mention not qualified: %q", body)
	}
	// An unambiguous mention stays short.
	if b := ansi.Strip(strings.Join(h.app.renderBody(h.app.ix.Lookup(h.app.ix.RootOf(reply)), bodyOpts{width: 80}).lines, "\n")); strings.Contains(b, "@prologic@") {
		t.Errorf("unambiguous mention qualified: %q", b)
	}
	// Typing "@xuu" by hand must not guess which xuu is meant.
	c := &composer{mentions: map[string]string{}}
	if got := h.app.expandMentions("hi @xuu", c.mentions); got != "hi @xuu" {
		t.Errorf("ambiguous @xuu expanded to %q", got)
	}
	if got := h.app.expandMentions("hi @movq", c.mentions); got != "hi @<movq "+h.fx.URL("movq")+">" {
		t.Errorf("@movq expanded to %q", got)
	}
	// "never" hides handles everywhere.
	h.app.cfg.UI.ShowDomain = "never"
	h.app.cache = map[string]string{}
	if s := h.screen(); strings.Contains(s, "xuu.example") {
		t.Errorf("show_domain=never still shows domains")
	}
}

func TestComposerHasFixedHeight(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	root := h.app.ix.Timeline()[0]
	h.app.openReply(root, false)
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	height := func() int { return lipgloss.Height(c.View(h.app)) }
	want := height()
	typeText := func(s string) {
		for _, r := range s {
			if r == '\n' {
				h.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				continue
			}
			h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	steps := []string{
		"hello",
		" and a much longer sentence that wraps across the preview area more than once, surely",
		"\nline\nline\nline\nline\nline\nline\nline\nline\nline\nline",
		" @mo", // suggestions open
	}
	for i, s := range steps {
		typeText(s)
		if got := height(); got != want {
			t.Errorf("step %d: composer height %d, want %d", i, got, want)
		}
	}
	if len(c.sugg) == 0 {
		t.Errorf("suggestions should be showing")
	}
	h.dump("composer-fixed")
}

// ctrl+o makes the composer take most of the window, and back. The text, the
// cursor and the size survive, and it always fits.
func TestComposerMaximize(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	root := h.app.ix.Timeline()[0]
	top := func() *composer { return h.app.overlays[len(h.app.overlays)-1].(*composer) }
	ctrlO := tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl}
	for mode, open := range map[string]func(){
		"new":   func() { h.app.openComposer(composeNew, nil, "", "") },
		"reply": func() { h.app.openReply(root, false) },
		"edit":  func() { h.app.openComposer(composeEdit, root, "text", "") },
	} {
		h.app.overlays, h.app.composerMax = nil, false
		h.size(160, 48)
		open()
		c := top()
		text := strings.Repeat("some words that wrap ", 60) + "\nthe end"
		c.ta.SetValue(text)
		c.ta.MoveToEnd()
		view := func() string { return ansi.Strip(c.View(h.app)) }
		small := view()
		if !strings.Contains(small, "ctrl+o bigger") {
			t.Errorf("%s: no hint:\n%s", mode, small)
		}
		h.app.Update(ctrlO)
		h.dump("composer-max-" + mode)
		if got := lipgloss.Height(view()); got != 45 {
			t.Errorf("%s: maximized height %d, want 45", mode, got)
		}
		if got := lipgloss.Width(view()); got != composerMaxWidth {
			t.Errorf("%s: maximized width %d, want %d", mode, got, composerMaxWidth)
		}
		// A smaller window, then a bigger one, while it's open.
		for _, sz := range [][2]int{{80, 30}, {200, 60}} {
			h.size(sz[0], sz[1])
			if w, ht := lipgloss.Width(view()), lipgloss.Height(view()); w > sz[0] || ht != sz[1]-3 {
				t.Errorf("%s: %dx%d in a window of %v", mode, w, ht, sz)
			}
			if !strings.Contains(ansi.Strip(c.ta.View()), "the end") {
				t.Errorf("%s: the cursor's line is out of view at %v", mode, sz)
			}
		}
		h.size(160, 48)
		h.app.Update(ctrlO)
		if got := lipgloss.Height(view()); got != lipgloss.Height(small) {
			t.Errorf("%s: height %d after ctrl+o twice, want %d", mode, got, lipgloss.Height(small))
		}
		if !strings.Contains(ansi.Strip(c.ta.View()), "the end") {
			t.Errorf("%s: the cursor's line is out of view once smaller", mode)
		}
		if c.ta.Value() != text {
			t.Errorf("%s: the text changed", mode)
		}
		// The next one opens as the last one was left.
		h.app.Update(ctrlO)
		h.app.overlays = nil
		open()
		if got := lipgloss.Height(top().View(h.app)); got != 45 {
			t.Errorf("%s: the next composer is %d high, want 45", mode, got)
		}
	}
}

// A followed feed also peeked under another of its URLs (https for http)
// is one person: @-autocomplete offers it once.
func TestMentionSuggestionsSkipCopies(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	followed := h.fx.URL("prologic")
	cp, err := h.svc.Store.UpsertFeed(strings.Replace(followed, "http://", "https://", 1), store.KindPeek, "")
	if err != nil {
		t.Fatal(err)
	}
	var meta twtxt.Metadata
	meta.Add("nick", "prologic")
	meta.Add("url", followed)
	if _, err := h.svc.Store.ApplyFeed(context.Background(), cp.ID, meta, followed, nil, false); err != nil {
		t.Fatal(err)
	}
	ix, err := h.svc.BuildIndex()
	if err != nil {
		t.Fatal(err)
	}
	h.app.Update(indexMsg{ix: ix})
	h.app.openComposer(composeNew, nil, "", "")
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	for _, r := range "@prol" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if len(c.sugg) != 1 || c.sugg[0].url != followed {
		t.Errorf("suggestions for @prol = %v, want only the followed feed", c.sugg)
	}
}

func TestComposerTextUsesThemeColor(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	h.app.openComposer(composeNew, nil, "", "")
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	for _, r := range "Great" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	// The cursor line must carry the theme's text color, not the
	// terminal's default foreground.
	r, g, b, _ := h.app.st.p.Text.RGBA()
	want := fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	line := strings.Split(c.ta.View(), "\n")[0]
	if !strings.Contains(line, want) {
		t.Errorf("cursor line lacks the theme text color %s: %q", want, line)
	}
}

func TestMetadataFormNavigation(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	h.app.openMetaEditor()
	fm := h.app.overlays[len(h.app.overlays)-1].(*formOverlay).fm
	links := -1
	for i, f := range fm.fields {
		if f.area != nil {
			links = i
		}
	}
	if links < 1 || links == len(fm.fields)-1 {
		t.Fatalf("expected a multi-line Links field in the middle, got index %d", links)
	}
	for fm.cur != links {
		h.key("down")
	}
	h.key("up")
	if fm.cur != links-1 {
		t.Fatalf("↑ on the first line of Links should go to the previous field, cur=%d", fm.cur)
	}
	h.key("down")
	// Two lines of links: ↑/↓ move inside the field first.
	for _, r := range "Blog https://a.example" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.key("enter")
	for _, r := range "Code https://b.example" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.key("up")
	if fm.cur != links {
		t.Fatalf("↑ on the second line should stay in Links, cur=%d", fm.cur)
	}
	h.key("down")
	if fm.cur != links {
		t.Fatalf("↓ back to the last line should stay in Links, cur=%d", fm.cur)
	}
	h.key("down")
	if fm.cur != links+1 {
		t.Fatalf("↓ on the last line should go to the next field, cur=%d", fm.cur)
	}
	h.key("up")
	h.key("up")
	h.key("up")
	if fm.cur != links-1 {
		t.Errorf("↑ from the first line should leave Links, cur=%d", fm.cur)
	}
}

func TestMetadataFormHasFixedHeight(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	h.app.openMetaEditor()
	o := h.app.overlays[len(h.app.overlays)-1].(*formOverlay)
	want := lipgloss.Height(o.View(h.app))
	for i := 0; i < len(o.fm.fields)*2; i++ {
		h.key("tab")
		if got := lipgloss.Height(o.View(h.app)); got != want {
			t.Fatalf("form height changed to %d (want %d) on field %d", got, want, o.fm.cur)
		}
	}
	h.dump("metaform")
	o.fm.err = "Refresh must be a positive number of seconds"
	if got := lipgloss.Height(o.View(h.app)); got != want {
		t.Errorf("an error changed the form height to %d (want %d)", got, want)
	}
}

// On a terminal too short for it, a form takes the terminal's height, and
// its intro and fields scroll to keep the focused field in view. The title,
// the hint and the keys stay put.
func TestTallFormsScroll(t *testing.T) {
	for name, open := range map[string]func(a *App) tea.Cmd{
		"metadata":   (*App).openMetaEditor,
		"publishing": (*App).openPublishSettings,
		"sync":       (*App).openSyncSettings,
		"connect":    func(a *App) tea.Cmd { return a.openConnect(false) },
	} {
		for _, sz := range [][2]int{{80, 20}, {80, 24}, {80, 30}, {160, 48}} {
			t.Run(fmt.Sprintf("%s %dx%d", name, sz[0], sz[1]), func(t *testing.T) {
				h := newHarness(t, media.ProtoIdenticon)
				h.size(sz[0], sz[1])
				open(h.app)
				var fm *form
				switch o := h.app.overlays[0].(type) {
				case *formOverlay:
					fm = o.fm
				case *publishOverlay:
					fm = o.fm
				case *connectOverlay:
					fm = o.c.form
				}
				fm.fields[0].input.SetValue(strings.Repeat("long ", 50))
				tall := lipgloss.Height(fm.view(0)) > sz[1]
				if long := name == "metadata" || name == "publishing"; long && tall != (sz[1] < 48) {
					t.Fatalf("too tall for the terminal: %v", tall)
				}
				check := func() {
					t.Helper()
					f := fm.fields[fm.cur]
					v := ansi.Strip(h.app.overlays[0].View(h.app))
					if got := lipgloss.Height(v); got > sz[1] || (tall && got != sz[1]) {
						t.Errorf("%s: %d rows on a terminal of %d", f.label, got, sz[1])
					}
					for _, want := range []string{fm.title, "▌ " + f.label, strings.Join(strings.Fields(f.hint)[:3], " "), "esc cancel"} {
						if !strings.Contains(v, want) {
							t.Errorf("%s: no %q in\n%s", f.label, want, v)
						}
					}
					rows := 2 // its label and value
					if f.area != nil {
						rows = 1 + f.area.Height()
					}
					if got := strings.Count(v, "▌ "); got != rows {
						t.Errorf("%s: %d of its %d rows in view", f.label, got, rows)
					}
					if fm.cur == 0 && !strings.Contains(v, strings.Join(strings.Fields(fm.intro)[:3], " ")) && sz[1] >= 24 {
						t.Errorf("%s: no intro in\n%s", f.label, v)
					}
					if up := strings.Contains(v, "↑ more"); up != (fm.top > 0) || (up && !tall) {
						t.Errorf("%s: ↑ more = %v with top %d", f.label, up, fm.top)
					}
					if down := strings.Contains(v, "↓ more"); (fm.cur == len(fm.fields)-1 || !tall) && down {
						t.Errorf("%s: ↓ more past the last field", f.label)
					} else if fm.cur == 0 && tall && len(fm.fields) > 1 && !down {
						t.Errorf("%s: no ↓ more", f.label)
					}
				}
				check()
				for fm.cur < len(fm.fields)-1 {
					h.key("tab")
					check()
				}
				for fm.cur > 0 {
					h.key("up")
					check()
				}
			})
		}
	}
}

func TestPalette(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	labels := func() (map[string]bool, []string) {
		m := map[string]bool{}
		var sections []string
		for _, e := range h.app.paletteEntries() {
			m[e.label] = true
			if len(sections) == 0 || sections[len(sections)-1] != e.section {
				sections = append(sections, e.section)
			}
		}
		return m, sections
	}
	got, sections := labels()
	for l := range got {
		if strings.HasPrefix(l, "Go to ") {
			t.Errorf("palette still has %q", l)
		}
	}
	want := []string{"Write", "Selected twt", "Views", "Reading", "Feeds", "Your feed", "Accounts", "Appearance", "App"}
	if strings.Join(sections, ",") != strings.Join(want, ",") {
		t.Errorf("sections = %v, want %v", sections, want)
	}
	// Someone else's twt: no edit/delete; follow state is reflected.
	if got["Edit twt"] || got["Delete twt"] {
		t.Errorf("edit/delete offered for someone else's twt")
	}
	if !got["Unfollow "+h.app.authorNick(h.app.selectedTwt())] {
		t.Errorf("no unfollow for a followed author: %v", got)
	}
	// Your own twt: edit/delete appear.
	h.key("7", "down")
	if got, _ = labels(); !got["Edit twt"] || !got["Delete twt"] {
		t.Errorf("edit/delete missing on your own twt")
	}
	// Fixed height while filtering, and running a command works.
	h.key("ctrl+p")
	p := h.app.overlays[len(h.app.overlays)-1].(*paletteOverlay)
	height := lipgloss.Height(p.View(h.app))
	for _, r := range "mentions" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		if got := lipgloss.Height(p.View(h.app)); got != height {
			t.Fatalf("palette height changed to %d (want %d)", got, height)
		}
	}
	if e := p.entries[p.rows[p.cursor].entry]; e.label != "Mentions" {
		t.Errorf("best match for 'mentions' = %q", e.label)
	}
	h.key("enter")
	if h.app.view.kind != vMentions || len(h.app.overlays) != 0 {
		t.Errorf("running 'Mentions' didn't switch views (view %v, overlays %d)", h.app.view.kind, len(h.app.overlays))
	}
	h.key("ctrl+p")
	h.dump("palette-grouped")
}

func TestPublishingSettings(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(cfgPath, h.app.cfg.Me, "old-hook"); err != nil {
		t.Fatal(err)
	}
	h.app.cfg.Path = cfgPath

	// Open it from the palette.
	h.key("ctrl+p")
	for _, r := range "publishing" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.key("enter")
	o, ok := h.app.overlays[len(h.app.overlays)-1].(*publishOverlay)
	if !ok {
		t.Fatalf("palette didn't open publishing settings: %T", h.app.overlays[len(h.app.overlays)-1])
	}
	height := lipgloss.Height(o.View(h.app))

	// Type a new command (unsaved) and test it.
	in := &o.fm.fields[0].input
	in.SetValue(`echo "published $TWTXTER_ACTION from $(basename "$TWTXTER_FEED_FILE")"`)
	cmd := o.test(h.app)
	if !o.running || lipgloss.Height(o.View(h.app)) != height {
		t.Fatalf("test didn't start, or the form resized")
	}
	for _, c := range cmd().(tea.BatchMsg) {
		if m, ok := c().(publishTestMsg); ok {
			h.app.Update(m)
		}
	}
	if o.running || o.result == nil || o.result.Err != nil || o.result.Output != "published test from twtxt.txt" {
		t.Fatalf("test result = %+v", o.result)
	}
	if lipgloss.Height(o.View(h.app)) != height {
		t.Errorf("the test output resized the form")
	}
	h.dump("publish-settings")
	if h.app.cfg.Publish.Hook != "" {
		t.Errorf("testing must not save the hook")
	}

	// Save: config file updated in place, applied without restart.
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if len(h.app.overlays) != 0 {
		t.Fatalf("form didn't close on save: err=%q", o.fm.err)
	}
	cfg, _, err := config.Load(cfgPath)
	if err != nil || !strings.HasPrefix(cfg.Publish.Hook, `echo "published`) || cfg.Archive != h.app.cfg.Archive {
		t.Fatalf("config not updated: %v publish=%q archive=%+v", err, cfg.Publish.Hook, cfg.Archive)
	}
	b, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(b), "# Runs after every change to your feed") {
		t.Errorf("config comments were lost")
	}
	if res := h.svc.RunHook(context.Background(), core.Change{Action: "post", Files: []string{h.app.cfg.Me.FeedFile}}); res.Output != "published post from twtxt.txt" {
		t.Errorf("new hook not in effect: %+v", res)
	}
}

func TestQuotedHook(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my scripts")
	script := filepath.Join(dir, "publish")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCRIPTS", dir)
	for hook, quoted := range map[string]bool{
		`'cd "$TWTXTER_FEED_DIR" && git push -q'`:       true,
		` "cd \"$TWTXTER_FEED_DIR\" && git push -q" `:   true,
		`'/bin/sh -c true'`:                             true,
		`cd "$TWTXTER_FEED_DIR" && git push -q`:         false,
		`"$HOME/bin/publish" "$TWTXTER_FEED_FILE"`:      false,
		`'publish' 'my feed'`:                           false,
		`"publish"`:                                     false,
		`"` + script + `"`:                              false,
		`"$SCRIPTS/publish"`:                            false,
		`"$SCRIPTS/publish now"`:                        true,
		`"$TWTXTER_FEED_DIR/not here/publish the feed"`: false,
		`'`: false,
		``:  false,
	} {
		if msg := quotedHook(hook); (msg != "") != quoted {
			t.Errorf("quotedHook(%s) = %q", hook, msg)
		}
	}
}

// A publish command in quotes is neither saved nor run.
func TestPublishingSettingsQuotedHook(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(100, 48)
	h.app.cfg.Path = filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(h.app.cfg.Path, h.app.cfg.Me, "old-hook"); err != nil {
		t.Fatal(err)
	}
	h.app.openPublishSettings()
	o := h.app.overlays[len(h.app.overlays)-1].(*publishOverlay)
	o.fm.fields[0].input.SetValue(`'echo "$TWTXTER_ACTION" && true'`)
	const want = "Remove the ' around the command: the shell takes it for one name"
	if cmd := o.test(h.app); cmd != nil || o.running || !strings.Contains(ansi.Strip(o.View(h.app)), want) {
		t.Errorf("testing it: running %v, %q", o.running, o.fm.err)
	}
	o.fm.err = ""
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if len(h.app.overlays) == 0 || !strings.Contains(ansi.Strip(o.View(h.app)), want) {
		t.Errorf("saving it: %q", o.fm.err)
	}
	if cfg, _, err := config.Load(h.app.cfg.Path); err != nil || cfg.Publish.Hook != "old-hook" {
		t.Errorf("saved %q, %v", cfg.Publish.Hook, err)
	}
	o.fm.fields[0].input.SetValue(`echo "$TWTXTER_ACTION" && true`)
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if len(h.app.overlays) != 0 {
		t.Errorf("without the quotes: %q", o.fm.err)
	}
}

func TestParseArchiveLimits(t *testing.T) {
	for _, tt := range []struct {
		maxTwts  string
		keep     string
		wantMax  int
		wantKeep int
		wantErr  bool
	}{
		{maxTwts: "1000", keep: "100", wantMax: 1000, wantKeep: 100},
		{maxTwts: "10", keep: "0", wantMax: 10, wantKeep: 0},
		{maxTwts: "", keep: "", wantMax: 1000, wantKeep: 100},
		{maxTwts: "50", keep: " ", wantMax: 50, wantKeep: 25},
		{maxTwts: "", keep: "1000", wantErr: true},
		{maxTwts: "9", keep: "0", wantErr: true},
		{maxTwts: "ten", keep: "0", wantErr: true},
		{maxTwts: "100", keep: "-1", wantErr: true},
		{maxTwts: "100", keep: "100", wantErr: true},
	} {
		gotMax, gotKeep, msg := parseArchiveLimits(tt.maxTwts, tt.keep)
		if (msg != "") != tt.wantErr || (!tt.wantErr && (gotMax != tt.wantMax || gotKeep != tt.wantKeep)) {
			t.Errorf("parseArchiveLimits(%q, %q) = %d, %d, %q", tt.maxTwts, tt.keep, gotMax, gotKeep, msg)
		}
	}
}

func TestPublishingSettingsArchive(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(cfgPath, h.app.cfg.Me, ""); err != nil {
		t.Fatal(err)
	}
	h.app.cfg.Path = cfgPath
	h.app.openPublishSettings()
	o := h.app.overlays[len(h.app.overlays)-1].(*publishOverlay)
	fields := map[string]*field{}
	for _, f := range o.fm.fields {
		fields[f.label] = f
	}
	fields["Archive after"].input.SetValue("250")
	fields["Keep in feed"].input.SetValue("40")
	if fields["Archive old twts"].value() != archiveOn {
		t.Fatalf("archive toggle starts at %q", fields["Archive old twts"].value())
	}
	fields["Archive old twts"].sel = 0
	// An archive is waiting, and the user was told.
	pending := "archive_pending:" + h.app.cfg.Me.FeedFile
	if err := h.svc.Store.Set(pending, "twtxt-2026-12-02.txt"); err != nil {
		t.Fatal(err)
	}
	h.app.archiveWarned = true
	h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if got := h.svc.Store.Get(pending); got != "" || h.app.archiveWarned {
		t.Errorf("after turning archiving off: pending %q, warned %v", got, h.app.archiveWarned)
	}
	if len(h.app.overlays) != 0 {
		t.Fatalf("form didn't save: %q", o.fm.err)
	}
	want := config.Archive{Enabled: false, MaxTwts: 250, Keep: 40}
	cfg, warnings, err := config.Load(cfgPath)
	if err != nil || len(warnings) > 0 || cfg.Archive != want || h.app.cfg.Archive != want || h.svc.Cfg.Archive != want {
		t.Fatalf("saved archive=%+v app=%+v service=%+v warnings=%v err=%v", cfg.Archive, h.app.cfg.Archive, h.svc.Cfg.Archive, warnings, err)
	}
}

// "Client" in the metadata form turns the "# client" line off and on: in
// the config, and in the feed with the same save. Saving the publishing
// settings keeps the choice.
func TestMetadataClientToggle(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(cfgPath, h.app.cfg.Me, ""); err != nil {
		t.Fatal(err)
	}
	h.app.cfg.Path = cfgPath
	ctrlS := tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}

	for _, on := range []bool{true, false, true} {
		h.key("M")
		o := h.app.overlays[len(h.app.overlays)-1].(*formOverlay)
		last := o.fm.fields[len(o.fm.fields)-1]
		if last.label != "Client" {
			t.Fatalf("the last field is %q", last.label)
		}
		if (last.value() == clientOn) != h.app.cfg.Publish.StampClient {
			t.Fatalf("the form says %s, the config %v", last.value(), h.app.cfg.Publish.StampClient)
		}
		h.key("up") // from the first field to the last
		if on != h.app.cfg.Publish.StampClient {
			h.key("right")
		}
		_, cmd := h.app.Update(ctrlS)
		if len(h.app.overlays) != 0 {
			t.Fatalf("the form didn't save: %q", o.fm.err)
		}
		if change, ok := cmd().(changeMsg); !ok || change.err != nil {
			t.Fatalf("saving gave %+v", change)
		}
		ff, _ := h.svc.LoadOwn()
		want := ""
		if on {
			want = "twtxter/test"
		}
		if got := ff.Parse().Meta.Get("client"); got != want {
			t.Errorf("on=%v: the feed's client is %q, want %q", on, got, want)
		}

		h.app.openPublishSettings()
		h.app.Update(ctrlS)
		if len(h.app.overlays) != 0 {
			t.Fatal("the publishing settings didn't save")
		}
		cfg, warnings, err := config.Load(cfgPath)
		if err != nil || len(warnings) > 0 || cfg.Publish.StampClient != on || h.app.cfg.Publish.StampClient != on {
			t.Errorf("on=%v: saved %v, in use %v, warnings %v, err %v", on, cfg.Publish.StampClient, h.app.cfg.Publish.StampClient, warnings, err)
		}
	}
}

func TestMetadataFeedURLChange(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	config.WriteNew(cfgPath, h.app.cfg.Me, "")
	h.app.cfg.Path = cfgPath
	h.app.openMetaEditor()
	o := h.app.overlays[len(h.app.overlays)-1].(*formOverlay)
	o.fm.fields[1].input.SetValue("https://me.example/~me/twtxt.txt")
	ctrlS := tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	h.app.Update(ctrlS)
	if len(h.app.overlays) == 0 || !strings.Contains(o.fm.err, "ctrl+s again") {
		t.Fatalf("changing the URL with twts must ask to confirm, err=%q", o.fm.err)
	}
	_, cmd := h.app.Update(ctrlS)
	if len(h.app.overlays) != 0 {
		t.Fatalf("confirming didn't save: %q", o.fm.err)
	}
	if cfg, _, _ := config.Load(cfgPath); cfg.Me.URL != "https://me.example/~me/twtxt.txt" {
		t.Errorf("config me.url = %q", cfg.Me.URL)
	}
	// Run the save (the change command, then its effects).
	var change changeMsg
	switch m := cmd().(type) {
	case changeMsg:
		change = m
	case tea.BatchMsg:
		for _, c := range m {
			if c == nil {
				continue
			}
			if cm, ok := c().(changeMsg); ok {
				change = cm
			}
		}
	}
	if change.err != nil {
		t.Fatal(change.err)
	}
	ff, _ := h.svc.LoadOwn()
	if got := ff.Parse().Meta.URLs(); len(got) == 0 || got[0] != "https://me.example/~me/twtxt.txt" {
		t.Errorf("feed # url = %v", got)
	}
	owns, _ := h.svc.Store.Feeds(store.KindOwn)
	if len(owns) != 1 {
		t.Errorf("own feed records = %d, want 1", len(owns))
	}
}

func TestMarkViewRead(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	unread := func(ts []*store.Twt) int { return core.UnreadCount(ts) }
	if unread(h.app.ix.Timeline()) == 0 {
		t.Fatal("fixture timeline should start with unread twts")
	}
	// The stranger's mention isn't in the timeline: it must stay unread.
	var stranger *store.Twt
	for _, tw := range h.app.ix.Mentions() {
		if tw.FeedKind == store.KindPeek && !tw.Read {
			stranger = tw
		}
	}
	if stranger == nil {
		t.Fatal("expected an unread mention from a feed you don't follow")
	}
	labels := map[string]bool{}
	for _, e := range h.app.paletteEntries() {
		labels[e.label] = true
	}
	if !labels["Mark timeline as read"] || !labels["Mark everything as read"] {
		t.Errorf("palette lacks mark-read entries: %v", labels)
	}

	// The list's border shows the unread count with the hint.
	if s := h.screen(); !strings.Contains(s, "unread · A mark read") {
		t.Errorf("no mark-read hint in the list border")
	}
	if _, note := h.app.listTitle(24); strings.Contains(ansi.Strip(note), "mark read") || !strings.Contains(ansi.Strip(note), "unread") {
		t.Errorf("narrow list should show just the count, got %q", ansi.Strip(note))
	}
	h.key("A")
	c, ok := h.app.overlays[len(h.app.overlays)-1].(*confirmOverlay)
	if !ok || !strings.Contains(c.text, "in Timeline as read?") {
		t.Fatalf("A should ask first, got %+v", h.app.overlays)
	}
	_, cmd := h.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(h.app.overlays) != 0 {
		t.Fatal("enter should confirm")
	}
	if n := unread(h.app.ix.Timeline()); n != 0 {
		t.Errorf("%d twts still unread in the timeline", n)
	}
	if stranger.Read {
		t.Errorf("a mention outside the timeline was marked read")
	}
	if s := h.screen(); strings.Contains(s, "mark read") {
		t.Errorf("hint still shown with nothing unread")
	}
	if m, ok := cmd().(infoMsg); !ok || !strings.Contains(string(m), "as read") {
		t.Errorf("persisting returned %v", m)
	}
	// Persisted: a fresh index agrees.
	ix, _ := h.svc.BuildIndex()
	if n := unread(ix.Timeline()); n != 0 {
		t.Errorf("after reload %d timeline twts are unread", n)
	}
	// Nothing left: no dialog, just a note.
	h.key("A")
	if len(h.app.overlays) != 0 {
		t.Errorf("no dialog expected when nothing is unread")
	}
	// In Mentions, A covers mentions (explicit mode, so opening the view
	// doesn't mark the selected mention read on its own).
	h.app.cfg.UI.MarkRead = "explicit"
	h.key("2", "A")
	if len(h.app.overlays) == 0 {
		t.Fatalf("A in Mentions should ask to mark the unread mention")
	}
	if c, ok := h.app.overlays[len(h.app.overlays)-1].(*confirmOverlay); !ok || !strings.Contains(c.text, "1 unread twt in Mentions") {
		t.Errorf("A in Mentions should offer to mark mentions, got %+v", h.app.overlays[len(h.app.overlays)-1])
	}
}

// TestGroupedMarksRead covers reading in the grouped timeline: selecting a
// conversation marks the twt its thread opens at, and the row's "N new",
// the feed's count and moving through the thread follow along.
func TestGroupedMarksRead(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	// Group without marking anything, then pick a conversation below the
	// cursor that has unread twts.
	h.app.cfg.UI.MarkRead = "explicit"
	h.key("g")
	if !h.app.grouped {
		t.Fatal("g should group the timeline")
	}
	idx, conv := -1, (*core.Conversation)(nil)
	for i, it := range h.app.list.items {
		if c, ok := it.(convItem); ok && i > h.app.list.cursor && c.c.Unread() > 0 {
			idx, conv = i, c.c
			break
		}
	}
	if conv == nil {
		t.Fatal("fixture should have an unread conversation below the first row")
	}
	before := conv.Unread()
	row := func() string { return ansi.Strip(h.app.drawItem(convItem{conv}, 100, false, false)) }
	if r := row(); !strings.Contains(r, fmt.Sprintf("%d new", before)) {
		t.Fatalf("row should show %d new:\n%s", before, r)
	}

	h.app.cfg.UI.MarkRead = "on-select"
	for i := 0; h.app.list.cursor != idx; i++ {
		if i > len(h.app.list.items) {
			t.Fatal("never reached the conversation")
		}
		h.key("down")
	}
	landed := h.app.thread.selectedTwt()
	if landed == nil || ix(h).RootOf(landed) != conv.Root {
		t.Fatalf("thread pane should open in the conversation, at %v", landed)
	}
	if !landed.Read {
		t.Errorf("the twt the thread opened at is still unread")
	}
	if got := conv.Unread(); got != before-1 {
		t.Errorf("conversation unread = %d, want %d", got, before-1)
	}
	if r := row(); before > 1 && !strings.Contains(r, fmt.Sprintf("%d new", before-1)) || before == 1 && newCount.MatchString(r) {
		t.Errorf("row didn't follow the read twt (was %d new):\n%s", before, r)
	}
	// The feed's count follows too, as the sidebar and Feeds view show it.
	if f := ix(h).Feeds[landed.FeedID]; f != nil && landed.Present {
		fresh, _ := h.svc.Store.Feeds()
		for _, sf := range fresh {
			if sf.ID == f.ID && f.Unread != sf.Unread-1 {
				t.Errorf("feed unread = %d, want %d (store still has the twt unread)", f.Unread, sf.Unread-1)
			}
		}
	}

	// Opening the conversation keeps the cursor on that twt, and moving
	// through the thread marks what it lands on.
	h.key("enter")
	if h.app.focus != paneThread || h.app.thread.selectedTwt() != landed {
		t.Fatalf("enter should open the thread at the twt it showed")
	}
	h.key("down")
	if tw := h.app.thread.selectedTwt(); tw != nil && tw != landed && !tw.Read {
		t.Errorf("moving in the thread didn't mark the twt read")
	}
	h.key("esc")
	if h.app.focus != paneList {
		t.Errorf("esc should return to the list")
	}
	if got, want := h.app.listUnread(), core.UnreadCount(ix(h).Timeline()); got != want {
		t.Errorf("list counts %d unread, the timeline has %d", got, want)
	}
}

// A twt picked in the list gets the thread pane's highlight and cursor even
// when it sits past the depth limit, in a folded branch or outside the
// branch the pane is zoomed into.
// A twt taller than the reading pane, like one with eight photos, scrolls:
// ↓ and the wheel go through it before the cursor moves on, ↑ comes back
// through it from its end, and the title points to the rest of it.
func TestThreadScrollsTallTwt(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(160, 48)
	text := "On the road again."
	for i := range 8 {
		u := fmt.Sprintf("https://pics.example/%d.jpg", i)
		h.app.media.Register(u, func() image.Image { return image.NewRGBA(image.Rect(0, 0, 1200, 900)) })
		text += " ![](" + u + ")"
	}
	root := &core.Node{Hash: "tallroot0001", Twt: &store.Twt{ID: 1 << 40, Hash: "tallroot0001", Nick: "wanderer", FeedURL: "https://wanderer.example/twtxt.txt", Text: text, Created: time.Now().Add(-time.Hour), Present: true, Read: true}}
	reply := &core.Node{Hash: "tallreply001", Parent: root, Depth: 1, Twt: &store.Twt{ID: 1<<40 + 1, Hash: "tallreply001", Nick: "me", FeedURL: h.fx.MeURL, Text: "(#tallroot0001) What a view", Created: time.Now(), Present: true, Read: true}}
	root.Children = []*core.Node{reply}
	p := newThreadPane(false)
	p.root, p.focus = root.Hash, root.Hash
	p.th = &core.Thread{Root: root, Nodes: []*core.Node{root, reply}, Size: 2}
	p.rows = []trow{{kind: rowTwt, node: root}, {kind: rowTwt, node: reply, rails: "└─", cont: "  ", rel: 1}}
	h.app.thread, h.app.focus = p, paneThread

	var view string
	render := func() {
		view = ansi.Strip(h.app.View().Content)
	}
	press := func(k string) {
		h.key(k)
		render()
	}
	title := func() string {
		_, right := h.app.threadTitle()
		return ansi.Strip(right)
	}
	render()
	if p.tallOf != root.Hash || p.tallMax <= threadScroll {
		t.Fatalf("the twt with eight photos isn't taller than the pane: tallOf %q, tallMax %d", p.tallOf, p.tallMax)
	}
	if !strings.Contains(view, "wanderer") || !strings.Contains(title(), "↓ more") {
		t.Fatalf("at the start, want the header and ↓ more (title %q):\n%s", title(), view)
	}

	// ↓ scrolls to the twt's end, then moves to the reply.
	want := (p.tallMax + threadScroll - 1) / threadScroll
	for n := 1; n <= want; n++ {
		press("down")
		if p.cursor != 0 || p.skip != min(n*threadScroll, p.tallMax) {
			t.Fatalf("↓ #%d: cursor %d, skip %d; want the twt scrolled %d lines", n, p.cursor, p.skip, min(n*threadScroll, p.tallMax))
		}
	}
	if strings.Contains(view, "wanderer") || !strings.Contains(title(), "↑ more") {
		t.Errorf("at the end, want the header scrolled away and ↑ more (title %q)", title())
	}
	if r := p.ranges[0]; r.idx != 0 || r.y1-r.y0 != p.avail {
		t.Errorf("at the end the twt takes lines %d–%d, want the whole pane (%d)", r.y0, r.y1, p.avail)
	}
	press("down")
	if p.cursor != 1 || !strings.Contains(view, "What a view") || strings.Contains(title(), "more") {
		t.Fatalf("↓ at the twt's end: cursor %d, title %q; want the reply", p.cursor, title())
	}

	// ↑ comes back to the twt's end, then scrolls up to its start.
	press("up")
	if p.cursor != 0 || p.skip != p.tallMax {
		t.Fatalf("↑ from the reply: cursor %d, skip %d; want the twt's end (%d)", p.cursor, p.skip, p.tallMax)
	}
	for range want {
		press("up")
	}
	if p.cursor != 0 || p.skip != 0 || !strings.Contains(view, "wanderer") {
		t.Fatalf("after scrolling back up: cursor %d, skip %d; want the twt's start", p.cursor, p.skip)
	}
	press("up")
	if p.cursor != 0 || p.skip != 0 {
		t.Errorf("↑ at the top: cursor %d, skip %d; want nothing to change", p.cursor, p.skip)
	}

	// PgDn scrolls by a pane, End goes to the reply, Home back to the start.
	press("pgdown")
	if p.cursor != 0 || p.skip != p.pageLines() {
		t.Errorf("PgDn: cursor %d, skip %d; want the twt scrolled %d lines", p.cursor, p.skip, p.pageLines())
	}
	press("end")
	if p.cursor != 1 {
		t.Errorf("End: cursor %d, want the reply", p.cursor)
	}
	press("home")
	if p.cursor != 0 || p.skip != 0 {
		t.Errorf("Home: cursor %d, skip %d; want the twt's start", p.cursor, p.skip)
	}

	// The wheel scrolls the twt too.
	r := h.app.rects[paneThread]
	h.app.Update(tea.MouseWheelMsg{X: r.x + r.w/2, Y: r.y + 5, Button: tea.MouseWheelDown})
	render()
	if p.cursor != 0 || p.skip != threadScroll {
		t.Errorf("wheel: cursor %d, skip %d; want the twt scrolled %d lines", p.cursor, p.skip, threadScroll)
	}
}

func TestThreadRevealsPickedTwt(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	p := h.app.thread
	pick := func(text string) *store.Twt {
		t.Helper()
		h.app.focus = paneList
		idx := -1
		for i, it := range h.app.list.items {
			if ti, ok := it.(twtItem); ok && strings.Contains(ti.t.Text, text) {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("no twt %q in the timeline", text)
		}
		for i := 0; h.app.list.cursor != idx; i++ {
			if i > len(h.app.list.items) {
				t.Fatalf("never reached %q", text)
			}
			if h.app.list.cursor < idx {
				h.key("down")
			} else {
				h.key("up")
			}
		}
		return h.app.list.items[idx].(twtItem).t
	}
	landed := func(what string, tw *store.Twt) {
		t.Helper()
		if got := p.selectedTwt(); got == nil || got.Hash != tw.Hash {
			on := "no twt"
			if got != nil {
				on = "#" + got.Hash
			}
			t.Fatalf("%s: thread cursor on %s, want #%s", what, on, tw.Hash)
		}
		marked := false
		for _, l := range strings.Split(ansi.Strip(h.app.renderThread(p, 100, 40, false)), "\n") {
			if strings.HasPrefix(l, "┃") && strings.Contains(l, tw.Nick) {
				marked = true
			}
		}
		if !marked {
			t.Errorf("%s: #%s isn't highlighted in the thread pane", what, tw.Hash)
		}
	}

	// Past the depth limit: the pane zooms in as the "deeper replies" row
	// would, and moving into the pane keeps the cursor on the twt.
	deep := pick("Deep threads are fun")
	if n := ix(h).ThreadFor(deep).Find(deep.Hash); n == nil || n.Depth <= maxIndent {
		t.Fatalf("fixture twt should sit past the depth limit of %d", maxIndent)
	}
	landed("deep reply", deep)
	if len(p.zoom) != 1 {
		t.Errorf("zoom = %v, want one level", p.zoom)
	}
	h.key("enter")
	if h.app.focus != paneThread || p.selectedTwt() != deep {
		t.Fatal("enter should open the thread at the deep reply")
	}

	// In a folded branch: picking the twt unfolds it.
	h.key("esc") // zoom out
	h.key("up", "up", "up", "-")
	folded := p.selectedTwt()
	if folded == nil || !p.folded[folded.Hash] {
		t.Fatalf("- should fold the replies to %v", folded)
	}
	inside := pick("Latest master")
	if p.th.Find(inside.Hash).Parent.Parent.Hash != folded.Hash {
		t.Fatalf("fixture twt should reply to a reply to #%s", folded.Hash)
	}
	landed("folded reply", inside)
	if p.folded[folded.Hash] || len(p.zoom) != 0 {
		t.Errorf("folded = %v, zoom = %v; want the branch unfolded, unzoomed", p.folded, p.zoom)
	}

	// Outside the zoomed branch: the pane zooms out.
	other := pick("I'm the other xuu")
	h.key("enter", "enter")
	if len(p.zoom) != 1 || p.zoom[0] != other.Hash {
		t.Fatalf("enter should zoom into #%s, zoom = %v", other.Hash, p.zoom)
	}
	h.key("left")
	landed("reply in another branch", pick("Yes! jenny already supports it"))
	if len(p.zoom) != 0 {
		t.Errorf("zoom = %v, want none", p.zoom)
	}

	// Picked in the flat view, which has no depth limit, the twt stays
	// under the cursor when the tree comes back.
	h.key("t")
	pick("Deep threads are fun")
	landed("flat view", deep)
	h.key("t")
	landed("back to the tree", deep)
}

func ix(h *harness) *core.Index { return h.app.ix }

var newCount = regexp.MustCompile(`\d+ new\b`)

func TestProfileCardWrapsLinksWhole(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	labels := []string{"About me", "EIS Council Website", "Home page", "My Bandcamp collection",
		"My GitHub Profile", "My Google Scholar Page", "My LinkedIn profile"}
	var feed strings.Builder
	for i, l := range labels {
		feed.WriteString("# link = " + l + " https://links.example/" + itoa(i) + "\n")
	}
	long := strings.Repeat("A very long link label ", 8)
	feed.WriteString("# link = " + long + "https://links.example/long\n")
	f := &store.Feed{URL: "https://anthony.example/twtxt.txt", Kind: store.KindFollow, Nick: "abucci",
		Meta: twtxt.ParseBytes([]byte(feed.String())).Meta}

	const width = 100
	contentCol := gutterW + 10 + 2 // the gutter, then profileCard's 10-column avatar and its gap
	card := ansi.Strip(h.app.profileCard(f, width, false))
	lines := strings.Split(strings.TrimSuffix(card, "\n"), "\n")
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != width {
			t.Errorf("line %d is %d cells wide, want %d: %q", i, w, width, l)
		}
	}
	for _, label := range labels {
		found := false
		for _, l := range lines {
			if j := strings.Index(l, label); j >= 0 {
				found = true
				if col := ansi.StringWidth(l[:j]); col < contentCol {
					t.Errorf("link %q starts at column %d, left of the content column %d", label, col, contentCol)
				}
			}
		}
		if !found {
			t.Errorf("link %q is not on a single line:\n%s", label, card)
		}
	}
	shortened := false
	for _, l := range lines {
		if strings.Contains(l, "A very long link label") && strings.HasSuffix(strings.TrimRight(l, " "), "…") {
			shortened = true
		}
	}
	if !shortened {
		t.Errorf("overlong link label not shortened:\n%s", card)
	}

	// An entry holding a newline still gets the gutter and avatar column.
	got := strings.Split(ansi.Strip(h.app.compose(false, "", 4, []string{"one\ntwo"}, 20)), "\n")
	if len(got) != 2 || !strings.HasPrefix(got[1], strings.Repeat(" ", gutterW+4)+"two") {
		t.Errorf("compose with an embedded newline: %q", got)
	}
}

func TestStableWidths(t *testing.T) {
	plain := "╭─ Timeline ─╮\n│ ▀▀ hello … │\n╰────────────╯"
	if got := stableWidths(plain); got != plain {
		t.Errorf("a frame without disputed clusters changed: %q", got)
	}
	link := "\x1b]8;;https://example.com/👨‍💻\x1b\\"
	frame := "\x1b[1mby Method 🇦🇺👨‍💻👨‍🦯🏹♔ 🏓⚯ 👨‍👩‍👧‍👧🛥\x1b[0m end\n" +
		link + "❤️ 👍🏽 1️⃣ 🏳️‍🌈\x1b]8;;\x1b\\ ok"
	got := stableWidths(frame)
	if !strings.Contains(got, link) {
		t.Errorf("hyperlink target was rewritten: %q", got)
	}
	in, out := strings.Split(frame, "\n"), strings.Split(got, "\n")
	for i := range in {
		gw := ansi.StringWidth(in[i])
		if w := ansi.StringWidth(out[i]); w != gw {
			t.Errorf("line %d: width %d, the layout's was %d: %q", i, w, gw, out[i])
		}
		if w := ansi.StringWidthWc(out[i]); w != gw {
			t.Errorf("line %d: the renderer would count %d cells, the layout %d: %q", i, w, gw, out[i])
		}
	}
	for _, want := range []string{"🇦🇺👨👨🏹♔", "👨🛥", "❤  👍 1  🏳  ok"} {
		if !strings.Contains(ansi.Strip(got), want) {
			t.Errorf("stable output lacks %q: %q", want, ansi.Strip(got))
		}
	}
}

func TestEmojiQuery(t *testing.T) {
	for w, want := range map[string]string{":gri": "gri", ":+1": "+1", "(:t-re": "t-re", "🎉:tada": "tada", ":GRI": "GRI"} {
		if q, ok := emojiQuery(w); !ok || q != want {
			t.Errorf("emojiQuery(%q) = %q, %v; want %q", w, q, ok, want)
		}
	}
	for _, w := range []string{"", ":", ":g", "re:", "12:30", "nice:gri", ":)", ":D", ":-)", ":gri:", "https://x", ":gr!"} {
		if q, ok := emojiQuery(w); ok {
			t.Errorf("emojiQuery(%q) = %q, want no shortcode", w, q)
		}
	}
}

// Feeds with the same nick keep their places, by address, each time a list
// is built: moving in the sidebar builds it again.
func TestSameNickKeepsOrder(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(120, 40)
	var follows strings.Builder
	for i, host := range []string{"d", "b", "e", "a", "c"} {
		id := int64(1000 + i)
		scheme := "https"
		if host == "e" {
			scheme = "http" // it's the address that counts
		}
		h.app.ix.Feeds[id] = &store.Feed{ID: id, URL: scheme + "://" + host + ".example/twtxt.txt", Kind: store.KindFollow, Nick: "zoe"}
		fmt.Fprintf(&follows, "# follow = zed https://%s.example/zed.txt\n", host)
	}
	h.app.ix.Feeds[1000].Meta = twtxt.ParseBytes([]byte(follows.String())).Meta
	h.app.openComposer(composeNew, nil, "", "")
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	c.ta.SetValue("@zoe")

	// The hosts of the URLs that end in path, in order.
	hosts := func(path string, urls []string) string {
		var b strings.Builder
		for _, u := range urls {
			if strings.HasSuffix(u, ".example"+path) && len(domainOf(u)) == len("a.example") {
				b.WriteString(domainOf(u)[:1])
			}
		}
		return b.String()
	}
	for range 50 {
		var side, feeds, discover, mentions []string
		h.app.side.build(h.app.ix, h.app.view)
		for _, it := range h.app.side.items {
			side = append(side, it.url)
		}
		h.app.view = view{kind: vFeeds}
		for _, it := range h.app.buildItems() {
			if f, ok := it.(feedItem); ok {
				feeds = append(feeds, f.f.URL)
			}
		}
		for _, sg := range h.app.ix.Suggestions() {
			discover = append(discover, sg.URL)
		}
		c.updateSuggestions(h.app)
		for _, m := range c.sugg {
			mentions = append(mentions, m.url)
		}
		for _, l := range []struct{ name, got, want string }{
			{"sidebar", hosts("/twtxt.txt", side), "abcde"},
			{"Feeds", hosts("/twtxt.txt", feeds), "abcde"},
			{"Discover", hosts("/zed.txt", discover), "abcde"},
			{"mentions", hosts("/twtxt.txt", mentions), "abcde"[:composerPreviewRows]},
		} {
			if l.got != l.want {
				t.Errorf("%s: %q, want %q", l.name, l.got, l.want)
			}
		}
		if t.Failed() {
			return
		}
	}
}

// ":gri" in the composer suggests the emoji whose shortcodes start with
// "gri"; tab or enter puts the one picked in place of the shortcode.
func TestComposerEmojiShortcodes(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(120, 40)
	h.app.openComposer(composeNew, nil, "", "")
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	typ := func(s string) {
		for _, r := range s {
			h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	codes := func() string {
		var b strings.Builder
		for _, e := range c.emo {
			b.WriteString(e.Char)
		}
		return b.String()
	}

	// A first line long enough to wrap, so the cursor has to find its way
	// back to the second line after the box is rewritten.
	long := strings.TrimSpace(strings.Repeat("a line that wraps ", 9))
	typ(long)
	h.key("enter")
	typ("Morning :gri")
	if got := codes(); got != "😀😁😬😃😄😆😅😺😸" {
		t.Fatalf(":gri suggests %q, want 😀😁😬 by shortcode, then the other grinning faces", got)
	}
	view := h.dump("composer-emoji")
	for _, want := range []string{":grinning: grinning face", ":grin: beaming face", ":grimacing:", ":smiley: grinning face with big eyes", "1/9"} {
		if !strings.Contains(view, want) {
			t.Errorf("suggestions lack %q:\n%s", want, view)
		}
	}
	h.key("down", "tab")
	typ("!")
	if got, want := c.ta.Value(), long+"\nMorning 😁!"; got != want {
		t.Errorf("after picking :grin: the box holds\n%q\nwant\n%q", got, want)
	}
	if len(c.emo) != 0 {
		t.Errorf("suggestions still open after picking one")
	}

	// esc dismisses the suggestions until the shortcode changes, and keeps
	// the composer open.
	typ(" :tad")
	if len(c.emo) == 0 {
		t.Fatalf("no suggestions for :tad")
	}
	h.key("esc")
	type nudge struct{}
	h.app.Update(nudge{})
	if len(h.app.overlays) != 1 || len(c.emo) != 0 {
		t.Fatalf("esc: %d overlays, %d suggestions; want the composer, without suggestions", len(h.app.overlays), len(c.emo))
	}
	typ("a")
	if got := codes(); !strings.HasPrefix(got, "🎉") {
		t.Fatalf(":tada suggests %q, want 🎉 first", got)
	}
	h.key("enter")
	if got := c.ta.Value(); !strings.HasSuffix(got, "😁! 🎉") {
		t.Errorf("enter put %q in the box, want it to end with 😁! 🎉", got)
	}

	// More emoji than rows: the list scrolls with the selection.
	typ(" :sm")
	n := len(c.emo)
	if n <= composerPreviewRows {
		t.Fatalf(":sm suggests %d emoji, want more than %d", n, composerPreviewRows)
	}
	h.key("up") // wraps to the last
	view = h.dump("composer-emoji-scrolled")
	if last := c.emo[n-1]; !strings.Contains(view, ":"+last.Code+":") || !strings.Contains(view, fmt.Sprintf("%d/%d", n, n)) {
		t.Errorf("the last suggestion :%s: and %d/%d aren't shown:\n%s", last.Code, n, n, view)
	}
	if strings.Contains(view, ":"+c.emo[0].Code+":") {
		t.Errorf("the first suggestion :%s: is still shown with the last selected", c.emo[0].Code)
	}
}

// Typing the colon that closes a known shortcode turns it into its emoji;
// anything else stays as typed, and so does a pasted shortcode.
func TestComposerClosesShortcodes(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(120, 40)
	h.app.openComposer(composeNew, nil, "", "")
	c := h.app.overlays[len(h.app.overlays)-1].(*composer)
	for _, r := range "Ship it :tada: :TADA:! :nope: re:x: 12:30: nice:+1: (:+1:) :+1" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if got, want := c.ta.Value(), "Ship it 🎉 🎉! :nope: re:x: 12:30: nice:+1: (👍) :+1"; got != want {
		t.Errorf("the box holds\n%q\nwant\n%q", got, want)
	}
	if len(c.emo) == 0 {
		t.Errorf("no suggestions for the :+1 still being typed")
	}
	h.app.Update(tea.PasteMsg{Content: " :tada:"})
	if got := c.ta.Value(); !strings.HasSuffix(got, ":+1 :tada:") {
		t.Errorf("a pasted shortcode changed: %q", got)
	}
}

func TestEmojiCluster(t *testing.T) {
	for _, c := range []string{"😀", "👍🏽", "👨‍💻", "👨‍👩‍👧‍👧", "🇦🇺", "🏳️‍🌈", "❤️", "1️⃣", "#️⃣", "⭐", "✅", "☕", "⚡", "🫠", "🀄"} {
		if !emojiCluster(c) {
			t.Errorf("%q is not taken for an emoji", c)
		}
	}
	for _, c := range []string{"", "a", "é", "漢", "〒", "©", "™", "→", "❤", "☀", "▎", "…", "1"} {
		if emojiCluster(c) {
			t.Errorf("%q is taken for an emoji", c)
		}
	}
}

// Emoji in italic text, a quote's or _emphasis_, are drawn upright, in the
// same color, and stay in their word.
func TestItalicKeepsEmojiUpright(t *testing.T) {
	italic := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Italic(true)
	upright := italic.Italic(false)
	if got, want := paint("nice👍🏽🎉!", italic), italic.Render("nice")+upright.Render("👍🏽🎉")+italic.Render("!"); got != want {
		t.Errorf("paint = %q, want %q", got, want)
	}
	if got, want := paint("plain", italic), italic.Render("plain"); got != want {
		t.Errorf("paint without emoji = %q, want %q", got, want)
	}
	if got, want := paint("🎉", upright), upright.Render("🎉"); got != want {
		t.Errorf("paint in upright text = %q, want %q", got, want)
	}

	h := newHarness(t, media.ProtoHalfBlock)
	st := h.app.st
	doc := twtxt.ParseText("> so good 👍🏽 work🎉!  _hot 🔥_ take ⭐")
	lines := h.app.renderDoc(&doc, bodyOpts{width: 80}).lines
	if len(lines) != 3 {
		t.Fatalf("rendered %d lines, want 3: %q", len(lines), lines)
	}
	if got, want := ansi.Strip(lines[0]), "▎ so good 👍🏽 work🎉!"; got != want {
		t.Errorf("quote line reads %q, want %q", got, want)
	}
	for _, want := range []string{
		st.quote.Render("good"),
		st.quote.Italic(false).Render("👍🏽"),
		st.quote.Render("work") + st.quote.Italic(false).Render("🎉") + st.quote.Render("!"),
	} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("quote line lacks %q: %q", want, lines[0])
		}
	}
	em := st.text.Italic(true)
	for _, want := range []string{em.Render("hot"), em.Italic(false).Render("🔥"), st.text.Render("⭐")} {
		if !strings.Contains(lines[2], want) {
			t.Errorf("emphasis line lacks %q: %q", want, lines[2])
		}
	}
}

func TestFrameFitsRendererWithoutUnicodeCore(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(120, 40)
	h.app.toast(toastInfo, "Problems are Solved by Method\\\" 🇦🇺👨‍💻👨‍🦯🏹♔ 🏓⚯ 👨‍👩‍👧‍👧🛥 -- James ❤️ 1️⃣")
	stable := strings.Split(h.app.View().Content, "\n")
	// Once the terminal confirms mode 2027, emoji are left as they are.
	h.app.Update(tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeReset})
	full := h.app.View().Content
	if !h.app.unicodeCore || !strings.Contains(full, "👨‍👩‍👧‍👧") {
		t.Fatalf("with Unicode core mode the frame should keep ZWJ sequences")
	}
	if strings.Contains(strings.Join(stable, "\n"), "👨‍👩‍👧‍👧") {
		t.Errorf("without Unicode core mode a ZWJ sequence reached the renderer")
	}
	for i, l := range strings.Split(full, "\n") {
		want := ansi.StringWidth(l) // the width the layout gave the line
		if w := ansi.StringWidth(stable[i]); w != want {
			t.Errorf("line %d: stabilizing changed its width from %d to %d", i, want, w)
		}
		if w := ansi.StringWidthWc(stable[i]); w != want {
			t.Errorf("line %d is %d cells to a rune-counting renderer, the layout made it %d: %q", i, w, want, ansi.Strip(stable[i]))
		}
	}
}

// The view toggles (g, t) last the session; the palette offers to make the
// current state the default, writing it to config.toml.
func TestSaveViewDefaults(t *testing.T) {
	for _, tc := range []struct {
		key, query, label, from, to, toast string
		saved                              func(*config.Config) string
	}{
		{"g", "always open", "Always open the timeline", "chronological", "grouped", "grouped by conversation",
			func(c *config.Config) string { return c.UI.Timeline }},
		{"t", "always show", "Always show threads", "tree", "flat", "as flat lists",
			func(c *config.Config) string { return c.UI.ThreadView }},
	} {
		t.Run(tc.key, func(t *testing.T) {
			h := newHarness(t, media.ProtoIdenticon)
			h.size(160, 48)
			cfgPath := filepath.Join(t.TempDir(), "config.toml")
			if err := config.WriteNew(cfgPath, h.app.cfg.Me, ""); err != nil {
				t.Fatal(err)
			}
			h.app.cfg.Path = cfgPath
			saved := func() string {
				cfg, _, err := config.Load(cfgPath)
				if err != nil {
					t.Fatal(err)
				}
				return tc.saved(cfg)
			}
			offered := func() bool {
				for _, e := range h.app.paletteEntries() {
					if strings.HasPrefix(e.label, tc.label) {
						return true
					}
				}
				return false
			}
			if offered() {
				t.Fatal("offered to save what is already the default")
			}

			// The key changes it for this session only.
			h.key(tc.key)
			if !offered() {
				t.Fatalf("not offered after %s", tc.key)
			}
			if got := saved(); got != tc.from {
				t.Fatalf("%s alone saved %q", tc.key, got)
			}

			// Saving it from the palette writes the config.
			h.key("ctrl+p")
			for _, r := range tc.query {
				h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			h.key("enter")
			if got := saved(); got != tc.to {
				t.Fatalf("saved %q, want %q", got, tc.to)
			}
			if got := tc.saved(h.app.cfg); got != tc.to || offered() {
				t.Errorf("still offered after saving (cfg %q)", got)
			}
			if last := h.app.toasts[len(h.app.toasts)-1]; last.kind != toastOK || !strings.Contains(last.text, tc.toast) {
				t.Errorf("toast = %+v", last)
			}

			// Toggled back: offered again, the other way round.
			h.key(tc.key)
			if !offered() {
				t.Error("not offered after toggling back")
			}
		})
	}
}

// Every wrapped line carries the style: wrapping an already styled string
// left later lines in the terminal's default foreground.
func TestWrapStyledColorsEveryLine(t *testing.T) {
	s := lipgloss.NewStyle().Foreground(lipgloss.Color("#eeeeee"))
	open := strings.TrimSuffix(s.Render("x"), "x\x1b[m")
	lines := wrapStyled(s, "A geek, coder, gamer, tinkerer, husband, father, server admin", 20)
	if len(lines) < 3 {
		t.Fatalf("expected the text to wrap, got %q", lines)
	}
	for i, l := range lines {
		if !strings.HasPrefix(l, open) {
			t.Errorf("line %d lacks the style's opening sequence: %q", i, l)
		}
		if w := ansi.StringWidth(l); w > 20 {
			t.Errorf("line %d is %d cells wide, want at most 20", i, w)
		}
	}
}

// No line of a twt's body leaves a style or hyperlink open for the rest of
// the screen row. A long image label was one unbreakable run, hard-wrapped
// mid-word with its underline, color and link still open at each line's
// end: the terminal underlined the rest of the row, and the next line
// started with a letter outside the style.
func TestBodyLinesCloseTheirStyle(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	open := func(l string) bool {
		var b strings.Builder
		w := lipgloss.NewWrapWriter(&b)
		_, _ = w.Write([]byte(l))
		defer w.Close()
		st, ln := w.Style(), w.Link()
		return !st.IsZero() || !ln.IsZero()
	}
	for _, tc := range []struct{ name, text, want string }{
		{"image label", `![Viktor, Vampire Elder card for Magic: the Gathering, an overlay of Edgar Markov inspired by the _Underworld_ film series](https://example.com/viktor.jpg "Not amused")`,
			"▣ Viktor, Vampire Elder card for Magic: the Gathering, an\noverlay of Edgar Markov inspired by the _Underworld_ film\nseries¹"},
		{"overlong word", "see [" + strings.Repeat("a", 70) + "](https://example.com/a)",
			"see\n" + strings.Repeat("a", 60) + "\naaaaaaaaaa¹"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := twtxt.ParseText(tc.text)
			lines := h.app.renderDoc(&doc, bodyOpts{width: 60}).lines
			if got := ansi.Strip(strings.Join(lines, "\n")); got != tc.want {
				t.Errorf("body reads\n%s\nwant\n%s", got, tc.want)
			}
			for i, l := range lines {
				if open(l) {
					t.Errorf("line %d leaves its style or link open: %q", i, l)
				}
				if ansi.StringWidth(l) > 60 {
					t.Errorf("line %d is %d cells wide, want at most 60", i, ansi.StringWidth(l))
				}
			}
			if len(lines) > 1 && !strings.HasPrefix(lines[1], "\x1b]8;;https://example.com/") {
				t.Errorf("line 1 doesn't reopen the link: %q", lines[1])
			}
		})
	}
}

// Menu options never wrap: long labels (URLs) are cut with "…", and the
// footer fits on one line.
func TestMenuOptionsDontWrap(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	long := "https://example.com/" + strings.Repeat("very-long-path-segment/", 10) + "twtxt.txt"
	h.app.height = 40
	for _, width := range []int{200, 70} {
		h.app.width = width
		m := &menuOverlay{title: "Open link", opts: []menuOption{
			{label: superscript(1) + " example.com"},
			{label: superscript(2) + " " + shortURL(long, menuMaxW)},
		}}
		lines := strings.Split(ansi.Strip(m.View(h.app)), "\n")
		// border, title, blank, 2 options, blank, footer, border
		if len(lines) != 8 {
			t.Errorf("width %d: menu is %d lines, want 8:\n%s", width, len(lines), strings.Join(lines, "\n"))
			continue
		}
		if !strings.Contains(lines[4], "example.com/very") || !strings.Contains(lines[4], "…") {
			t.Errorf("width %d: long URL not cut on its line: %q", width, lines[4])
		}
		if !strings.Contains(lines[6], "esc cancel") {
			t.Errorf("width %d: footer wrapped: %q", width, lines[6])
		}
		if w := ansi.StringWidth(lines[0]); w > width-4 {
			t.Errorf("width %d: menu is %d cells wide", width, w)
		}
	}
}

// Options past the ninth get letter keys (skipping "q", which closes).
func TestMenuLetterKeys(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.app.width, h.app.height = 120, 50
	picked := -1
	open := func() {
		var opts []menuOption
		for i := 0; i < 30; i++ {
			i := i
			opts = append(opts, menuOption{label: "option " + itoa(i+1), run: func() tea.Cmd { picked = i; return nil }})
		}
		h.app.overlays = nil
		h.app.menu("Many", opts)
	}
	open()
	view := ansi.Strip(h.app.overlays[0].View(h.app))
	for _, want := range []string{"9 option 9", "a option 10", "p option 25", "r option 26"} {
		if !strings.Contains(view, want) {
			t.Errorf("menu lacks %q:\n%s", want, view)
		}
	}
	for key, want := range map[string]int{"3": 2, "a": 9, "p": 24, "r": 25} {
		open()
		picked = -1
		h.key(key)
		if picked != want || len(h.app.overlays) != 0 {
			t.Errorf("key %q picked %d (overlays %d), want %d", key, picked, len(h.app.overlays), want)
		}
	}
	open()
	picked = -1
	h.key("q")
	if picked != -1 || len(h.app.overlays) != 0 {
		t.Errorf("q should close the menu without picking, picked %d", picked)
	}
}

// A menu taller than the screen scrolls with the cursor and marks what is
// hidden above and below; its height stays put.
func TestMenuScrolls(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.app.width, h.app.height = 120, 20
	picked := -1
	var opts []menuOption
	for i := 0; i < 30; i++ {
		i := i
		opts = append(opts, menuOption{label: "option " + itoa(i+1), run: func() tea.Cmd { picked = i; return nil }})
	}
	h.app.menu("Many", opts)
	m := h.app.overlays[0].(*menuOverlay)
	view := func() string { return ansi.Strip(m.View(h.app)) }
	height := lipgloss.Height(view())
	if height > h.app.height {
		t.Fatalf("menu is %d lines on a %d-line screen", height, h.app.height)
	}
	check := func(when string, want, notWant []string) {
		t.Helper()
		v := view()
		if lipgloss.Height(v) != height {
			t.Errorf("%s: height changed to %d from %d", when, lipgloss.Height(v), height)
		}
		for _, s := range want {
			if !strings.Contains(v, s) {
				t.Errorf("%s: missing %q:\n%s", when, s, v)
			}
		}
		for _, s := range notWant {
			if strings.Contains(v, s) {
				t.Errorf("%s: unexpected %q:\n%s", when, s, v)
			}
		}
	}
	check("at the top", []string{"› 1 option 1", "↓ 20 more"}, []string{"↑ ", "option 11 "})
	h.key("down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down")
	check("after 12 downs", []string{"› d option 13", "↑ 3 more", "↓ 17 more"}, []string{"option 3 "})
	h.key("end")
	check("at the end", []string{"› v option 30", "↑ 20 more"}, []string{"↓ 1", "↓ 2"})
	h.key("home")
	check("back home", []string{"› 1 option 1"}, []string{"↑ "})
	h.key("pgdown")
	check("one page down", []string{"› b option 11"}, nil)
	h.key("t") // option 28, not on screen
	if picked != 27 {
		t.Errorf("hotkey for a hidden option picked %d, want 27", picked)
	}
}

func TestSearchResultsTakeFocus(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	results := h.app.ix.All[:3]
	for _, tc := range []struct {
		name  string
		width int
		setup func()
	}{
		{"from reading pane", 160, func() { h.key("enter") }},
		{"from sidebar", 160, func() { h.app.focus = paneSide }},
		{"narrow, thread pushed", 80, func() { h.key("enter") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.size(tc.width, 40)
			h.key("1") // timeline, list focused
			tc.setup()
			if h.app.focus == paneList {
				t.Fatalf("setup left focus on the list")
			}
			h.app.Update(searchMsg{query: "hello", twts: results})
			if h.app.view.kind != vSearch {
				t.Fatalf("view = %v, want search", h.app.view.kind)
			}
			if h.app.focus != paneList || h.app.pushed {
				t.Fatalf("focus = %v, pushed = %v; want the results list focused", h.app.focus, h.app.pushed)
			}
		})
	}
}

// Open search results follow edits and deletes of the twts they show.
// With a local feed too, an edited twt stays shown under its new hash.
func TestEditedTwtStaysShownLocally(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(160, 40)
	ctx := context.Background()
	reload := func() {
		t.Helper()
		ix, err := h.svc.BuildIndex()
		if err != nil {
			t.Fatal(err)
		}
		h.app.Update(indexMsg{ix: ix})
	}
	ch, err := h.svc.Post(ctx, "zebra crosing")
	if err != nil {
		t.Fatal(err)
	}
	reload()
	h.app.thread.show(h.app.ix, h.app.ix.Lookup(ch.Hash))
	if ch, err = h.svc.Edit(ctx, ch.Hash, "zebra crossing", true); err != nil {
		t.Fatal(err)
	}
	reload()
	if tw := h.app.thread.selectedTwt(); tw == nil || tw.Hash != ch.Hash || h.app.thread.root != ch.Hash {
		t.Errorf("the thread pane shows %s at %+v, want %s", h.app.thread.root, tw, ch.Hash)
	}
}

func TestSearchFollowsEdits(t *testing.T) {
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(160, 40)
	ctx := context.Background()
	// reload installs a fresh index, as after a change, and delivers the
	// search refresh it asks for.
	reload := func() {
		t.Helper()
		ix, err := h.svc.BuildIndex()
		if err != nil {
			t.Fatal(err)
		}
		_, cmd := h.app.Update(indexMsg{ix: ix})
		for _, msg := range runCmd(cmd) {
			if m, ok := msg.(searchMsg); ok {
				h.app.Update(m)
			}
		}
	}
	results := func() []string {
		var out []string
		for _, tw := range h.app.search {
			out = append(out, tw.Text)
		}
		return out
	}
	ch, err := h.svc.Post(ctx, "zebra crosing")
	if err != nil {
		t.Fatal(err)
	}
	reload()
	h.app.Update(h.app.runSearch("zebra", false)())
	if got := results(); len(got) != 1 || h.app.view.kind != vSearch {
		t.Fatalf("search = %q (view %v)", got, h.app.view.kind)
	}
	ch, err = h.svc.Edit(ctx, ch.Hash, "zebra crossing", true)
	if err != nil {
		t.Fatal(err)
	}
	reload()
	if got := results(); len(got) != 1 || got[0] != "zebra crossing" {
		t.Fatalf("after the edit, search = %q", got)
	}
	if _, err := h.svc.Delete(ctx, ch.Hash); err != nil {
		t.Fatal(err)
	}
	reload()
	if got := results(); len(got) != 0 {
		t.Fatalf("after the delete, search = %q", got)
	}
	if !strings.Contains(ansi.Strip(h.app.View().Content), "No twts match") {
		t.Errorf("results list not rebuilt:\n%s", ansi.Strip(h.app.View().Content))
	}
}

func TestProfileHint(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(200, 48)
	hint := func() bool { return strings.Contains(ansi.Strip(h.app.hints()), "p profile") }
	// Someone else's twt on the timeline: the hint shows, and p opens the profile.
	if !hint() {
		t.Fatalf("no profile hint on someone else's twt: %q", ansi.Strip(h.app.hints()))
	}
	h.key("p")
	if h.app.view.kind != vFeed {
		t.Fatalf("p didn't open the profile (view %v)", h.app.view.kind)
	}
	// Already on that profile: no hint.
	if hint() {
		t.Errorf("profile hint shown on the author's own profile")
	}
	// Your own twt: no hint.
	h.key("7", "down")
	if hint() {
		t.Errorf("profile hint shown on your own twt")
	}
}

// More images on screen than one ensureMedia call may load must all load
// over later calls, not stay "loading" forever.
func TestEnsureMediaLoadsPastCap(t *testing.T) {
	defer func(n int) { maxMediaLoads = n }(maxMediaLoads)
	maxMediaLoads = 2
	h := newHarness(t, media.ProtoHalfBlock)
	h.size(120, 80)
	_ = h.app.View()

	var urls []string
	seen := map[string]bool{}
	for _, i := range h.app.list.visible() {
		var tw *store.Twt
		switch it := h.app.list.items[i].(type) {
		case twtItem:
			tw = it.t
		case convItem:
			tw = it.c.RootTwt
			if tw == nil {
				tw = it.c.Latest
			}
		}
		if tw == nil {
			continue
		}
		if u := avatarURL(h.app.ix.Feed(tw)); u != "" && !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	if len(urls) <= maxMediaLoads {
		t.Fatalf("need more than %d avatars on screen, got %d", maxMediaLoads, len(urls))
	}

	// One call starts exactly the cap; settle drives the later calls.
	msgs := runCmd(h.app.ensureMedia())
	if len(msgs) != maxMediaLoads {
		t.Fatalf("first call started %d loads, want %d", len(msgs), maxMediaLoads)
	}
	for _, msg := range msgs {
		h.app.Update(msg)
	}
	h.settle()
	for _, u := range urls {
		if _, ok := h.app.media.Loaded(u); !ok {
			t.Errorf("avatar %s never loaded", u)
		}
	}
}

// n on a selected profile starts a twt mentioning it; on a twt it doesn't.
func TestNewTwtMentionsSelectedProfile(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	h.key("6") // feeds
	var f *store.Feed
	for i := 0; i < 20; i++ {
		if p := h.app.listProfile(); p != nil && p.Kind == store.KindFollow {
			f = p
			break
		}
		h.key("down")
	}
	if f == nil {
		t.Fatal("no followed feed in the feeds view")
	}
	composerOpen := func() *composer {
		t.Helper()
		c, ok := h.app.overlays[len(h.app.overlays)-1].(*composer)
		if !ok {
			t.Fatalf("n didn't open the composer")
		}
		return c
	}
	full := "@<" + f.DisplayNick() + " " + f.URL + ">"

	h.key("n")
	c := composerOpen()
	if got := c.ta.Value(); got != "@"+f.DisplayNick()+" " {
		t.Errorf("composer starts with %q, want %q", got, "@"+f.DisplayNick()+" ")
	}
	if got := c.finalText(h.app); !strings.Contains(got, full) {
		t.Errorf("twt text %q lacks the mention %q", got, full)
	}

	// Typing, leaving and coming back keeps one mention, still in full.
	for _, r := range "hi" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.key("esc", "n")
	c = composerOpen()
	if got := c.finalText(h.app); strings.Count(got, f.URL) != 1 || !strings.Contains(got, full+" hi") {
		t.Errorf("reopened draft = %q, want one %q followed by the text", got, full)
	}
	h.key("esc")

	// The same from the focused preview of the profile, where f applies
	// to it too.
	h.app.draft = ""
	h.key("tab")
	if !h.app.previewFocused() {
		t.Fatalf("tab didn't focus the preview (focus %v)", h.app.focus)
	}
	if got := h.app.selectedFeed(); got == nil || got.URL != f.URL {
		t.Errorf("selected feed in the focused preview = %v, want %s", got, f.URL)
	}
	h.key("n")
	if got := composerOpen().ta.Value(); got != "@"+f.DisplayNick()+" " {
		t.Errorf("n in the preview started with %q, want %q", got, "@"+f.DisplayNick()+" ")
	}
	h.key("esc")

	// A twt selected: n just opens the draft.
	h.app.draft = ""
	h.key("1", "n")
	if got := composerOpen().ta.Value(); got != "" {
		t.Errorf("n on a twt started with %q, want nothing", got)
	}
}

// Only the new twt it became uses up the draft, not a reply or a branch
// sent meanwhile.
func TestDraftSurvivesAReply(t *testing.T) {
	h := newHarness(t, media.ProtoNone)
	h.size(160, 48)
	const draft = "half a thought"
	send := func(want composeMode, text string) {
		t.Helper()
		c, ok := h.app.overlays[len(h.app.overlays)-1].(*composer)
		if !ok || c.mode != want {
			t.Fatalf("the composer isn't open for %v", want)
		}
		c.ta.SetValue(text)
		if _, cmd := h.app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}); cmd == nil {
			t.Fatal("nothing was sent")
		}
	}
	h.key("n")
	h.app.overlays[0].(*composer).ta.SetValue(draft)
	h.key("esc", "r")
	send(composeReply, "a reply")
	if h.app.draft != draft {
		t.Errorf("after a reply the draft is %q", h.app.draft)
	}
	h.key("R")
	send(composeBranch, "a branch")
	if h.app.draft != draft {
		t.Errorf("after a branch the draft is %q", h.app.draft)
	}
	h.key("n")
	if got := h.app.overlays[0].(*composer).ta.Value(); got != draft {
		t.Errorf("n opens with %q", got)
	}
	send(composeNew, draft+", finished")
	if h.app.draft != "" {
		t.Errorf("after sending it the draft is %q", h.app.draft)
	}
}

// A text box hides its cursor while the terminal is out of focus, and shows
// it again when the focus is back, before anything is typed. A dialog that
// opened over it meanwhile doesn't keep it hidden.
func TestCursorReturnsWithFocus(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(a *App) tea.Cmd
	}{
		{"new twt", func(a *App) tea.Cmd { return a.openComposer(composeNew, nil, "", "") }},
		{"draft", func(a *App) tea.Cmd { return a.openComposer(composeNew, nil, "half a thought", "") }},
		{"prompt", func(a *App) tea.Cmd {
			return a.prompt("Search", "", "words", func(string) tea.Cmd { return nil })
		}},
		{"form", (*App).openMetaEditor},
		{"palette", (*App).openPalette},
	} {
		for _, covered := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s covered=%v", tc.name, covered), func(t *testing.T) {
				h := newHarness(t, media.ProtoNone)
				h.size(160, 48)
				tc.open(h.app)
				box := h.app.overlays[0]
				shown := box.View(h.app)
				h.app.Update(tea.BlurMsg{})
				if box.View(h.app) == shown {
					t.Fatal("the cursor shows while the terminal is out of focus")
				}
				if covered {
					h.app.confirm("Publish anyway?", "", "Publish anyway", func() tea.Cmd { return nil })
				}
				h.app.Update(tea.FocusMsg{})
				if got := box.View(h.app); got != shown {
					t.Errorf("the cursor didn't come back with the focus:\n%q\nwant\n%q", got, shown)
				}
			})
		}
	}
}

// The profile card's key hints are accented like the status bar's, and
// offer a mention on other people's profiles.
func TestProfileCardHints(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	var followed, own bool
	for _, f := range h.app.ix.Feeds {
		card := h.app.profileCard(f, 120, false)
		mention := strings.Contains(ansi.Strip(card), h.app.keys.Keys(ActNew)+" mention")
		switch f.Kind {
		case store.KindFollow:
			followed = true
			for _, act := range []Action{ActFollow, ActRename, ActNew} {
				if want := h.app.st.key.Render(h.app.keys.Keys(act)); !strings.Contains(card, want) {
					t.Errorf("card for %s lacks the accented key %q:\n%q", f.URL, want, card)
				}
			}
			if !mention {
				t.Errorf("card for %s lacks the mention hint:\n%s", f.URL, ansi.Strip(card))
			}
		case store.KindOwn:
			own = true
			if mention {
				t.Errorf("your own card offers a mention:\n%s", ansi.Strip(card))
			}
		}
	}
	if !followed || !own {
		t.Fatalf("fixtures lack a followed feed (%v) or your own (%v)", followed, own)
	}
}

// The palette's App section has About, which names the app, says what it
// is and shows the version with the build's commit.
func TestAbout(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	h.app.commit = "abc1234"
	var app []string
	for _, e := range h.app.paletteEntries() {
		if e.section == "App" {
			app = append(app, e.label)
		}
	}
	if want := "Keyboard shortcuts,About,Quit"; strings.Join(app, ",") != want {
		t.Errorf("App section = %v, want %s", app, want)
	}
	h.key("ctrl+p")
	for _, r := range "about" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.key("enter")
	if len(h.app.overlays) != 1 {
		t.Fatalf("overlays after running About = %d, want 1", len(h.app.overlays))
	}
	if _, ok := h.app.overlays[0].(*aboutOverlay); !ok {
		t.Fatalf("About opened %T", h.app.overlays[0])
	}
	s := h.dump("about")
	for _, want := range []string{"About", "twtxter", tagline, "Version test (abc1234)"} {
		if !strings.Contains(s, want) {
			t.Errorf("about box lacks %q:\n%s", want, s)
		}
	}
	h.key("esc")
	if len(h.app.overlays) != 0 {
		t.Errorf("a key didn't close About")
	}
}

func TestVersionLabel(t *testing.T) {
	if got := VersionLabel("0.1.0", ""); got != "0.1.0" {
		t.Errorf("without commit = %q", got)
	}
	if got := VersionLabel("0.1.0", "abc1234-dirty"); got != "0.1.0 (abc1234-dirty)" {
		t.Errorf("with commit = %q", got)
	}
}

// A theme picked in the palette is saved, so the next start uses it.
func TestPickedThemeSticks(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(cfgPath, h.app.cfg.Me, ""); err != nil {
		t.Fatal(err)
	}
	h.app.cfg.Path = cfgPath
	h.key("ctrl+p")
	for _, r := range "theme: gruvbox" {
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.key("enter")
	if h.app.theme.Name != "gruvbox" {
		t.Fatalf("theme = %q, want gruvbox", h.app.theme.Name)
	}
	cfg, _, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Theme != "gruvbox" {
		t.Errorf("saved theme = %q, want gruvbox", cfg.UI.Theme)
	}
	// A new session with that config starts with it.
	app := New(Options{Service: h.svc, Config: cfg, Paths: h.app.paths, Caps: h.app.media.Caps, Version: "test"})
	if app.theme.Name != "gruvbox" {
		t.Errorf("next start uses theme %q, want gruvbox", app.theme.Name)
	}
}

// Hiding or showing bots and bridges with B is saved, so the next start
// opens the same way.
func TestToggleBotsSticks(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteNew(cfgPath, h.app.cfg.Me, ""); err != nil {
		t.Fatal(err)
	}
	h.app.cfg.Path = cfgPath
	saved := func() bool {
		t.Helper()
		cfg, _, err := config.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.UI.HideBots
	}
	h.key("B")
	if !h.app.cfg.UI.HideBots {
		t.Fatal("B didn't hide bots")
	}
	if !saved() {
		t.Error("hide_bots not saved after B; want bots still hidden on the next start")
	}
	h.key("B")
	if saved() {
		t.Error("hide_bots still saved as true after B again; want bots shown on the next start")
	}
}

// The publish toast says it's your feed that was published, after a
// follow as after a post, and a plain publish names no change.
func TestPublishToasts(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	last := func() string {
		t.Helper()
		if len(h.app.toasts) == 0 {
			t.Fatal("no toast")
		}
		return h.app.toasts[len(h.app.toasts)-1].text
	}
	follow := core.Change{Action: "follow", Summary: "followed lyse"}
	for _, tc := range []struct {
		r    core.HookResult
		want string
	}{
		{core.HookResult{Change: follow, Duration: 1234 * time.Millisecond}, "Followed lyse · feed published in 1.2s"},
		{core.HookResult{Change: core.Change{Summary: "posted"}, Duration: time.Second}, "Posted · feed published in 1s"},
		{core.HookResult{Change: core.Change{Summary: republish}, Duration: time.Second}, "Feed published in 1s"},
		{core.HookResult{Change: follow, Err: fmt.Errorf("exit status 1")}, "Followed lyse locally, but publishing your feed failed: exit status 1"},
		{core.HookResult{Change: core.Change{Summary: republish}, Err: fmt.Errorf("exit status 1")}, "Publishing your feed failed: exit status 1"},
		{core.HookResult{Change: core.Change{Summary: republish}, Skipped: true}, "No publish hook configured ([publish] hook)"},
	} {
		h.app.hooksRunning++
		h.app.onHook(tc.r)
		if got := last(); !strings.HasPrefix(got, tc.want) {
			t.Errorf("toast = %q, want it to start with %q", got, tc.want)
		}
	}
}

// A feed whose Gemini capsule changed certificates is flagged in Feeds, and
// its menu shows both fingerprints before trusting the new one.
func TestReviewChangedCertificate(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(140, 50)
	st := h.svc.Store
	f, err := st.FeedByURL(h.fx.URL("lyse"))
	if err != nil {
		t.Fatal(err)
	}
	const server = "lyse.example:1965"
	trusted, changed := strings.Repeat("aaaa", 16), strings.Repeat("bbbb", 15)+"cdef"
	year := time.Now().Add(365 * 24 * time.Hour)
	_ = st.TrustPin(server, trusted, year)
	_ = st.ChangedPin(server, changed, year)
	_ = st.RecordFetch(f.ID, store.FetchState{Error: "the certificate of lyse.example changed since you first connected", CertChange: server, NextFetch: year})
	ix, err := h.svc.BuildIndex()
	if err != nil {
		t.Fatal(err)
	}
	h.app.Update(indexMsg{ix: ix})
	h.key("6")
	if s := h.screen(); !strings.Contains(s, "certificate changed · ⏎ to review") {
		t.Errorf("feeds list doesn't flag the change:\n%s", s)
	}

	h.app.overlays = nil
	h.app.feedMenu(h.app.ix.Feeds[f.ID])
	menu := ansi.Strip(h.app.overlays[0].View(h.app))
	if !strings.Contains(menu, "Review the new certificate of lyse.example") {
		t.Fatalf("menu:\n%s", menu)
	}
	h.key("2")
	dialog := ansi.Strip(h.app.overlays[len(h.app.overlays)-1].View(h.app))
	for _, want := range []string{"Certificate changed", "aaaa aaaa aaaa aaaa aaaa aaaa aaaa aaaa", "bbbb bbbb bbbb bbbb bbbb bbbb bbbb cdef", "Trust"} {
		if !strings.Contains(dialog, want) {
			t.Errorf("dialog lacks %q:\n%s", want, dialog)
		}
	}
	h.app.syncing = true // trusting starts a sync; keep this test offline
	h.key("y")
	if fp, _, _ := st.Pin(server); fp != changed {
		t.Errorf("pin after trusting = %q", fp)
	}
	if f, _ = st.FeedByID(f.ID); f.CertChange != "" || !f.NextFetch.IsZero() {
		t.Errorf("feed after trusting: CertChange=%q next=%v", f.CertChange, f.NextFetch)
	}
}

// N renames a followed feed: the prompt offers the current name and hints
// at the feed's own nick, and the new name is written to your follow line.
func TestRenameFollowedFeed(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(140, 50)
	f, err := h.svc.Store.FeedByURL(h.fx.URL("lyse"))
	if err != nil {
		t.Fatal(err)
	}
	f = h.app.ix.Feeds[f.ID]
	h.app.overlays = nil
	h.app.renameFeed(f)
	p, ok := h.app.overlays[len(h.app.overlays)-1].(*promptOverlay)
	if !ok || p.input.Value() != f.DisplayNick() || !strings.Contains(ansi.Strip(p.View(h.app)), "Rename "+f.DisplayNick()) {
		t.Fatalf("prompt: %+v", h.app.overlays)
	}
	p.input.SetValue("lyse the photographer")
	_, cmd := p.Update(h.app, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("no change command")
	}
	if msg, ok := cmd().(changeMsg); !ok || msg.err != nil {
		t.Fatalf("rename: %+v", msg)
	}
	feed, _ := os.ReadFile(h.svc.Cfg.Me.FeedFile)
	if !strings.Contains(string(feed), "# follow = lyse_the_photographer "+f.URL) {
		t.Errorf("follow line not renamed:\n%s", feed)
	}

	// Feeds you don't follow have no name of your own.
	for _, other := range h.app.ix.Feeds {
		if other.Kind == store.KindPeek {
			h.app.overlays = nil
			h.app.renameFeed(other)
			if len(h.app.overlays) != 0 {
				t.Errorf("rename offered for a peek feed")
			}
			break
		}
	}
}

// An avatar already loaded at one size and then shown at another (a
// profile card) is uploaded right after the frame that needs it, not at
// the next key press or clock tick.
func TestKittyUploadFollowsFrame(t *testing.T) {
	h := newHarness(t, media.ProtoKitty)
	h.size(160, 48)
	h.screen() // load the avatars on screen
	h.app.Update(mediaWakeMsg{})
	select {
	case <-h.app.media.Wake():
	default:
	}
	if h.app.media.HasPending() {
		t.Fatal("uploads pending before the test")
	}
	h.key("6", "down") // a feed: its profile card has a larger avatar
	before := strings.Count(h.app.View().Content, "\U0010EEEE")
	if !h.app.media.HasPending() {
		t.Fatal("the profile card queued no upload; the test no longer exercises it")
	}
	select {
	case <-h.app.media.Wake():
	case <-time.After(time.Second):
		t.Fatal("a frame queued an upload and nothing woke to send it")
	}
	h.app.Update(mediaWakeMsg{})
	if h.app.media.HasPending() {
		t.Error("the wake-up didn't flush the upload")
	}
	// The card shows the uploaded image now, not the half-blocks it was
	// first drawn (and cached) with: more cells are Kitty placeholders.
	if after := strings.Count(h.app.View().Content, "\U0010EEEE"); after <= before {
		t.Errorf("Kitty placeholder cells %d → %d: the card still shows half-blocks", before, after)
	}
}

// Hiding or showing the sidebar is remembered: the next start opens the
// same way.
func TestSidebarToggleRemembered(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	restart := func() *App {
		return New(Options{Service: h.svc, Config: h.app.cfg, Paths: h.app.paths, Caps: media.Caps{Term: "test"}, Version: "test"})
	}
	if restart().sideHidden {
		t.Fatal("sidebar hidden on a first start")
	}
	h.key("ctrl+b")
	if !h.app.sideHidden {
		t.Fatal("ctrl+b didn't hide the sidebar")
	}
	if !restart().sideHidden {
		t.Error("sidebar shown again after a restart; want it still hidden")
	}
	h.key("ctrl+b")
	if restart().sideHidden {
		t.Error("sidebar hidden after a restart; want it shown again")
	}
}

// A followed feed that can't be fetched is dimmed in the sidebar, with no
// ⚠, in every theme and appearance: a custom theme without a faint color
// too.
func TestSidebarDimsFailingFeed(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.size(160, 48)
	st := h.svc.Store
	bad, err := st.FeedByURL(h.fx.URL("lyse"))
	if err != nil {
		t.Fatal(err)
	}
	good, err := st.FeedByURL(h.fx.URL("movq"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.RecordFetch(bad.ID, store.FetchState{Error: "connection refused", NextFetch: time.Now().Add(time.Hour)})
	ix, err := h.svc.BuildIndex()
	if err != nil {
		t.Fatal(err)
	}
	h.app.Update(indexMsg{ix: ix})
	dir := h.app.paths.ThemesDir
	if err := os.WriteFile(filepath.Join(dir, "nofaint.toml"), []byte("[dark]\nfaint = \"none\"\n[light]\nfaint = \"none\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	row := func(side, nick string) string {
		for _, l := range strings.Split(side, "\n") {
			if strings.Contains(ansi.Strip(l), "● "+nick) {
				return l
			}
		}
		t.Fatalf("no sidebar row for %s:\n%s", nick, ansi.Strip(side))
		return ""
	}
	for _, name := range theme.Names(dir) {
		th, err := theme.Load(name, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, dark := range []bool{true, false} {
			h.app.theme, h.app.dark = th, dark
			h.app.applyTheme()
			s := h.app.st
			if s.faint.Render("x") == "x" || s.faint.Render("x") == s.text.Render("x") {
				t.Errorf("%s (dark=%v): faint doesn't dim", name, dark)
			}
			side := h.app.renderSidebar(40, 48, false, false)
			b := row(side, bad.DisplayNick())
			if strings.Contains(b, "⚠") {
				t.Errorf("%s (dark=%v): failing feed has a ⚠: %q", name, dark, b)
			}
			if !strings.Contains(b, s.faint.Render("●")+" "+s.faint.Render(bad.DisplayNick())) {
				t.Errorf("%s (dark=%v): failing feed isn't dimmed: %q", name, dark, b)
			}
			g := row(side, good.DisplayNick())
			if !strings.Contains(g, s.author(good.URL).Render("●")+" "+s.text.Render(good.DisplayNick())) {
				t.Errorf("%s (dark=%v): healthy feed is dimmed: %q", name, dark, g)
			}
		}
	}
}

func TestRelTime(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		ago  time.Duration
		want string
	}{
		{0, "now"},
		{59 * time.Second, "now"},
		{time.Minute, "1m"},
		{2 * time.Hour, "2h"},
		{5 * 24 * time.Hour, "5d"},
		{30 * 24 * time.Hour, "Nov 13"},
		// The interface's clock is up to a tick behind a twt just posted
		// or a sync just finished.
		{-time.Second, "now"},
		{-30 * time.Second, "now"},
		{-59 * time.Second, "now"},
		{-time.Minute, "Dec 13 12:01"},
		{-48 * time.Hour, "Dec 15 12:00"},
	} {
		if got := relTime(now.Add(-tc.ago), now); got != tc.want {
			t.Errorf("relTime %v ago = %q, want %q", tc.ago, got, tc.want)
		}
	}
}
