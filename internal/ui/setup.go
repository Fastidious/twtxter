package ui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// First-run setup, and restoring a missing feed file.
//
// It starts by asking where your feed is: in a file here, or on a pod. A
// pod is connected to (see connect.go), and that's all. A file takes two
// more steps. The first asks where your feed is published and
// where to keep it, then looks for it: an existing local file is used as
// is, otherwise the feed published at the URL is fetched. Only a clean
// "not found" offers a new feed straight away. When the URL couldn't be
// read, a new feed takes ctrl+n, since publishing it would replace
// whatever is there. The second step shows what was found and asks for
// your nick (taken from the feed) and publish command.
//
// When the original twtxt client's configuration is around, its URL, nick
// and publish command fill in the forms, its follows are offered before
// the second step, and when the published feed can't be fetched, its
// local feed file can be copied instead.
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
	stepFollows                   // follow the feeds the twtxt client follows?
	stepStart                     // a feed of your own, or a pod's?
	stepConnect                   // connecting to a pod
	stepRefused                   // the feed is on a pod, or another account's
)

// feedSource is where the feed being set up comes from.
type feedSource int

const (
	srcPublished feedSource = iota // fetched from the public URL
	srcLocal                       // the local file already exists
	srcNew                         // a new, empty feed
	srcCopied                      // copied from the twtxt client's feed file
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

	// copy is the twtxt client's feed file, read when the published feed
	// wasn't found.
	copy     *twtxt.Feed
	copyBody []byte

	onPod *core.PodFeedError // the feed, or the local file's, is on a pod
}

type setupTickMsg struct{}

type setupModel struct {
	paths   config.Paths
	version string
	// restore, when set, is a complete configuration whose feed file is
	// missing: the model only brings the file back (or starts a new feed).
	restore *config.Config
	giveUp  string // what esc does then

	st    *styles
	dark  bool
	w, h  int
	step  setupStep
	where *form // step 1
	you   *form // step 2

	url, file string // as entered in step 1 (file absolute)
	src       feedSource
	feed      *twtxt.Feed    // the feed found; nil for a new one
	body      []byte         // the feed as fetched or copied (srcPublished, srcCopied)
	archives  []core.Archive // its archives, to store next to it
	archErr   error          // why its chain of archives stopped early
	nickFrom  string         // where step 2's nick came from: "feed", "twtxt" or ""
	hookFrom  bool           // step 2's publish command came from twtxt's post_tweet_hook
	pub       core.Published // the last fetch, for the problem screen
	gen       int            // tells the current check from cancelled ones
	cancel    context.CancelFunc
	frame     int // spinner frame
	ticking   bool

	// other is the twtxt client's configuration, when there is one.
	other    *core.OtherClient
	copyFeed *twtxt.Feed    // its feed file, offered when the published feed isn't found
	copyBody []byte         // the same, as read
	offer    []twtxt.Follow // the feeds it follows that the feed found doesn't
	takeThem bool           // the user chose to follow them

	choose   bool               // it starts at stepStart
	onPod    bool               // the choice there
	conn     *connector         // stepConnect
	opts     SetupOptions       // what's known already
	refused  *core.PodFeedError // stepRefused: the feed is on a pod
	inUse    error              // stepRefused: another account here has it
	freeFile string             // a feed file to suggest instead of the one refused

	added  config.Account // the one set up
	result *config.Config
	notes  []string
	err    error
}

// SetupOptions is what the setup knows beforehand.
type SetupOptions struct {
	Local    bool             // only a local feed: other accounts are here already
	OnPod    bool             // start at "On a pod"
	Note     string           // why there's no account to open
	Accounts []config.Account // those there are: feeds can't share anything
	Check    core.PodCheck    // tells feeds that are on a pod
}

// RunSetup shows the first-run wizard and writes the config file, and your
// feed file when it's imported or new. ok is false if the user cancelled.
func RunSetup(paths config.Paths, version string, o SetupOptions) (added config.Account, notes []string, ok bool, err error) {
	var other *core.OtherClient
	if !slices.ContainsFunc(o.Accounts, config.Account.Local) {
		other = core.FindOtherClient() // else it was offered already
	}
	m := newSetup(paths, version, nil, other)
	m.begin(o)
	if _, err := tea.NewProgram(m).Run(); err != nil {
		return added, nil, false, err
	}
	m.stopCheck()
	return m.added, m.notes, m.result != nil && m.err == nil, m.err
}

// begin puts the wizard at its first step.
func (m *setupModel) begin(o SetupOptions) {
	m.opts = o
	if !o.Local {
		m.step, m.choose = stepStart, true
		m.onPod = o.OnPod
	}
	m.where = m.buildWhere()
	m.where.start()
}

// RunRecover brings back the missing feed file of cfg from its public URL,
// or starts a new feed when nothing is published there. ok is false if the
// user gave up: others says that there's another account to open then.
func RunRecover(cfg *config.Config, version string, others bool) (notes []string, ok bool, err error) {
	m := newSetup(config.Paths{ConfigFile: cfg.Path}, version, cfg, nil)
	if others {
		m.giveUp = "esc open another account"
	}
	if _, err := tea.NewProgram(m).Run(); err != nil {
		return nil, false, err
	}
	m.stopCheck()
	return m.notes, m.result != nil, m.err
}

func newSetup(paths config.Paths, version string, restore *config.Config, other *core.OtherClient) *setupModel {
	m := &setupModel{paths: paths, version: version, restore: restore, giveUp: "esc quit", other: other, dark: true}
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
	if m.conn != nil {
		m.conn.st = m.st
		if m.conn.step == connectAddress {
			old := m.conn.form
			m.conn.build("", "")
			m.conn.form = carry(old, m.conn.form)
		}
	}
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
	fm := &form{st: m.st, title: m.title(), width: setupWidth}
	fm.intro = "twtxt is a decentralised microblog made of plain text files. Let's set up yours. You can change all of this later in " + shortPath(m.paths.ConfigFile) + "."
	if m.opts.Local {
		fm.intro = "A feed of your own, in a file on this computer that you publish yourself. Your other accounts stay as they are."
	}
	// Another feed's file, or one of a feed that's on a pod by now, is no
	// place to suggest.
	if config.InUse(m.opts.Accounts, defFile) != nil || m.opts.Check.Connected(core.LocalURLs(config.Me{FeedFile: defFile})...) != nil {
		defFile = freeFeedFile(defFile)
	}
	u := ""
	if m.other != nil {
		fm.intro += "\n\n" + m.otherIntro()
		u = m.other.URL
	}
	fm.addInput("Your feed's public URL", "Where people fetch your twtxt.txt, e.g. https://example.com/twtxt.txt. If you already publish a feed there, twtxter imports it. It's also the base for your twt hashes, so pick the one you'll keep.", "https://example.com/twtxt.txt", u)
	fm.addInput("Local feed file", "twtxter edits this file and publishes from it. Keep it in a folder of its own (like the default). If it already exists, twtxter uses it as is.", defFile, shortPath(defFile))
	fm.footer = "↑↓ or ⇥/⇧⇥ move between fields · enter continue · esc cancel"
	fm.submit = m.submitWhere
	return fm
}

// freeFeedFile is a file like path in a folder that doesn't exist yet:
// ~/twtxt-2/twtxt.txt.
func freeFeedFile(path string) string {
	dir, name := filepath.Split(path)
	dir = filepath.Clean(dir)
	for n := 2; n < 100; n++ {
		free := fmt.Sprintf("%s-%d", dir, n)
		if _, err := os.Lstat(free); errors.Is(err, os.ErrNotExist) {
			return filepath.Join(free, name)
		}
	}
	return path
}

func (m *setupModel) buildYou(nick, hook string) *form {
	fm := &form{st: m.st, title: "Your feed", width: setupWidth}
	fm.intro = m.foundText()
	nickHint := "How you'd like to be called."
	switch m.nickFrom {
	case "feed":
		nickHint = "From your feed's # nick. How you'd like to be called."
	case "twtxt":
		nickHint = "From the twtxt client's configuration. How you'd like to be called."
	}
	fm.addInput("Your nick", nickHint, "nick", nick)
	hookHint := "Runs after every change to upload your feed, e.g. rsync -az \"$TWTXTER_FEED_FILE\" me@host:/var/www/twtxt.txt  —  or a git commit && push."
	if m.hookFrom {
		hookHint = "From twtxt's post_tweet_hook, with \"$TWTXTER_FEED_FILE\" for {twtfile}. Runs after every change to upload your feed."
	}
	fm.addInput("Publish command (optional)", hookHint, "rsync -az \"$TWTXTER_FEED_FILE\" me@host:/var/www/twtxt.txt", hook)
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
	if err := config.InUse(m.opts.Accounts, shortPath(abs), u); err != nil {
		m.refuse(nil, err)
		return nil, ""
	}
	return m.startCheck(), ""
}

// refuse says why the feed can't be set up: it's on a pod, or another
// account here has something of it. When that's about the file, it has
// another one to suggest.
func (m *setupModel) refuse(onPod *core.PodFeedError, inUse error) {
	m.refused, m.inUse, m.step, m.freeFile = onPod, inUse, stepRefused, ""
	_, err := os.Stat(m.file)
	if err == nil || config.InUse(m.opts.Accounts, m.file) != nil {
		m.freeFile = freeFeedFile(m.file)
	}
}

// taken says why the feed found can't be set up: it gives itself another
// one's address.
func (m *setupModel) taken(feed *twtxt.Feed) error {
	urls := feed.Meta.URLs()
	if len(urls) == 0 {
		return nil
	}
	return config.InUse(m.opts.Accounts, "", urls[0])
}

// startCheck looks for the feed in the background.
func (m *setupModel) startCheck() tea.Cmd {
	m.stopCheck()
	m.gen++
	gen, u, file := m.gen, m.url, m.file
	other := ""
	if m.other != nil {
		other = m.other.FeedFile
	}
	ua := twtxt.AnonymousUserAgent(m.version)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.cancel = cancel
	m.step = stepChecking
	check, restoring := m.opts.Check, m.restore != nil
	check.Version = m.version
	return tea.Batch(func() tea.Msg {
		defer cancel()
		msg := checkFeed(ctx, gen, u, file, other, ua)
		if !restoring && msg.err == nil {
			msg.onPod = feedOnPod(ctx, check, u, file, msg)
		}
		return msg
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
// one published at u, with its archives. When nothing is found there, it
// reads other, the twtxt client's feed file, to offer a copy.
func checkFeed(ctx context.Context, gen int, u, file, other, ua string) checkedMsg {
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
		return msg
	}
	if other != "" && other != file {
		if b, err := os.ReadFile(other); err == nil {
			if feed := twtxt.ParseBytes(b); len(feed.Twts) > 0 || len(feed.Meta.Fields) > 0 {
				msg.copy, msg.copyBody = feed, b
			}
		}
	}
	return msg
}

// feedOnPod reports whether the feed found, or the one the local file is,
// is on a pod. It asks no more than it must: what's published at u is
// there already unless a local file was found first.
func feedOnPod(ctx context.Context, check core.PodCheck, u, file string, msg checkedMsg) *core.PodFeedError {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	check.Fetcher = fetch.New(10*time.Second, config.Default().Sync.MaxFeedBytes)
	if msg.local != nil {
		return check.Find(ctx, core.LocalURLs(config.Me{URL: u, FeedFile: file})...)
	}
	return check.FindIn(ctx, u, msg.pub)
}

func (m *setupModel) onChecked(msg checkedMsg) tea.Cmd {
	if msg.gen != m.gen || m.step != stepChecking {
		return nil // cancelled
	}
	m.cancel = nil
	switch {
	case msg.onPod != nil:
		m.refuse(msg.onPod, nil)
		return nil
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
		if err := m.taken(msg.local); err != nil {
			m.refuse(nil, fmt.Errorf("%s is a copy of another feed: %w", shortPath(m.file), err))
			return nil
		}
		m.found()
		return nil
	case msg.pub.State == core.Found:
		m.src, m.feed, m.body = srcPublished, msg.pub.Feed, msg.pub.Body
		m.archives, m.archErr = msg.archives, msg.archErr
		if m.restore != nil {
			m.step = stepRestore
			return nil
		}
		if err := m.taken(msg.pub.Feed); err != nil {
			m.refuse(nil, fmt.Errorf("%s is a copy of another feed: %w", m.url, err))
			return nil
		}
		m.found()
		return nil
	}
	m.pub = msg.pub
	m.copyFeed, m.copyBody = msg.copy, msg.copyBody
	m.step = stepProblem
	return nil
}

// found goes on from the feed found: to the twtxt client's follows that
// it lacks, if any, then to step 2.
func (m *setupModel) found() {
	m.offer, m.takeThem = nil, false
	if m.other != nil && len(m.other.Follows) > 0 {
		have := twtxt.LoadFeedFile(nil)
		if m.feed != nil {
			for _, f := range m.feed.Meta.Follows() {
				have.AddFollow(f.Nick, f.URL)
			}
		}
		m.offer = core.AddFollows(have, m.other.Follows, m.ownURLs()...)
	}
	if len(m.offer) > 0 {
		m.step = stepFollows
		return
	}
	m.toYou()
}

// ownURLs are the addresses your feed goes by: the URL entered, the found
// feed's "# url" values and the twtxt client's twturl. The twtxt client's
// follows never bring your own feed along.
func (m *setupModel) ownURLs() []string {
	own := []string{m.url}
	if m.feed != nil {
		own = append(own, m.feed.Meta.URLs()...)
	}
	if m.other != nil {
		own = append(own, m.other.URL)
	}
	return own
}

// startCopy goes on with a copy of the twtxt client's feed file.
func (m *setupModel) startCopy() tea.Cmd {
	m.src, m.feed, m.body = srcCopied, m.copyFeed, m.copyBody
	m.archives, m.archErr = nil, nil
	m.found()
	return nil
}

// startNew goes on with a new, empty feed.
func (m *setupModel) startNew() tea.Cmd {
	m.src, m.feed, m.body = srcNew, nil, nil
	m.archives, m.archErr = nil, nil
	if m.restore != nil {
		return m.finishRestore()
	}
	m.found()
	return nil
}

// toYou shows step 2, with the nick taken from the feed found.
func (m *setupModel) toYou() {
	nick, hook := os.Getenv("USER"), ""
	if m.you != nil {
		nick, hook = m.you.fields[0].value(), m.you.fields[1].value()
	} else if m.other != nil {
		hook = m.other.Hook
		if n := m.other.Nick; n != "" && !strings.ContainsAny(n, " \t") {
			nick = n
		}
	}
	m.nickFrom = ""
	if m.other != nil && nick == m.other.Nick {
		m.nickFrom = "twtxt"
	}
	if m.feed != nil {
		if n := m.feed.Meta.Nick(); n != "" && !strings.ContainsAny(n, " \t") {
			nick, m.nickFrom = n, "feed"
		}
	}
	m.hookFrom = m.other != nil && hook != "" && hook == m.other.Hook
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
	if msg := quotedHook(hook); msg != "" {
		return nil, msg
	}
	var follows []twtxt.Follow
	if m.takeThem {
		follows = m.offer
	}
	var note string
	followed := 0
	switch m.src {
	case srcPublished, srcCopied:
		if err := writeArchives(m.file, m.archives); err != nil {
			return nil, err.Error()
		}
		var b []byte
		b, followed = core.WithFollows(m.body, follows, m.ownURLs()...)
		if err := createFile(m.file, b); err != nil {
			return nil, createError(m.file, err)
		}
		note = "Imported your published feed: " + counts(m.feed) + archiveSummary(m.archives)
		if m.src == srcCopied {
			note = "Copied your feed from " + shortPath(m.other.FeedFile) + ": " + counts(m.feed)
		}
	case srcLocal:
		var err error
		if followed, err = core.AddFollowsToFile(m.file, follows, m.ownURLs()...); err != nil {
			return nil, err.Error()
		}
		note = "Using your feed at " + shortPath(m.file) + ": " + counts(m.feed)
	default:
		var b []byte
		b, followed = core.WithFollows(core.NewFeed(nick, m.url), follows, m.ownURLs()...)
		if err := createFile(m.file, b); err != nil {
			return nil, createError(m.file, err)
		}
		note = "Created " + shortPath(m.file)
	}
	if followed > 0 {
		note += fmt.Sprintf(", and followed the %d %s the twtxt client follows (they go online the next time you publish your feed)", followed, plural(followed, "feed", "feeds"))
	}
	added, err := config.AddLocal(m.paths.ConfigFile, config.Me{Nick: nick, URL: m.url, FeedFile: shortPath(m.file)}, hook)
	if err != nil {
		return nil, err.Error()
	}
	cfg, _, err := config.Load(m.paths.ConfigFile)
	if err != nil {
		return nil, err.Error()
	}
	cfg.Use(added)
	cfg.Me.FeedFile = m.file
	m.added = added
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
		b, note = core.NewFeed(cfg.Me.Nick, cfg.Me.URL), "Created "+shortPath(m.file)+", a new feed"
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
	case srcCopied:
		s = fmt.Sprintf("✓ Copied %s: %s. twtxter keeps the copy in %s and publishes from it, and twtxt goes on using %s.", shortPath(m.other.FeedFile), counts(m.feed), file, shortPath(m.other.FeedFile))
	default:
		s = fmt.Sprintf("Starting a new feed in %s.", file)
	}
	if m.takeThem {
		s += fmt.Sprintf("\n\n+ the %d %s the twtxt client follows.", len(m.offer), plural(len(m.offer), "feed", "feeds"))
	}
	if note := m.urlNote(); note != "" {
		s += "\n\n" + note
	}
	return s
}

// otherIntro is what step 1 says about the twtxt client's configuration.
func (m *setupModel) otherIntro() string {
	c := m.other
	s := "Found the twtxt client's configuration in " + shortPath(c.Config) + "."
	if c.URL != "" {
		s += " Your feed's URL below comes from it."
	}
	if n := len(c.Follows); n > 0 {
		s += fmt.Sprintf(" You can bring its %d %s along in a moment.", n, plural(n, "follow", "follows"))
	}
	if c.FeedFile != "" {
		s += " twtxter keeps its own copy of your feed, in a folder of its own, and leaves " + shortPath(c.FeedFile) + " to twtxt."
	}
	return s
}

// followsText asks about the feeds the twtxt client follows.
func (m *setupModel) followsText() string {
	n := len(m.offer)
	what := "your feed doesn't list"
	if m.feed == nil {
		what = "you could follow here too"
	}
	return fmt.Sprintf("The twtxt client follows %d %s %s: %s.\n\nFollow %s in twtxter too? twtxter keeps follows in your feed (# follow lines), so they become public when you publish it.", n, plural(n, "feed", "feeds"), what, nickList(m.offer), plural(n, "it", "them"))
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
	switch {
	case m.restore != nil:
		return "Your feed file is missing"
	case m.opts.Local:
		return "Set up a local feed"
	}
	return "Welcome to twtxter"
}

// refusedText says why the feed can't be set up, and what to do.
func (m *setupModel) refusedText() (text, keys string) {
	e := m.refused
	if e == nil {
		text = m.inUse.Error() + "."
	} else if text = e.Error() + "."; !twtxt.SameFeedURL(e.URL, m.url) {
		text = shortPath(m.file) + " is the file of a feed on a pod. " + text
	}
	switch taken := config.InUse(m.opts.Accounts, "", m.url) != nil || e != nil; {
	case m.freeFile == "":
		text += "\n\nFor another feed here, use another URL."
	case taken:
		text += "\n\nFor another feed here, use another URL and another file, such as " + shortPath(m.freeFile) + "."
	default:
		text += "\n\nFor another feed here, use another file, such as " + shortPath(m.freeFile) + "."
	}
	if e == nil || e.Account != "" {
		return text, "esc change it"
	}
	return text, "enter connect to " + e.Host + " · esc change it"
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
		back = m.giveUp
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

// copyText offers the twtxt client's feed file, when the published feed
// isn't found.
func (m *setupModel) copyText() (text, key string) {
	if m.copyFeed == nil || m.restore != nil {
		return "", ""
	}
	f := shortPath(m.other.FeedFile)
	return fmt.Sprintf("The twtxt client keeps your feed in %s: %s. twtxter can start from a copy of it instead.", f, counts(m.copyFeed)), "c copy it"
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
			if m.conn != nil {
				m.conn.end()
			}
			return m, tea.Quit
		}
		if m.step != stepConnect {
			return m, m.key(msg)
		}
	}
	if m.step == stepConnect {
		return m, m.connect(msg)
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
		if done && cmd == nil && m.step == stepWhere { // not refused (see submitWhere)
			if m.choose {
				m.step = stepStart
				return nil
			}
			return tea.Quit // esc: setup cancelled
		}
		return cmd
	case stepStart:
		switch k.String() {
		case "up", "down", "tab", "shift+tab":
			m.onPod = !m.onPod
		case "1", "2", "enter":
			if s := k.String(); s != "enter" {
				m.onPod = s == "2"
			}
			if !m.onPod {
				m.step = stepWhere
				return nil
			}
			if m.conn == nil {
				m.conn = newConnector(m.st, m.paths, m.version, setupWidth, "", "")
			}
			m.step = stepConnect
		case "esc":
			return tea.Quit
		}
	case stepRefused:
		switch k.String() {
		case "enter":
			if m.refused != nil && m.refused.Account == "" {
				m.conn = newConnector(m.st, m.paths, m.version, setupWidth, m.refused.Host, "")
				m.step = stepConnect
			}
		case "esc":
			if m.freeFile != "" {
				m.where.fields[1].input.SetValue(shortPath(m.freeFile))
				m.where.fields[1].input.CursorEnd()
			}
			return m.back()
		}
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
		case "c":
			if _, key := m.copyText(); key != "" {
				return m.startCopy()
			}
		case "esc":
			return m.back()
		}
	case stepFollows:
		switch k.String() {
		case "enter", "y":
			m.takeThem = true
			m.toYou()
		case "n":
			m.takeThem = false
			m.toYou()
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

// connect handles a message while connecting to a pod.
func (m *setupModel) connect(msg tea.Msg) tea.Cmd {
	done, cmd := m.conn.update(msg)
	if !done {
		return cmd
	}
	if m.conn.account == nil { // esc
		m.conn.form.err = ""
		if m.step = stepStart; !m.choose {
			m.step = stepWhere
		}
		return cmd
	}
	cfg, _, err := config.Load(m.paths.ConfigFile)
	if err != nil {
		m.err = err
		return tea.Quit
	}
	m.added = config.Account{Pod: *m.conn.account}
	cfg.Use(m.added)
	m.result = cfg
	m.notes = append(m.notes, "Connected to "+hostOf(m.conn.account.URL)+" as "+m.conn.account.Nick)
	if cmd != nil {
		return tea.Sequence(cmd, tea.Quit)
	}
	return tea.Quit
}

// startView asks where your feed is.
func (m *setupModel) startView() string {
	st := m.st
	lines := append(wrapStyled(st.muted, "twtxt is a decentralised microblog made of plain text files. Where is your feed, or where should it be?", setupWidth-4), "")
	if m.opts.Note != "" {
		lines = append(append(wrapStyled(st.warn, m.opts.Note+".", setupWidth-4), ""), lines...)
	}
	for i, o := range [][2]string{
		{"In a file on this computer", "You publish it on a website of yours, for example with rsync or git."},
		{"On a pod, such as twtxter.com", "You have an account there, and the pod publishes your feed for you."},
	} {
		marker, label := "  ", st.muted.Render(o[0])
		if m.onPod == (i == 1) {
			marker, label = st.accent.Render("› "), st.bold.Render(o[0])
		}
		lines = append(lines, marker+st.faint.Render(fmt.Sprint(i+1)+" ")+label)
		for _, l := range wrapStyled(st.faint, o[1], setupWidth-8) {
			lines = append(lines, "    "+l)
		}
		lines = append(lines, "")
	}
	return modalWith(st, m.title(), strings.Join(lines, "\n"), "↑↓ choose · enter continue · esc cancel", setupWidth)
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
	case stepStart:
		return m.startView()
	case stepConnect:
		return m.conn.view(m.h)
	case stepYou:
		return m.you.view(m.h)
	case stepChecking:
		body := st.accent.Render(spinFrames[m.frame%len(spinFrames)]) + " " + st.muted.Render("Looking for your feed at "+hostOf(m.url)+"…")
		keys := "esc back"
		if m.restore != nil {
			keys = m.giveUp
		}
		return modalWith(st, m.title(), body+"\n", keys, setupWidth)
	case stepProblem:
		text, keys := m.problemText()
		if more, key := m.copyText(); more != "" {
			text += "\n\n" + more
			keys = key + " · " + keys
		}
		return modalWith(st, m.title(), para(text), keys, setupWidth)
	case stepRefused:
		text, keys := m.refusedText()
		return modalWith(st, m.title(), para(text), keys, setupWidth)
	case stepFollows:
		return modalWith(st, m.title(), para(m.followsText()), "enter follow them · n not now · esc back", setupWidth)
	case stepRestore:
		text := fmt.Sprintf("%s is missing.\n\n✓ Found your published feed at %s: %s%s.\n\nSave it as %s?", shortPath(m.file), hostOf(m.url), counts(m.feed), archiveSummary(m.archives), shortPath(m.file))
		if note := m.archiveNote(); note != "" {
			text += "\n\n" + note
		}
		return modalWith(st, m.title(), para(text), "enter restore it · "+m.giveUp, setupWidth)
	}
	return m.where.view(m.h)
}
