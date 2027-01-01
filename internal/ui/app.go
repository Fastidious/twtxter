// Package ui is twtxter's Bubble Tea v2 interface.
package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/background"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/store"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/search"
	"git.mills.io/fastidious/twtxter/spell"
)

type pane int

const (
	paneSide pane = iota
	paneList
	paneThread
)

type rect struct{ x, y, w, h int }

func (r rect) contains(x, y int) bool {
	return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

// App is the root Bubble Tea model.
type App struct {
	svc     *core.Service
	cfg     *config.Config
	paths   config.Paths
	keys    *Keymap
	media   *media.Manager
	version string
	commit  string

	// imageLoads, when set, receives the commands that load images instead
	// of Update returning them (see mediaCmd). Tests set it.
	imageLoads func(tea.Cmd)

	theme *theme.Theme
	dark  bool
	st    *styles

	width, height int
	// unicodeCore: the terminal confirmed Unicode core mode (2027), so
	// Bubble Tea's renderer counts grapheme clusters like the layout does.
	// Until then View runs the frame through stableWidths.
	unicodeCore bool
	ix          *core.Index
	view        view
	history     []view
	focus       pane
	side        sidebar
	list        list
	thread      *threadPane
	grouped     bool // the Timeline, by conversation
	podGrouped  bool // the Pod view, which always opens as a list (see setView)
	maximized   bool
	sideHidden  bool
	pushed      bool // single-pane mode: the thread is shown instead of the list
	rects       map[pane]rect
	sideDirty   bool
	sideBuilt   time.Time

	cache map[string]string
	raw   map[int64]bool
	now   time.Time

	syncing       bool
	syncCh        chan core.SyncEvent
	syncDone      int
	syncTotal     int
	syncNew       int
	syncErrs      int
	lastSync      time.Time
	reloading     bool
	reloadPending bool
	spinFrame     int
	spinning      bool

	hooksRunning int
	lastChange   *core.Change
	hookWarned   bool
	ownMod       time.Time
	holdTicking  bool // a holdTickMsg is on its way (see hold.go)
	quitting     bool // quit once publishing your feed is done (see quit)

	// archiving: finishing an archive of old twts is under way;
	// archiveWarned: the user was told one is waiting to be published.
	archiving, archiveWarned bool

	news         core.News // tells the mentions that arrive
	startTime    time.Time
	since        time.Time
	peeked       map[string]bool
	discoverPeek bool

	search      []*store.Twt
	searchQuery string
	searchDates string // how the search's dates read, "" without

	overlays []overlay
	toasts   []toast
	toastID  int

	// An account on a pod (see pod.go). ctx ends with the interface.
	ctx        context.Context
	stop       context.CancelFunc
	live       chan struct{}   // something changed on the pod
	syncQueued bool            // a syncSoonMsg is on its way
	syncAgain  bool            // sync once more after the one under way
	syncAsked  bool            // the sync under way was asked for
	copied     int             // twts the first copy has so far
	toldLost   bool            // the user was told the pod disconnected this app
	asked      map[string]bool // conversations the pod was asked for, by root: true once it answered
	sending    int             // changes on their way to the pod

	// Several accounts (see accounts.go).
	next    *Switch // what to open once it quits
	several bool    // there's more than one account

	// Those that aren't open (see others.go).
	openOther  func(config.Account) (*core.Service, error) // nil: only the open one syncs
	others     []*other
	fromOthers chan otherMsg

	draft       string // unsent composer text
	composerMax bool   // the composer takes most of the window

	// Spell checking (see spelling.go).
	speller      *spell.Speller // nil until a composer needs it, and when it's off
	spellLoading bool
	spellGen     int // counts what changes which words are right

	inactiveSel bool // rendering the list's selection while another pane has focus
	warnings    []string
	notes       []string

	// Hiding in the background (see background.go).
	hide        func(background.Terminal) error // nil: unsupported
	hidden      bool                            // quit to keep syncing in the background
	bg          *bgShared                       // what the accounts in the background share
	awayNote    string                          // what arrived while hidden, for a toast
	bgMark      int64                           // the highest twt ID when the background twtxter started
	bgPrinted   map[int64]bool
	bgPublishes bool // the account that was open, whose feed may wait to be published
	bgNew       int
	bgMentions  int
	out         io.Writer // the terminal, for printing in the background
}

// Options configure a new App.
type Options struct {
	Service  *core.Service
	Config   *config.Config
	Paths    config.Paths
	Caps     media.Caps
	Version  string
	Commit   string // git commit of the build, "" when unknown
	Warnings []string
	Notes    []string // what went well before it opened
	// Hide starts a twtxter in the background for the terminal (see
	// package background); nil where that isn't supported.
	Hide func(background.Terminal) error
	// Open opens another account than the one shown, to keep it up to date
	// too; nil when only this one is to sync. Its store is closed after.
	Open func(config.Account) (*core.Service, error)
}

// VersionLabel is how twtxter shows its version: "0.1.0 (abc1234)".
func VersionLabel(version, commit string) string {
	if commit == "" {
		return version
	}
	return version + " (" + commit + ")"
}

// New creates the root model.
func New(o Options) *App {
	km, kw := NewKeymap(o.Config.Keys)
	th, err := theme.Load(o.Config.UI.Theme, o.Paths.ThemesDir)
	warnings := append(o.Warnings, kw...)
	if err != nil {
		warnings = append(warnings, err.Error())
	}
	ctx, stop := context.WithCancel(context.Background())
	a := &App{
		ctx:         ctx,
		stop:        stop,
		asked:       map[string]bool{},
		svc:         o.Service,
		cfg:         o.Config,
		paths:       o.Paths,
		keys:        km,
		version:     o.Version,
		commit:      o.Commit,
		theme:       th,
		dark:        o.Config.UI.Mode != "light",
		focus:       paneList,
		thread:      newThreadPane(o.Config.UI.ThreadView == "flat"),
		grouped:     o.Config.UI.Timeline == "grouped",
		cache:       map[string]string{},
		raw:         map[int64]bool{},
		now:         time.Now(),
		sideHidden:  o.Service.Store.Get(keySideHidden) == "1",
		startTime:   time.Now(),
		peeked:      map[string]bool{},
		rects:       map[pane]rect{},
		warnings:    warnings,
		notes:       o.Notes,
		hide:        o.Hide,
		openOther:   o.Open,
		bgPrinted:   map[int64]bool{},
		bg:          newBgShared(1),
		bgPublishes: true,
		out:         os.Stdout,
	}
	a.media = media.NewManager(o.Caps, o.Paths.CacheDir+"/media", o.Config.Images.MaxBytes, o.Service.AnonymousUA())
	a.media.Cache.Fetcher = o.Service.Fetcher // images on Gemini and Gopher
	a.applyTheme()
	if v := o.Service.Store.Get("session_end"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			a.since = t
		}
	}
	a.ownMod = o.Service.OwnModTime()
	_, list := a.accountList()
	a.several = len(list) > 1
	return a
}

// keySideHidden remembers in the store whether the sidebar was hidden, so
// the next start opens the way the last one was left.
const keySideHidden = "sidebar_hidden"

func boolKV(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (a *App) applyTheme() {
	p := a.theme.Dark
	if !a.dark {
		p = a.theme.Light
	}
	a.st = newStyles(p)
	a.cache = map[string]string{}
}

// Messages.
type (
	indexMsg struct {
		ix  *core.Index
		err error
	}
	syncEventMsg struct {
		ev core.SyncEvent
		ok bool
	}
	tickMsg      time.Time
	spinMsg      struct{}
	mediaWakeMsg struct{}
	changeMsg    struct {
		ch  core.Change
		err error
	}
	hookMsg    core.HookResult
	peekMsg    struct{ err error }
	archiveMsg struct {
		added int
		more  bool
		err   error
	}
	searchMsg struct {
		query   string
		dates   string // how its dates read
		twts    []*store.Twt
		err     error
		refresh bool // the same search again, after a reload
	}
	errMsg  struct{ err error }
	infoMsg string
)

// Init starts loading, syncing and the clock.
func (a *App) Init() tea.Cmd {
	a.restoreHidden()
	cmds := []tea.Cmd{tea.RequestBackgroundColor, a.reload(), a.startSync(false), a.startLive(), a.tick(), a.waitMedia(), a.holdTick()}
	for _, w := range a.warnings {
		cmds = append(cmds, a.toast(toastWarn, w))
	}
	for _, n := range a.notes {
		cmds = append(cmds, a.toast(toastOK, n))
	}
	if a.awayNote != "" {
		cmds = append(cmds, a.toast(toastInfo, a.awayNote))
	}
	return tea.Batch(cmds...)
}

func (a *App) tick() tea.Cmd {
	return tea.Tick(30*time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (a *App) spin() tea.Cmd {
	if a.spinning {
		return nil
	}
	a.spinning = true
	return tea.Tick(90*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

// reload rebuilds the index in the background (coalescing requests).
func (a *App) reload() tea.Cmd {
	if a.reloading {
		a.reloadPending = true
		return nil
	}
	a.reloading = true
	svc := a.svc
	return func() tea.Msg {
		ix, err := svc.BuildIndex()
		return indexMsg{ix, err}
	}
}

func (a *App) startSync(force bool) tea.Cmd {
	if a.syncing || !a.cfg.Configured() {
		return nil
	}
	a.syncing, a.syncAsked = true, force
	a.syncDone, a.syncTotal, a.syncNew, a.syncErrs = 0, 0, 0, 0
	ch := make(chan core.SyncEvent, 64)
	a.syncCh = ch
	go a.svc.Sync(a.ctx, force, ch)
	return tea.Batch(waitSync(ch), a.spin())
}

func waitSync(ch chan core.SyncEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		return syncEventMsg{ev, ok}
	}
}

// Update handles messages.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.ModeReportMsg:
		// The same test Bubble Tea uses to switch its renderer to graphemes.
		if msg.Mode == ansi.ModeUnicodeCore && (msg.Value == ansi.ModeSet || msg.Value == ansi.ModeReset || msg.Value == ansi.ModePermanentlySet) {
			a.unicodeCore = true
		}
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.cache = map[string]string{}
		if a.width < 100 && a.focus == paneSide {
			a.focus = paneList
		}
		for _, o := range a.overlays {
			if c, ok := o.(*composer); ok {
				c.resize(a)
			}
		}

	case tea.BackgroundColorMsg:
		if a.cfg.UI.Mode == "auto" {
			if d := msg.IsDark(); d != a.dark {
				a.dark = d
				a.applyTheme()
			}
		}

	case tea.FocusMsg:
		cmds = append(cmds, a.checkOwnFile())
		// A text box hid its cursor when the focus left, and shows it again
		// on this. Every overlay gets it, not just the top one: another may
		// have opened over the text box since.
		for _, o := range a.overlays {
			_, cmd := o.Update(a, msg)
			cmds = append(cmds, cmd)
		}

	case indexMsg:
		a.reloading = false
		if msg.err != nil {
			cmds = append(cmds, a.toast(toastErr, "Loading data failed: "+msg.err.Error()))
		} else {
			first := a.ix == nil
			cmds = append(cmds, a.applyIndex(msg.ix))
			if first {
				cmds = append(cmds, a.watchOthers())
			}
		}
		if a.reloadPending {
			a.reloadPending = false
			cmds = append(cmds, a.reload())
		}

	case syncEventMsg:
		cmds = append(cmds, a.onSync(msg))

	case tickMsg:
		a.now = time.Time(msg)
		a.cache = map[string]string{}
		a.sideDirty = true
		_ = a.svc.Store.Set("session_end", a.now.Format(time.RFC3339))
		cmds = append(cmds, a.tick(), a.checkOwnFile())
		// A pod says when there's something to sync (see startLive).
		if !a.onPod() || a.svc.PodDue(a.now) {
			cmds = append(cmds, a.startSync(false))
		}

	case liveMsg:
		cmds = append(cmds, a.waitLive(), a.syncSoon())

	case syncSoonMsg:
		cmds = append(cmds, a.onSyncSoon())

	case conversationMsg:
		cmds = append(cmds, a.onConversation(msg))

	case sentMsg:
		cmds = append(cmds, a.onSent(msg))

	case podProfileMsg:
		a.onPodProfile(msg)

	case disconnectedMsg:
		cmds = append(cmds, a.onDisconnected(msg))

	case otherMsg:
		cmds = append(cmds, a.onOther(msg))

	case accountRemovedMsg:
		cmds = append(cmds, a.onAccountRemoved(msg))

	case spinMsg:
		a.spinning = false
		a.spinFrame++
		if a.syncing || a.hooksRunning > 0 || a.sending > 0 {
			cmds = append(cmds, a.spin())
		}

	case mediaWakeMsg:
		cmds = append(cmds, a.flushMedia(), a.waitMedia())

	case media.LoadedMsg:
		a.cache = map[string]string{}

	case changeMsg:
		cmds = append(cmds, a.onChange(msg))

	case hookMsg:
		r := core.HookResult(msg)
		a.cache = map[string]string{} // held twts are marked until published
		cmds = append(cmds, a.onHook(r), a.quitAfterHook(r))

	case holdTickMsg:
		cmds = append(cmds, a.onHoldTick())

	case finishArchiveMsg:
		cmds = append(cmds, a.onFinishArchive(msg))

	case importedMsg:
		cmds = append(cmds, a.onImported(msg))

	case peekMsg:
		cmds = append(cmds, a.reload())
		if msg.err != nil && a.onPod() { // elsewhere the feed shows it
			cmds = append(cmds, a.toast(toastErr, podSays(a.svc.PodError(msg.err), a.svc.Pod)))
		}

	case archiveMsg:
		if msg.err != nil {
			cmds = append(cmds, a.toast(toastErr, "Archive: "+msg.err.Error()))
		} else {
			cmds = append(cmds, a.toast(toastInfo, fmt.Sprintf("Loaded %d archived %s", msg.added, plural(msg.added, "twt", "twts"))), a.reload())
		}

	case searchMsg:
		if msg.refresh {
			if msg.err == nil && msg.query == a.searchQuery {
				a.search = msg.twts
				if a.view.kind == vSearch {
					off := a.list.offset
					a.list.setItems(a.buildItems(), a.list.selectedKey())
					a.list.offset = min(off, a.list.cursor)
				}
			}
			break
		}
		if msg.err != nil {
			cmds = append(cmds, a.toast(toastErr, "Search: "+msg.err.Error()))
			break
		}
		a.search, a.searchQuery, a.searchDates = msg.twts, msg.query, msg.dates
		if a.view.kind == vSearch {
			a.view.query = ""
		}
		// Land on the results, also when the search was started from the
		// sidebar or the reading pane (or with the thread pushed on narrow
		// screens).
		a.focus = paneList
		a.pushed = false
		cmds = append(cmds, a.setView(view{kind: vSearch, query: msg.query}, a.view.kind != vSearch))

	case toastExpireMsg:
		a.expireToast(msg.id)

	case publishTestMsg:
		a.hooksRunning--
		a.cache = map[string]string{} // a test publishes held twts too
		r := core.HookResult(msg)
		for _, o := range a.overlays {
			if po, ok := o.(*publishOverlay); ok {
				po.running, po.result = false, &r
			}
		}

	case errMsg:
		if msg.err != nil {
			cmds = append(cmds, a.toast(toastErr, msg.err.Error()))
		}

	case spellerMsg:
		cmds = append(cmds, a.onSpeller(msg))

	case infoMsg:
		cmds = append(cmds, a.toast(toastInfo, string(msg)))

	case rescheduledMsg:
		if msg.err != nil {
			cmds = append(cmds, a.toast(toastErr, "Rescheduling feeds: "+msg.err.Error()))
		} else {
			cmds = append(cmds, a.startSync(false)) // fetch what's due now
		}

	case tea.KeyPressMsg:
		if len(a.overlays) > 0 {
			cmds = append(cmds, a.updateOverlay(msg))
		} else {
			cmds = append(cmds, a.onKey(msg))
		}

	case tea.PasteMsg:
		if len(a.overlays) > 0 {
			cmds = append(cmds, a.updateOverlay(msg))
		}

	case tea.MouseWheelMsg:
		if len(a.overlays) == 0 {
			cmds = append(cmds, a.onWheel(msg.Mouse()))
		}

	case tea.MouseClickMsg:
		if len(a.overlays) == 0 {
			cmds = append(cmds, a.onClick(msg.Mouse()))
		}

	default:
		if len(a.overlays) > 0 {
			cmds = append(cmds, a.updateOverlay(msg))
		}
	}
	cmds = append(cmds, a.mediaCmd(a.ensureMedia()))
	return a, tea.Batch(cmds...)
}

// waitMedia waits for a frame to queue Kitty uploads (see media.Wake);
// mediaWakeMsg flushes them and waits again. One wait is outstanding at a
// time.
func (a *App) waitMedia() tea.Cmd {
	if a.media.Caps.Inline != media.ProtoKitty {
		return nil
	}
	wake := a.media.Wake()
	return func() tea.Msg {
		<-wake
		return mediaWakeMsg{}
	}
}

// flushMedia sends the queued Kitty uploads. The renders cached since
// were drawn with half-blocks where those images go, so they're dropped.
func (a *App) flushMedia() tea.Cmd {
	if seq := a.media.Flush(); seq != "" {
		a.cache = map[string]string{}
		return tea.Raw(seq)
	}
	return nil
}

// maxMediaLoads caps the image loads started by one ensureMedia call.
var maxMediaLoads = 8

// mediaCmd passes on a command that loads images, or hands it to
// imageLoads when set. The test harness can't run Update's other commands
// (ticks, sync) but must run these: Load has already marked their images
// as loading, so a dropped command leaves them stuck.
func (a *App) mediaCmd(c tea.Cmd) tea.Cmd {
	if a.imageLoads == nil || c == nil {
		return c
	}
	a.imageLoads(c)
	return nil
}

// ensureMedia requests images for what is on screen.
func (a *App) ensureMedia() tea.Cmd {
	if a.ix == nil || !a.mediaOn() {
		return nil
	}
	var cmds []tea.Cmd
	want := func(u string) {
		// Stop before Load: it marks the URL as loading, so a URL whose
		// command is dropped would never be requested again. The rest are
		// requested by a later update (each LoadedMsg triggers one).
		if len(cmds) >= maxMediaLoads {
			return
		}
		if fn := a.media.Load(u); fn != nil {
			cmds = append(cmds, func() tea.Msg { return fn() })
		}
	}
	twt := func(t *store.Twt) {
		if t == nil {
			return
		}
		if a.cfg.Images.Avatars {
			want(avatarURL(a.ix.Feed(t)))
		}
		if a.cfg.Images.InlineMedia {
			for _, tk := range a.ix.Doc(t).Tokens {
				if tk.Kind == 5 { // twtxt.KImage
					want(tk.URL)
				}
			}
		}
	}
	for _, i := range a.list.visible() {
		if i >= len(a.list.items) {
			continue
		}
		switch it := a.list.items[i].(type) {
		case twtItem:
			twt(it.t)
		case convItem:
			if it.c.RootTwt != nil {
				twt(it.c.RootTwt)
			} else {
				twt(it.c.Latest)
			}
		case feedItem:
			want(avatarURL(it.f))
		case suggItem:
			want(avatarURL(it.s.Feed))
		case profileItem:
			want(avatarURL(it.f))
		}
	}
	for _, r := range a.thread.ranges {
		if r.idx < len(a.thread.rows) && a.thread.rows[r.idx].node != nil {
			twt(a.thread.rows[r.idx].node.Twt)
		}
	}
	return tea.Batch(cmds...)
}

// checkOwnFile reloads when the local feed file changed outside twtxter.
func (a *App) checkOwnFile() tea.Cmd {
	m := a.svc.OwnModTime()
	if m.Equal(a.ownMod) {
		return nil
	}
	a.ownMod = m
	svc := a.svc
	return tea.Sequence(func() tea.Msg {
		_, err := svc.SyncOwn(context.Background())
		return errMsg{err}
	}, a.reload())
}

func (a *App) onSync(msg syncEventMsg) tea.Cmd {
	if a.onPod() {
		return a.onPodSync(msg)
	}
	if !msg.ok {
		a.syncing = false
		a.lastSync = time.Now()
		a.sideDirty = true
		if a.syncDone == 0 && a.syncNew == 0 {
			return nil // nothing was due
		}
		return a.reload()
	}
	ev := msg.ev
	var cmds []tea.Cmd
	switch {
	case ev.Started:
		a.syncTotal += ev.Total
	case ev.Done:
		if ev.Err != nil {
			cmds = append(cmds, a.toast(toastErr, ev.Err.Error()))
		}
	case ev.Feed != nil:
		a.syncDone++
		if ev.Err != nil {
			a.syncErrs++
		}
	case ev.Err != nil:
		cmds = append(cmds, a.toast(toastErr, ev.Err.Error()))
	}
	if len(ev.New) > 0 {
		a.syncNew += len(ev.New)
		cmds = append(cmds, a.reload())
	}
	cmds = append(cmds, waitSync(a.syncCh))
	return tea.Batch(cmds...)
}

// applyIndex installs a new index, preserving selection and thread state.
func (a *App) applyIndex(ix *core.Index) tea.Cmd {
	var cmds []tea.Cmd
	keep, edited := a.list.selectedKey(), a.editedKey(ix)
	was := a.ix
	a.ix = ix
	a.cache = map[string]string{}
	a.side.build(ix, a.view)
	a.sideBuilt = time.Now()
	a.sideDirty = false
	if a.view.kind == vFeed {
		if _, ok := ix.Feeds[a.view.feedID]; !ok {
			a.view = view{kind: vTimeline}
		}
	}
	off := a.list.offset
	items := a.buildItems()
	if edited != "" && slices.ContainsFunc(items, func(it item) bool { return it.key() == edited }) {
		keep = edited
	}
	a.list.setItems(items, keep)
	a.list.offset = min(off, a.list.cursor)
	// Search results follow edits and deletes: run the search again.
	if a.searchQuery != "" {
		cmds = append(cmds, a.runSearch(a.searchQuery, true))
	}
	switch {
	case a.thread.root == "":
		cmds = append(cmds, a.syncThread())
	case a.thread.update(was, ix):
		cmds = append(cmds, a.gapFill())
	default: // the twt it showed was deleted
		if a.focus == paneThread {
			a.focus, a.pushed = paneList, false
		}
		cmds = append(cmds, a.syncThread())
	}

	// Mentions arriving after startup produce notifications.
	if fresh := a.news.Mentions(ix); len(fresh) > 0 {
		cmds = append(cmds, a.notifyMentions(mentionSummary(a.authorNick(fresh[0]), len(fresh))))
	}
	if a.view.kind == vDiscover && !a.discoverPeek {
		cmds = append(cmds, a.peekSuggestions())
	}
	if a.onPod() {
		cmds = append(cmds, a.holdTick()) // one begun on the web
	}
	return tea.Batch(cmds...)
}

// runSearch finds twts matching q in the background. A refresh updates
// the results in place instead of opening them. Its dates are days here,
// written in the order of the locale's dates.
func (a *App) runSearch(q string, refresh bool) tea.Cmd {
	st := a.svc.Store
	return func() tea.Msg {
		sq := search.Parse(q, search.Options{Loc: time.Local, DayFirst: search.DayFirst(timeLocale())})
		ids, err := st.Search(sq, 300)
		if err != nil {
			return searchMsg{query: q, err: err, refresh: refresh}
		}
		twts, err := st.TwtsByIDs(ids)
		return searchMsg{query: q, dates: sq.Dates, twts: twts, err: err, refresh: refresh}
	}
}

// timeLocale is the locale dates are written in: LC_ALL, LC_TIME or LANG,
// the first set.
func timeLocale() string {
	for _, k := range []string{"LC_ALL", "LC_TIME", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// gapFill peeks at likely authors of a missing conversation start, or asks
// the pod for what it has of the conversation.
func (a *App) gapFill() tea.Cmd {
	if a.onPod() {
		return a.fetchRest()
	}
	th := a.thread.th
	if th == nil || th.Root.Twt != nil || len(th.MissingAuthors) == 0 || !a.cfg.Discovery.Peek {
		return nil
	}
	var cmds []tea.Cmd
	for i, u := range th.MissingAuthors {
		if i >= 2 || a.peeked[u] {
			continue
		}
		a.peeked[u] = true
		svc := a.svc
		u := u
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := svc.PeekNow(ctx, u)
			return peekMsg{err}
		})
	}
	return tea.Batch(cmds...)
}

func (a *App) peekSuggestions() tea.Cmd {
	a.discoverPeek = true
	svc, ix := a.svc, a.ix
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		svc.PeekSuggestions(ctx, ix.Suggestions(), 25)
		return peekMsg{}
	}
}

// mentionSummary says who mentioned you, for notifications: nick wrote the
// latest of n new mentions.
func mentionSummary(nick string, n int) string {
	if n > 1 {
		return fmt.Sprintf("%d new mentions (latest from @%s)", n, nick)
	}
	return fmt.Sprintf("@%s mentioned you", nick)
}

func (a *App) notifyMentions(msg string) tea.Cmd {
	var cmds []tea.Cmd
	if a.cfg.Notify.Toast {
		cmds = append(cmds, a.toast(toastMention, msg))
	}
	if seq := a.terminalNotification("twtxter", msg); seq != "" {
		cmds = append(cmds, tea.Raw(seq))
	}
	return tea.Batch(cmds...)
}

func (a *App) terminalNotification(title, body string) string {
	body = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ';' {
			return ' '
		}
		return r
	}, body)
	mode := a.cfg.Notify.Terminal
	if mode == "auto" {
		switch a.media.Caps.Term {
		case "kitty":
			mode = "osc99"
		case "iterm2", "ghostty", "wezterm", "foot", "windows-terminal":
			mode = "osc9"
		default:
			mode = "bell"
		}
	}
	var seq string
	switch mode {
	case "osc9":
		seq = ansi.Notify(title + ": " + body)
	case "osc777":
		seq = "\x1b]777;notify;" + title + ";" + body + "\x07"
	case "osc99":
		seq = ansi.DesktopNotification(body, "i=twtxter", "d=1")
	case "bell":
		seq = "\a"
	}
	if seq != "" && a.media.Caps.Tmux && mode != "bell" {
		seq = ansi.TmuxPassthrough(seq)
	}
	return seq
}

// Change pipeline: mutate the local feed, then run the publish hook.

func (a *App) runChange(fn func(ctx context.Context) (core.Change, error)) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ch, err := fn(ctx)
		return changeMsg{ch, err}
	}
}

func (a *App) onChange(msg changeMsg) tea.Cmd {
	if msg.err != nil {
		if a.onPod() {
			return a.toast(toastErr, podSays(msg.err, a.svc.Pod))
		}
		return a.toast(toastErr, msg.err.Error())
	}
	if a.onPod() {
		return a.podChanged(msg.ch)
	}
	a.ownMod = a.svc.OwnModTime()
	cmds := []tea.Cmd{a.reload(), a.publish(msg.ch)}
	if msg.ch.Action == "follow" {
		cmds = append(cmds, a.startSync(false))
	}
	return tea.Batch(cmds...)
}

func (a *App) runHook(ch core.Change) tea.Cmd {
	a.hooksRunning++
	svc := a.svc
	return tea.Batch(a.spin(), func() tea.Msg {
		return hookMsg(svc.RunHook(context.Background(), ch))
	})
}

// republish is the Summary of a publish that changes nothing itself
// ("Publish now", or a retry).
const republish = "republished"

// onHook reports how publishing your feed went, then finishes an archive
// of old twts that was waiting for a publish.
func (a *App) onHook(r core.HookResult) tea.Cmd {
	cmd := a.hookToast(r)
	if r.Err == nil {
		return tea.Batch(cmd, a.finishArchive())
	}
	return cmd
}

// hookToast reports how publishing your feed went. It's your feed that is
// published, also after a follow or a metadata edit (both live in it), so
// the toast says so rather than "Followed lyse · published".
func (a *App) hookToast(r core.HookResult) tea.Cmd {
	a.hooksRunning--
	// what changed, as in "Followed lyse"; "" for a plain publish.
	what := ""
	if r.Change.Summary != republish {
		what = r.Change.Summary
		if what == "" {
			what = "saved"
		}
		what = strings.ToUpper(what[:1]) + what[1:]
	}
	var shrink *core.ShrinkError
	switch {
	case errors.As(r.Err, &shrink):
		a.lastChange = &r.Change
		return a.confirmShrink(r.Change, what, shrink)
	case r.InPlace:
		a.lastChange = nil
		if what == "" {
			return a.toast(toastOK, "Your feed is published: the web server serves it as it is")
		}
		return a.toast(toastOK, what)
	case r.Skipped:
		if what == "" {
			return a.toast(toastWarn, "No publish hook configured ([publish] hook)")
		}
		if !a.hookWarned {
			a.hookWarned = true
			return a.toast(toastWarn, what+" locally — no publish hook configured ([publish] hook)")
		}
		return a.toast(toastInfo, what+" (local only)")
	case r.Err != nil:
		a.lastChange = &r.Change
		out := r.Output
		if lines := strings.Split(out, "\n"); len(lines) > 3 {
			out = strings.Join(lines[len(lines)-3:], "\n")
		}
		msg := fmt.Sprintf("Publishing your feed failed: %v", r.Err)
		if what != "" {
			msg = fmt.Sprintf("%s locally, but publishing your feed failed: %v", what, r.Err)
		}
		if out != "" {
			msg += "\n" + out
		}
		return a.toast(toastErr, msg+"\n"+a.keys.Keys(ActRetryHook)+" to retry")
	}
	a.lastChange = nil
	took := r.Duration.Round(100 * time.Millisecond).String()
	if what == "" {
		return a.toast(toastOK, "Feed published in "+took)
	}
	return a.toast(toastOK, what+" · feed published in "+took)
}

// finishArchiveMsg is the outcome of core.FinishArchive.
type finishArchiveMsg struct {
	ch  core.Change
	err error
}

// finishArchive completes the archive of old twts waiting to be published,
// if it's online now (see core.FinishArchive).
func (a *App) finishArchive() tea.Cmd {
	if a.archiving {
		return nil
	}
	if name, _ := a.svc.PendingArchive(); name == "" {
		return nil
	}
	a.archiving = true
	svc := a.svc
	return func() tea.Msg {
		ch, err := svc.FinishArchive(context.Background())
		return finishArchiveMsg{ch, err}
	}
}

func (a *App) onFinishArchive(msg finishArchiveMsg) tea.Cmd {
	a.archiving = false
	var waiting *core.ArchiveWaiting
	switch {
	case errors.As(msg.err, &waiting):
		if a.archiveWarned {
			return nil
		}
		a.archiveWarned = true
		how := "Have your publish command upload it too ($TWTXTER_CHANGED_FILES lists it)"
		if strings.TrimSpace(a.cfg.Publish.Hook) == "" {
			how = "Upload it next to your feed"
		}
		return a.toast(toastWarn, fmt.Sprintf("Archiving old twts waits until %s is online. %s, or turn archiving off in Publishing settings… (%s).", waiting.URL, how, a.keys.Keys(ActPalette)))
	case msg.err != nil:
		return a.toast(toastErr, "Archiving old twts failed: "+msg.err.Error())
	case msg.ch.Action == "":
		return nil
	}
	return a.onChange(changeMsg{msg.ch, nil})
}

// confirmShrink asks before publishing a feed much smaller than the one
// already published (see core.ShrinkError). what is the change saved
// locally, as in onHook.
func (a *App) confirmShrink(ch core.Change, what string, e *core.ShrinkError) tea.Cmd {
	lead := "Not published"
	if what != "" {
		lead = what + " locally, but not published"
	}
	text := fmt.Sprintf("%s: your published feed has %d twts and follows, and publishing %s now would replace it with %d.\n\nIf you're starting over on purpose, publish anyway. If not, check that file first: twtxter publishes whatever is in it.",
		lead, e.Was, shortPath(a.cfg.Me.FeedFile), e.Now)
	return a.confirm("Publish anyway?", text, "Publish anyway", func() tea.Cmd {
		ch.Confirmed = true
		return a.runHook(ch)
	})
}

// View renders the UI.
func (a *App) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.ReportFocus = true
	if a.cfg.UI.Mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	if a.width == 0 || a.height == 0 {
		return v
	}
	if a.ix == nil {
		v.SetContent(lipgloss.Place(a.width, a.height, lipgloss.Center, lipgloss.Center, a.st.muted.Render(a.spinner()+" loading…")))
		return v
	}
	if a.sideDirty && time.Since(a.sideBuilt) > 500*time.Millisecond {
		a.side.build(a.ix, a.view)
		a.sideBuilt = time.Now()
		a.sideDirty = false
	}
	unread := 0
	if len(a.side.items) > 0 {
		unread = a.side.items[0].count
	}
	v.WindowTitle = "twtxter"
	if unread > 0 {
		v.WindowTitle = fmt.Sprintf("twtxter (%d)", unread)
	}
	base := a.renderPanes() + "\n" + a.renderStatus()
	layers := []*lipgloss.Layer{lipgloss.NewLayer(base)}
	for i, o := range a.overlays {
		box := o.View(a)
		w, h := lipgloss.Size(box)
		x := max((a.width-w)/2, 0)
		y := max((a.height-h)/3, 0)
		if fo, ok := o.(interface {
			position(a *App, w, h int) (int, int)
		}); ok {
			x, y = fo.position(a, w, h)
		}
		layers = append(layers, lipgloss.NewLayer(box).X(x).Y(y).Z(10+2*i))
		if c, ok := o.(*composer); ok {
			if menu, x, y := c.popup(a, x, y); menu != "" {
				layers = append(layers, lipgloss.NewLayer(menu).X(x).Y(y).Z(11+2*i))
			}
		}
	}
	if t := a.renderToasts(); t != "" {
		w, _ := lipgloss.Size(t)
		layers = append(layers, lipgloss.NewLayer(t).X(max(a.width-w-1, 0)).Y(1).Z(100))
	}
	frame := lipgloss.NewCompositor(layers...).Render()
	if !a.unicodeCore {
		frame = stableWidths(frame)
	}
	v.SetContent(frame)
	return v
}

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (a *App) spinner() string {
	return spinFrames[a.spinFrame%len(spinFrames)]
}

// layout computes pane widths for the current terminal size.
func (a *App) layout() (sideW, listW, threadW int, rail bool) {
	W := a.width
	if a.maximized {
		switch a.focus {
		case paneThread:
			return 0, 0, W, false
		case paneSide:
			return W, 0, 0, false
		}
		return 0, W, 0, false
	}
	switch {
	case W >= 140:
		if !a.sideHidden {
			sideW = a.cfg.UI.SidebarWidth
		}
	case W >= 100:
		if !a.sideHidden {
			sideW, rail = 6, true
		}
	default:
		if a.pushed {
			return 0, 0, W, false
		}
		if a.focus == paneSide && !a.sideHidden {
			return W, 0, 0, false
		}
		return 0, W, 0, false
	}
	// The list is an inbox of compact rows; the reading pane gets the rest.
	rest := W - sideW
	threadW = rest * a.cfg.UI.ThreadRatio / 100
	listW = rest - threadW
	if listW < 38 && rest >= 38+40 {
		listW = 38
		threadW = rest - listW
	}
	return sideW, listW, threadW, rail
}

func (a *App) renderPanes() string {
	H := a.height - 1
	sideW, listW, threadW, rail := a.layout()
	var cols []string
	x := 0
	a.rects = map[pane]rect{}
	if sideW > 0 {
		title := "twtxter"
		if rail {
			title = ""
		}
		content := a.renderSidebar(sideW-2, H-2, a.focus == paneSide, rail)
		cols = append(cols, a.st.box(title, "", content, sideW, H, a.focus == paneSide))
		a.rects[paneSide] = rect{x, 0, sideW, H}
		x += sideW
	}
	if listW > 0 {
		title, right := a.listTitle(listW - 2)
		// The open row stays marked (dimmed) while another pane has focus.
		a.inactiveSel = !(a.focus == paneList || a.focus == paneSide || a.width < 100)
		content := a.list.render(listW-2, H-2, func(it item, sel bool) string {
			return a.drawItem(it, listW-2, sel, false)
		})
		a.inactiveSel = false
		cols = append(cols, a.st.box(title, right, content, listW, H, a.focus == paneList))
		a.rects[paneList] = rect{x, 0, listW, H}
		x += listW
	}
	if threadW > 0 {
		var title, right, content string
		if pf, sg := a.previewTarget(); a.thread.th == nil && (pf != nil || sg != nil) {
			title, right = "Preview", ""
			content = a.renderPreview(pf, sg, threadW-2, H-2)
		} else {
			// The title says whether the selected twt goes on past the
			// pane, so it comes after the render that finds out.
			content = a.renderThread(a.thread, threadW-2, H-2, a.focus == paneThread)
			title, right = a.threadTitle()
		}
		cols = append(cols, a.st.box(title, right, content, threadW, H, a.focus == paneThread))
		a.rects[paneThread] = rect{x, 0, threadW, H}
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, cols...)
}

// listTitle returns the list pane's title and the note for the right of
// its top border: the unread count with a hint for marking the view read
// (shortened to fit width, the pane's inner width).
func (a *App) listTitle(width int) (string, string) {
	title := viewName(a.ix, a.view.kind)
	switch a.view.kind {
	case vTimeline, vPod:
		if a.viewGrouped() {
			title += " · conversations"
		}
	case vFeed:
		if f := a.ix.Feeds[a.view.feedID]; f != nil {
			title = f.DisplayNick()
		}
	case vSearch:
		title = "Search: " + a.view.query
	}
	n := a.listUnread()
	if n == 0 {
		if a.view.kind == vSearch {
			n := fmt.Sprintf("%d results", len(a.search))
			if len(a.search) == 1 {
				n = "1 result"
			}
			if a.searchDates != "" {
				n += " " + a.searchDates
			}
			return title, a.st.muted.Render(n)
		}
		return title, ""
	}
	count := a.st.unread.Render(fmt.Sprintf("%d unread", n))
	key := a.keys.First(ActAllRead)
	if key == "" {
		return title, count
	}
	full := count + a.st.faint.Render(" · ") + a.st.key.Render(key) + a.st.faint.Render(" mark read")
	// The border holds "─ title " on the left and " note ─" on the right.
	if 3+ansi.StringWidth(title)+ansi.StringWidth(full)+3+4 <= width {
		return title, full
	}
	return title, count
}

// listUnread counts the unread twts the list shows: exactly what "mark
// this view as read" would mark.
func (a *App) listUnread() int {
	n := 0
	for _, it := range a.list.items {
		switch v := it.(type) {
		case twtItem:
			if !v.t.Read {
				n++
			}
		case convItem:
			n += v.c.Unread()
		}
	}
	return n
}

func (s *sidebar) count(k viewKind) int {
	for _, it := range s.items {
		if it.v.kind == k && !it.header {
			return it.count
		}
	}
	return 0
}

func (a *App) threadTitle() (string, string) {
	p := a.thread
	if p.th == nil {
		return "Thread", ""
	}
	mode := "tree"
	if p.flat {
		mode = "flat"
	}
	right := a.st.muted.Render(fmt.Sprintf("%d %s · %s", p.th.Size, plural(p.th.Size, "twt", "twts"), mode))
	// A twt taller than the pane: point to the rest of it.
	switch below, above := p.more(); {
	case below:
		right += a.st.muted.Render(" · ") + a.st.accent.Render("↓ more")
	case above:
		right += a.st.muted.Render(" · ") + a.st.accent.Render("↑ more")
	}
	return "Thread (#" + p.root + ")", right
}

func (a *App) renderStatus() string {
	st := a.st
	name := strings.ToUpper(viewName(a.ix, a.view.kind))
	left := st.pill.Render(name)
	type part struct {
		s     string
		spare int // over 0: may go when space is short, the highest first
	}
	var parts []part
	add := func(s string, spare int) { parts = append(parts, part{s, spare}) }
	if a.several && !a.onPod() {
		add(st.muted.Render(a.who()), 0)
	}
	switch {
	case a.onPod():
		add(a.podStatus(), 0)
	case a.syncing:
		prog := ""
		if a.syncTotal > 0 {
			prog = fmt.Sprintf(" %d/%d", a.syncDone, a.syncTotal)
		}
		add(st.accent.Render(a.spinner())+st.muted.Render(" syncing"+prog), 1)
	case !a.lastSync.IsZero():
		s := "↻ synced " + relTime(a.lastSync, a.now)
		if s == "↻ synced now" {
			s = "↻ synced just now"
		}
		add(st.muted.Render(s), 1)
	}
	more := a.elsewhere()
	if more != "" {
		add(more, 0)
	}
	follows := 0
	errs := 0
	for _, f := range a.ix.Feeds {
		if f.Kind == store.KindFollow {
			follows++
			if f.Error != "" {
				errs++
			}
		}
	}
	add(st.faint.Render(fmt.Sprintf("%d feeds", follows)), 2)
	if errs > 0 {
		add(st.err.Render(fmt.Sprintf("%d failing", errs)), 0)
	}
	if a.hooksRunning > 0 {
		add(st.accent.Render(a.spinner())+st.muted.Render(" publishing"), 0)
	} else if a.sending > 0 {
		add(st.accent.Render(a.spinner())+st.muted.Render(" sending"), 0)
	} else if hold := a.holdStatus(); hold != "" {
		add(hold, 0)
	} else if a.svc.Unpublished() {
		add(st.warn.Render("⇡ unpublished ("+a.keys.Keys(ActRetryHook)+")"), 0)
	}
	line := func() string {
		ss := make([]string, len(parts))
		for i, p := range parts {
			ss[i] = p.s
		}
		return left + " " + strings.Join(ss, st.faint.Render(" · "))
	}
	hints := a.hints()
	// What's new in the other accounts takes the place of what matters less.
	for spare := 2; spare > 0 && more != "" && ansi.StringWidth(line())+ansi.StringWidth(hints) >= a.width; spare-- {
		parts = slices.DeleteFunc(parts, func(p part) bool { return p.spare == spare })
	}
	return headerLine(line(), hints, a.width)
}

// hints are the contextual key hints in the status bar. When they don't
// fit in half the width, the least useful go first.
func (a *App) hints() string {
	k := a.keys
	type hint struct {
		s    string
		keep int // higher stays longer
	}
	h := func(act Action, desc string, keep int) hint {
		return hint{a.st.key.Render(k.First(act)) + " " + a.st.keyDesc.Render(desc), keep}
	}
	// The author's profile, unless it's your own feed or already on screen.
	var profile []hint
	if f := a.selectedFeed(); f != nil && f.ID != 0 && f.Kind != store.KindOwn &&
		!(a.view.kind == vFeed && a.view.feedID == f.ID) && k.First(ActProfile) != "" {
		profile = append(profile, h(ActProfile, "profile", 3))
	}
	var hs []hint
	switch a.focus {
	case paneThread:
		hs = append(hs, h(ActReply, "reply", 9), h(ActBranch, "branch", 8))
		hs = append(hs, profile...)
		hs = append(hs, h(ActOpen, "zoom", 2), h(ActThreadMode, "tree/flat", 1))
	case paneSide:
		hs = append(hs, h(ActOpen, "open", 9), h(ActNew, "new", 8))
	default:
		hs = append(hs, h(ActNew, "new", 8), h(ActReply, "reply", 9))
		hs = append(hs, profile...)
		hs = append(hs, h(ActNextUnread, "next unread", 2))
	}
	hs = append(hs, h(ActPalette, "commands", 5), h(ActHelp, "help", 6))
	join := func() string {
		ss := make([]string, len(hs))
		for i, x := range hs {
			ss[i] = x.s
		}
		return strings.Join(ss, "  ")
	}
	s := join()
	for ansi.StringWidth(s) > a.width/2 && len(hs) > 2 {
		drop := 0
		for i, x := range hs {
			if x.keep < hs[drop].keep {
				drop = i
			}
		}
		hs = append(hs[:drop], hs[drop+1:]...)
		s = join()
	}
	return s + " "
}
