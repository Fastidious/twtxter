package ui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/fetch"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// First-run setup, and restoring a missing feed file.
//
// Setup takes two steps. The first asks where your feed is published and
// where to keep it, then looks for it: an existing local file is used as
// is, otherwise the feed published at the URL is fetched. Only a clean
// "not found" offers a new feed straight away. When the URL couldn't be
// read, a new feed takes ctrl+n, since publishing it would replace
// whatever is there. The second step shows what was found and asks for
// your nick (taken from the feed) and publish command.
//
// Restoring is the same search for a configuration whose feed file is
// missing, ending in a confirmation instead of the second step.

type setupStep int

const (
	stepWhere    setupStep = iota // public URL and local file
	stepChecking                  // looking for the feed
	stepProblem                   // no usable feed found
	stepYou                       // nick and publish command
	stepRestore                   // restoring a missing feed file: confirm
)

// feedSource is where the feed being set up comes from.
type feedSource int

const (
	srcPublished feedSource = iota // fetched from the public URL
	srcLocal                       // the local file already exists
	srcNew                         // a new, empty feed
)

const setupWidth = 74

// maxArchives bounds the archives fetched along a feed's "prev" chain.
const maxArchives = 100

// checkedMsg is the outcome of looking for the feed.
type checkedMsg struct {
	gen   int
	local *twtxt.Feed    // the local file, when it exists
	err   error          // the local file exists but can't be read
	pub   core.Published // otherwise, what the public URL holds

	archives []core.Archive // the published feed's archives ("# prev")
	archErr  error          // why the chain of archives stopped early
}

type setupTickMsg struct{}

type setupModel struct {
	paths   config.Paths
	version string
	// restore, when set, is a complete configuration whose feed file is
	// missing: the model only brings the file back (or starts a new feed).
	restore *config.Config

	st    *styles
	dark  bool
	w, h  int
	step  setupStep
	where *form // step 1
	you   *form // step 2

	url, file    string // as entered in step 1 (file absolute)
	src          feedSource
	feed         *twtxt.Feed    // the feed found; nil for a new one
	body         []byte         // the published feed as fetched (srcPublished)
	archives     []core.Archive // its archives, to store next to it
	archErr      error          // why its chain of archives stopped early
	nickFromFeed bool           // step 2's nick came from the feed's "# nick"
	pub          core.Published // the last fetch, for the problem screen
	gen          int            // tells the current check from cancelled ones
	cancel       context.CancelFunc
	frame        int // spinner frame
	ticking      bool

	result *config.Config
	notes  []string
	err    error
}

// RunSetup shows the first-run wizard and writes the config file, and your
// feed file when it's imported or new. It returns a nil config if the user
// cancelled.
func RunSetup(paths config.Paths, version string) (*config.Config, []string, error) {
	m := newSetup(paths, version, nil)
	if _, err := tea.NewProgram(m).Run(); err != nil {
		return nil, nil, err
	}
	m.stopCheck()
	return m.result, m.notes, m.err
}

// RunRecover brings back the missing feed file of cfg from its public URL,
// or starts a new feed when nothing is published there. ok is false if the
// user gave up.
func RunRecover(cfg *config.Config, version string) (notes []string, ok bool, err error) {
	m := newSetup(config.Paths{ConfigFile: cfg.Path}, version, cfg)
	if _, err := tea.NewProgram(m).Run(); err != nil {
		return nil, false, err
	}
	m.stopCheck()
	return m.notes, m.result != nil, m.err
}

func newSetup(paths config.Paths, version string, restore *config.Config) *setupModel {
	m := &setupModel{paths: paths, version: version, restore: restore, dark: true}
	if restore != nil {
		m.url, m.file = restore.Me.URL, restore.Me.FeedFile
	}
	m.restyle()
	return m
}

// restyle builds the styles and forms for the terminal's background,
// keeping what was typed.
func (m *setupModel) restyle() {
	th := theme.Builtins["twtxter"]
	p := th.Dark
	if !m.dark {
		p = th.Light
	}
	m.st = newStyles(p)
	m.where = carry(m.where, m.buildWhere())
	if m.you != nil {
		m.you = carry(m.you, m.buildYou("", ""))
	}
}

// carry moves the values, focus and error of old (a form with the same
// fields) into fm.
func carry(old, fm *form) *form {
	if old != nil {
		for i, f := range old.fields {
			if i < len(fm.fields) {
				fm.fields[i].input.SetValue(f.value())
			}
		}
		fm.cur, fm.err = old.cur, old.err
	}
	fm.start()
	return fm
}

func (m *setupModel) buildWhere() *form {
	home, _ := os.UserHomeDir()
	defFile := filepath.Join(home, "twtxt", "twtxt.txt")
	fm := &form{st: m.st, title: "Welcome to twtxter", width: setupWidth}
	fm.intro = "twtxt is a decentralised microblog made of plain text files. Let's set up yours. You can change all of this later in " + shortPath(m.paths.ConfigFile) + "."
	fm.addInput("Your feed's public URL", "Where people fetch your twtxt.txt, e.g. https://example.com/twtxt.txt. If you already publish a feed there, twtxter imports it. It's also the base for your twt hashes, so pick the one you'll keep.", "https://example.com/twtxt.txt", "")
	fm.addInput("Local feed file", "twtxter edits this file and publishes from it. Keep it in a folder of its own (like the default). If it already exists, twtxter uses it as is.", defFile, shortPath(defFile))
	fm.footer = "↑↓ or ⇥/⇧⇥ move between fields · enter continue · esc cancel"
	fm.submit = m.submitWhere
	return fm
}

func (m *setupModel) buildYou(nick, hook string) *form {
	fm := &form{st: m.st, title: "Your feed", width: setupWidth}
	fm.intro = m.foundText()
	nickHint := "How you'd like to be called."
	if m.nickFromFeed {
		nickHint = "From your feed's # nick. How you'd like to be called."
	}
	fm.addInput("Your nick", nickHint, "nick", nick)
	fm.addInput("Publish command (optional)", "Runs after every change to upload your feed, e.g. rsync -az \"$TWTXTER_FEED_FILE\" me@host:/var/www/twtxt.txt  —  or a git commit && push.", "rsync -az \"$TWTXTER_FEED_FILE\" me@host:/var/www/twtxt.txt", hook)
	fm.footer = "↑↓ or ⇥/⇧⇥ move between fields · enter save · esc back"
	fm.submit = m.submitYou
	return fm
}

func (m *setupModel) submitWhere(v []string) (tea.Cmd, string) {
	u, file := v[0], config.ExpandHome(v[1])
	switch {
	case !fetch.Supported(u):
		return nil, "The feed URL must start with https:// (or http://, gemini://, gopher://)"
	case file == "":
		return nil, "Please choose where to keep your feed file"
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err.Error()
	}
	if st, err := os.Stat(abs); err == nil && st.IsDir() {
		return nil, shortPath(abs) + " is a folder: name the file in it, e.g. twtxt.txt"
	}
	m.url, m.file = u, abs
	return m.startCheck(), ""
}

// startCheck looks for the feed in the background.
func (m *setupModel) startCheck() tea.Cmd {
	m.stopCheck()
	m.gen++
	gen, u, file := m.gen, m.url, m.file
	ua := twtxt.AnonymousUserAgent(m.version)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.cancel = cancel
	m.step = stepChecking
	return tea.Batch(func() tea.Msg {
		defer cancel()
		return checkFeed(ctx, gen, u, file, ua)
	}, m.tick())
}

func (m *setupModel) stopCheck() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
}

func (m *setupModel) tick() tea.Cmd {
	if m.ticking {
		return nil
	}
	m.ticking = true
	return tea.Tick(90*time.Millisecond, func(time.Time) tea.Msg { return setupTickMsg{} })
}

// checkFeed looks for the feed: the local file when it exists, else the
// one published at u, with its archives.
func checkFeed(ctx context.Context, gen int, u, file, ua string) checkedMsg {
	msg := checkedMsg{gen: gen}
	b, err := os.ReadFile(file)
	switch {
	case err == nil:
		msg.local = twtxt.ParseBytes(b)
		return msg
	case !errors.Is(err, os.ErrNotExist):
		msg.err = err
		return msg
	}
	f := fetch.New(20*time.Second, config.Default().Sync.MaxFeedBytes)
	msg.pub = core.FetchPublished(ctx, f, u, ua)
	if msg.pub.State == core.Found {
		msg.archives, msg.archErr = core.FetchArchives(ctx, f, u, msg.pub.Feed, ua, maxArchives)
	}
	return msg
}

func (m *setupModel) onChecked(msg checkedMsg) tea.Cmd {
	if msg.gen != m.gen || m.step != stepChecking {
		return nil // cancelled
	}
	m.cancel = nil
	switch {
	case msg.err != nil:
		if m.restore != nil {
			m.err = msg.err
			return tea.Quit
		}
		m.step = stepWhere
		m.where.err = "Can't read " + shortPath(m.file) + ": " + msg.err.Error()
		return nil
	case msg.local != nil:
		m.src, m.feed, m.body = srcLocal, msg.local, nil
		m.archives, m.archErr = nil, nil
		if m.restore != nil { // it's back
			m.result = m.restore
			return tea.Quit
		}
		m.toYou()
		return nil
	case msg.pub.State == core.Found:
		m.src, m.feed, m.body = srcPublished, msg.pub.Feed, msg.pub.Body
		m.archives, m.archErr = msg.archives, msg.archErr
		if m.restore != nil {
			m.step = stepRestore
			return nil
		}
		m.toYou()
		return nil
	}
	m.pub = msg.pub
	m.step = stepProblem
	return nil
}

// startNew goes on with a new, empty feed.
func (m *setupModel) startNew() tea.Cmd {
	m.src, m.feed, m.body = srcNew, nil, nil
	m.archives, m.archErr = nil, nil
	if m.restore != nil {
		return m.finishRestore()
	}
	m.toYou()
	return nil
}

// toYou shows step 2, with the nick taken from the feed found.
func (m *setupModel) toYou() {
	nick, hook := os.Getenv("USER"), ""
	if m.you != nil {
		nick, hook = m.you.fields[0].value(), m.you.fields[1].value()
	}
	m.nickFromFeed = false
	if m.feed != nil {
		if n := m.feed.Meta.Nick(); n != "" && !strings.ContainsAny(n, " \t") {
			nick, m.nickFromFeed = n, true
		}
	}
	m.you = m.buildYou(nick, hook)
	m.you.start()
	m.step = stepYou
}

// back returns to step 1, or gives up restoring.
func (m *setupModel) back() tea.Cmd {
	if m.restore != nil {
		return tea.Quit
	}
	m.step = stepWhere
	m.where.err = ""
	return nil
}

func (m *setupModel) submitYou(v []string) (tea.Cmd, string) {
	nick, hook := v[0], v[1]
	if nick == "" || strings.ContainsAny(nick, " \t") {
		return nil, "Please choose a nick without spaces"
	}
	var note string
	switch m.src {
	case srcPublished:
		if err := writeArchives(m.file, m.archives); err != nil {
			return nil, err.Error()
		}
		if err := createFile(m.file, m.body); err != nil {
			return nil, createError(m.file, err)
		}
		note = "Imported your published feed: " + counts(m.feed) + archiveSummary(m.archives)
	case srcLocal:
		note = "Using your feed at " + shortPath(m.file) + ": " + counts(m.feed)
	default:
		if err := createFile(m.file, newFeed(nick, m.url)); err != nil {
			return nil, createError(m.file, err)
		}
		note = "Created " + shortPath(m.file)
	}
	if err := config.WriteNew(m.paths.ConfigFile, config.Me{Nick: nick, URL: m.url, FeedFile: shortPath(m.file)}, hook); err != nil {
		return nil, err.Error()
	}
	cfg, _, err := config.Load(m.paths.ConfigFile)
	if err != nil {
		return nil, err.Error()
	}
	cfg.Me.FeedFile = m.file
	m.notes = append(m.notes, note)
	m.result = cfg
	return tea.Quit, ""
}

// finishRestore writes the feed found (or a new one) where the
// configuration expects it.
func (m *setupModel) finishRestore() tea.Cmd {
	cfg := m.restore
	b, note := m.body, "Restored your feed from "+m.url+": "+counts(m.feed)+archiveSummary(m.archives)
	if m.src == srcNew {
		b, note = newFeed(cfg.Me.Nick, cfg.Me.URL), "Created "+shortPath(m.file)+", a new feed"
	}
	if err := writeArchives(m.file, m.archives); err != nil {
		m.err = err
		return tea.Quit
	}
	switch err := createFile(m.file, b); {
	case errors.Is(err, os.ErrExist):
		note = "" // it's back: use it
	case err != nil:
		m.err = err
		return tea.Quit
	}
	if note != "" {
		m.notes = append(m.notes, note)
	}
	m.result = cfg
	return tea.Quit
}

// createFile writes a new file, never replacing one.
func createFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

func createError(path string, err error) string {
	if errors.Is(err, os.ErrExist) {
		return shortPath(path) + " appeared in the meantime: press esc, then enter, to use it"
	}
	return err.Error()
}

// writeArchives stores a feed's archives where its "prev" chain names them,
// next to feedFile, keeping any file already there.
func writeArchives(feedFile string, arcs []core.Archive) error {
	dir := filepath.Dir(feedFile)
	for _, a := range arcs {
		err := createFile(filepath.Join(dir, filepath.FromSlash(a.Name)), a.Body)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

// archiveSummary continues counts: ", and 2 archives with 1900 older twts".
func archiveSummary(arcs []core.Archive) string {
	if len(arcs) == 0 {
		return ""
	}
	n := 0
	for _, a := range arcs {
		n += a.Twts
	}
	return fmt.Sprintf(", and %d %s with %d older %s", len(arcs), plural(len(arcs), "archive", "archives"), n, plural(n, "twt", "twts"))
}

// archiveNote explains archives that couldn't be fetched.
func (m *setupModel) archiveNote() string {
	if m.archErr == nil {
		return ""
	}
	return "One of its archives couldn't be fetched (" + m.archErr.Error() + "): that one and any older ones stay on your server only."
}

// newFeed is the file a new feed starts as.
func newFeed(nick, u string) []byte {
	ff := twtxt.LoadFeedFile([]byte("# twtxt feed of " + nick + " — https://twtxt.dev\n"))
	ff.SetField("nick", nick)
	ff.SetField("url", u)
	return ff.Bytes()
}

// counts summarises a feed: "1234 twts, 56 follows".
func counts(f *twtxt.Feed) string {
	if f == nil {
		return "empty"
	}
	n, k := len(f.Twts), len(f.Meta.Follows())
	return fmt.Sprintf("%d %s, %d %s", n, plural(n, "twt", "twts"), k, plural(k, "follow", "follows"))
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}

// foundText is step 2's introduction: what the feed is.
func (m *setupModel) foundText() string {
	file := shortPath(m.file)
	var s string
	switch m.src {
	case srcPublished:
		s = fmt.Sprintf("✓ Found your feed at %s: %s%s. twtxter keeps a copy in %s and publishes from it.", hostOf(m.url), counts(m.feed), archiveSummary(m.archives), file)
		if note := m.archiveNote(); note != "" {
			s += "\n\n" + note
		}
	case srcLocal:
		s = fmt.Sprintf("✓ Using %s: %s. twtxter edits it and publishes from it.", file, counts(m.feed))
	default:
		s = fmt.Sprintf("Starting a new feed in %s.", file)
	}
	if note := m.urlNote(); note != "" {
		s += "\n\n" + note
	}
	return s
}

// urlNote points out a feed whose "# url" isn't the URL entered: twt
// hashes use its first "# url", not the address it's fetched from.
func (m *setupModel) urlNote() string {
	if m.feed == nil {
		return ""
	}
	urls := m.feed.Meta.URLs()
	if len(urls) == 0 {
		return ""
	}
	for _, u := range urls {
		if twtxt.SameFeedURL(u, m.url) {
			return ""
		}
	}
	return "Your feed gives its URL as " + urls[0] + ", and twt hashes use that one."
}

func (m *setupModel) title() string {
	if m.restore != nil {
		return "Your feed file is missing"
	}
	return "Welcome to twtxter"
}

// problemText explains why no feed was found, and what a new one means.
func (m *setupModel) problemText() (text, keys string) {
	file, why := shortPath(m.file), ""
	if err := m.pub.Err; err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the sentence names the URL already
		}
		why = err.Error()
	}
	back := "esc change the URL"
	if m.restore != nil {
		back = "esc quit"
	}
	if m.pub.State == core.Missing {
		text = fmt.Sprintf("Nothing is published at %s yet (%s).\n\nStart a new feed? twtxter creates it in %s, and your publish command puts it at that URL.", m.url, why, file)
		if m.restore != nil {
			text = fmt.Sprintf("%s is missing, and nothing is published at %s (%s).\n\nStart a new, empty feed in %s?", file, m.url, why, file)
		}
		return text, "enter start a new feed · " + back
	}
	text = fmt.Sprintf("Couldn't fetch %s: %s.\n\nIf you already publish a feed there, twtxter needs a copy of it first: a new feed would replace it the first time you publish.", m.url, why)
	if m.restore != nil {
		text = fmt.Sprintf("%s is missing, and twtxter couldn't fetch your published feed from %s: %s.\n\nA new feed would replace the published one the first time you publish.", file, m.url, why)
	}
	return text, "enter try again · ctrl+n start a new feed anyway · " + back
}

func (m *setupModel) Init() tea.Cmd {
	if m.restore != nil {
		return tea.Batch(tea.RequestBackgroundColor, m.startCheck())
	}
	return tea.RequestBackgroundColor
}

func (m *setupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tea.BackgroundColorMsg:
		if d := msg.IsDark(); d != m.dark {
			m.dark = d
			m.restyle()
		}
		return m, nil
	case checkedMsg:
		return m, m.onChecked(msg)
	case setupTickMsg:
		m.ticking = false
		if m.step != stepChecking {
			return m, nil
		}
		m.frame++
		return m, m.tick()
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.stopCheck()
			return m, tea.Quit
		}
		return m, m.key(msg)
	}
	// Anything else (cursor blinks) goes to the form on screen.
	var cmd tea.Cmd
	switch m.step {
	case stepWhere:
		_, cmd = m.where.update(msg)
	case stepYou:
		_, cmd = m.you.update(msg)
	}
	return m, cmd
}

func (m *setupModel) key(k tea.KeyPressMsg) tea.Cmd {
	switch m.step {
	case stepWhere:
		done, cmd := m.where.update(k)
		if done && cmd == nil {
			return tea.Quit // esc: setup cancelled
		}
		return cmd
	case stepChecking:
		if k.String() == "esc" {
			m.stopCheck()
			m.gen++
			return m.back()
		}
	case stepProblem:
		switch k.String() {
		case "enter":
			if m.pub.State == core.Missing {
				return m.startNew()
			}
			return m.startCheck()
		case "ctrl+n":
			return m.startNew()
		case "esc":
			return m.back()
		}
	case stepYou:
		if k.String() == "esc" {
			return m.back()
		}
		_, cmd := m.you.update(k)
		return cmd
	case stepRestore:
		switch k.String() {
		case "enter":
			return m.finishRestore()
		case "esc":
			return tea.Quit
		}
	}
	return nil
}

func (m *setupModel) View() tea.View {
	v := tea.NewView(lipgloss.Place(max(m.w, 1), max(m.h, 1), lipgloss.Center, lipgloss.Center, m.render()))
	v.AltScreen = true
	return v
}

func (m *setupModel) render() string {
	st := m.st
	// Text, then a blank line before the key hints.
	para := func(text string) string {
		return strings.Join(wrapStyled(st.muted, text, setupWidth-4), "\n") + "\n"
	}
	switch m.step {
	case stepYou:
		return m.you.view()
	case stepChecking:
		body := st.accent.Render(spinFrames[m.frame%len(spinFrames)]) + " " + st.muted.Render("Looking for your feed at "+hostOf(m.url)+"…")
		keys := "esc back"
		if m.restore != nil {
			keys = "esc quit"
		}
		return modalWith(st, m.title(), body+"\n", keys, setupWidth)
	case stepProblem:
		text, keys := m.problemText()
		return modalWith(st, m.title(), para(text), keys, setupWidth)
	case stepRestore:
		text := fmt.Sprintf("%s is missing.\n\n✓ Found your published feed at %s: %s%s.\n\nSave it as %s?", shortPath(m.file), hostOf(m.url), counts(m.feed), archiveSummary(m.archives), shortPath(m.file))
		if note := m.archiveNote(); note != "" {
			text += "\n\n" + note
		}
		return modalWith(st, m.title(), para(text), "enter restore it · esc quit", setupWidth)
	}
	return m.where.view()
}
