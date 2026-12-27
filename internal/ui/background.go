package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"git.mills.io/fastidious/twtxter/internal/background"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/store"
)

// Hiding in the background (ctrl+z): the interface starts a twtxter in the
// background for its terminal and quits, giving the shell its prompt back.
// That one syncs on, every account, printing a line for each new twt and
// mention, until twtxter runs again (which stops it and opens the
// interface) or the terminal closes. See package background.

// bgShared is what the accounts in the background share: the terminal, and
// what they printed there.
type bgShared struct {
	several bool // there's more than one
	mu      sync.Mutex
	printed map[string]bool // twts, by hash: one in two timelines is printed once
}

func newBgShared(accounts int) *bgShared {
	return &bgShared{several: accounts > 1, printed: map[string]bool{}}
}

// maxNotices caps the lines printed for one batch of new twts.
const maxNotices = 5

// syncEvery is how often the background twtxter syncs, as the
// interface's tick does (feeds are fetched when they are due).
const syncEvery = 30 * time.Second

// canHide reports whether twtxter can hide in the background (tests
// replace it: they don't run in a terminal).
var canHide = background.Supported

// What a hide leaves in the store for the interface's next start. Quitting
// leaves the draft too.
const (
	keyHiddenDraft  = "hidden_draft"
	keyAwayNew      = "away_new"
	keyAwayMentions = "away_mentions"
)

// Hidden reports whether the interface quit to keep syncing in the
// background.
func (a *App) Hidden() bool { return a.hidden }

// hideInBackground starts a twtxter in the background and quits.
func (a *App) hideInBackground() tea.Cmd {
	if a.ix == nil {
		return nil
	}
	if a.hide == nil {
		return a.toast(toastWarn, "Can't keep syncing in the background: "+background.ErrUnsupported.Error())
	}
	if err := canHide(); err != nil {
		return a.toast(toastWarn, "Can't keep syncing in the background: "+err.Error())
	}
	t := background.Here()
	t.Term, t.Tmux, t.Dark = a.media.Caps.Term, a.media.Caps.Tmux, a.dark
	if err := a.hide(t); err != nil {
		return a.toast(toastErr, "Can't keep syncing in the background: "+err.Error())
	}
	a.hidden, a.next = true, nil
	st := a.svc.Store
	_ = st.Set(keyHiddenDraft, a.draft)
	_ = st.Set("session_end", time.Now().Format(time.RFC3339))
	return tea.Quit
}

// restoreHidden picks up what the last hide or quit left: the unsent
// draft, and how much arrived meanwhile (for a toast).
func (a *App) restoreHidden() {
	st := a.svc.Store
	if d := st.Get(keyHiddenDraft); d != "" {
		a.draft = d
		_ = st.Set(keyHiddenDraft, "")
	}
	n, m := awayCounts(st)
	if n == 0 && m == 0 {
		return
	}
	_ = st.Set(keyAwayNew, "")
	_ = st.Set(keyAwayMentions, "")
	var parts []string
	if n > 0 {
		parts = append(parts, fmt.Sprintf("%d new %s", n, plural(n, "twt", "twts")))
	}
	if m > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", m, plural(m, "mention", "mentions")))
	}
	a.awayNote = "While you were away: " + strings.Join(parts, " · ")
}

func awayCounts(st *store.Store) (twts, mentions int) {
	twts, _ = strconv.Atoi(st.Get(keyAwayNew))
	mentions, _ = strconv.Atoi(st.Get(keyAwayMentions))
	return twts, mentions
}

// RunBackground is the twtxter in the background: it syncs as the
// interface does and prints new twts and mentions to its stdout, the
// terminal it was hidden in (Options.Caps describes it, dark its mode),
// until ctx ends, or gone (asked every few seconds) reports the terminal
// gone. The first account is the one that was open: a publish of its feed
// held back by [publish] delay goes out on time.
func RunBackground(ctx context.Context, accounts []Options, dark bool, gone func() bool) error {
	shared := newBgShared(len(accounts))
	errs := make([]error, len(accounts))
	var wg sync.WaitGroup
	for i, o := range accounts {
		wg.Go(func() { errs[i] = runInBackground(ctx, o, shared, i == 0, dark, gone) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func runInBackground(ctx context.Context, o Options, shared *bgShared, wasOpen, dark bool, gone func() bool) error {
	a := New(o)
	a.bg, a.bgPublishes = shared, wasOpen
	if a.dark != dark {
		a.dark = dark
		a.applyTheme()
	}
	ix, err := a.svc.BuildIndex()
	if err != nil {
		return err
	}
	a.ix = ix
	a.news.Mentions(ix) // the mentions already there aren't news
	for _, t := range ix.All {
		a.bgMark = max(a.bgMark, t.ID)
	}
	a.bgNew, a.bgMentions = awayCounts(a.svc.Store)
	return a.runBackground(ctx, gone, 2*time.Second)
}

func (a *App) runBackground(ctx context.Context, gone func() bool, check time.Duration) error {
	tick := time.NewTicker(check)
	defer tick.Stop()
	defer a.stop()
	a.startLive() // a pod says when there's something to sync
	var synced time.Time
	due := func() bool {
		if !a.onPod() || synced.IsZero() {
			return time.Since(synced) >= syncEvery
		}
		select {
		case <-a.live:
			return true
		default:
			return time.Since(synced) >= syncEvery && a.svc.PodDue(time.Now())
		}
	}
	for {
		if gone() {
			return nil
		}
		if a.bgPublishes {
			a.publishHeld(ctx)
		}
		if due() && !a.svc.FeedMissing() {
			synced = time.Now()
			a.now = synced
			if a.syncOnce(ctx) && ctx.Err() == nil {
				ix, err := a.svc.BuildIndex()
				if err != nil {
					return err
				}
				a.ix = ix
				if a.backgroundNotices(a.news.Mentions(ix)) {
					st := a.svc.Store
					_ = st.Set(keyAwayNew, strconv.Itoa(a.bgNew))
					_ = st.Set(keyAwayMentions, strconv.Itoa(a.bgMentions))
				}
			}
		}
		if a.onPod() {
			if st, _ := a.svc.PodStatus(); st == core.PodLost {
				a.printOut("\r\n" + a.st.err.Render("[twtxter] "+a.svc.Pod.Host()+" disconnected this app"+a.bgWhose()+". Run twtxter to connect again.") + "\r\n")
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// syncOnce syncs the feeds that are due, reporting whether any twt was new.
func (a *App) syncOnce(ctx context.Context) (fresh bool) {
	ch := make(chan core.SyncEvent, 64)
	go a.svc.Sync(ctx, false, ch)
	for ev := range ch {
		if len(ev.New) > 0 {
			fresh = true
		}
	}
	return fresh
}

// backgroundNotices prints the twts that arrived since the last index:
// fresh are the new mentions (which include replies to you), shown first,
// then new twts of the feeds you follow. It reports whether there were
// any.
func (a *App) backgroundNotices(fresh []*store.Twt) bool {
	var mentions []*store.Twt
	mention := map[int64]bool{}
	for _, t := range fresh {
		if !a.bgPrinted[t.ID] {
			mentions = append(mentions, t)
			mention[t.ID] = true
		}
	}
	var news []*store.Twt // newest first, as the timeline is
	for _, t := range a.ix.Timeline() {
		if t.ID <= a.bgMark || a.bgPrinted[t.ID] || mention[t.ID] ||
			t.FeedKind != store.KindFollow || t.Read || t.Archived {
			continue
		}
		news = append(news, t)
	}
	if len(mentions)+len(news) == 0 {
		return false
	}
	a.bgNew += len(news)
	a.bgMentions += len(mentions)
	for _, t := range slices.Concat(mentions, news) {
		a.bgPrinted[t.ID] = true
	}
	news = a.bg.unprinted(mentions, news)
	shown := slices.Concat(mentions, news)
	total := len(shown)
	if total == 0 {
		return true // another account's timeline had them
	}
	// Mentions first, then the newest; printed oldest first, as a log.
	if len(shown) > maxNotices {
		shown = shown[:maxNotices]
	}
	slices.SortStableFunc(shown, func(x, y *store.Twt) int { return x.Created.Compare(y.Created) })

	width := a.outWidth()
	lines := make([]string, 0, len(shown)+1)
	for _, t := range shown {
		lines = append(lines, a.noticeLine(t, mention[t.ID], width))
	}
	if more := total - len(shown); more > 0 {
		lines = append(lines, a.st.faint.Render(fmt.Sprintf("[twtxter] …and %d more new %s", more, plural(more, "twt", "twts"))))
	}
	// Start on a line of our own: the cursor may be after a prompt.
	a.printOut("\r\n" + strings.Join(lines, "\r\n") + "\r\n")
	if len(mentions) > 0 {
		said := mentionSummary(a.authorNick(mentions[0]), len(mentions))
		if a.bg.several {
			said = a.who() + ": " + said
		}
		if seq := a.terminalNotification("twtxter", said); seq != "" {
			a.bg.mu.Lock()
			_, _ = io.WriteString(a.out, seq)
			a.bg.mu.Unlock()
		}
	}
	return true
}

// unprinted leaves out of news what another account printed, and takes
// note of what's printed now. Mentions are always printed: each says whose
// it is.
func (b *bgShared) unprinted(mentions, news []*store.Twt) []*store.Twt {
	b.mu.Lock()
	defer b.mu.Unlock()
	news = slices.DeleteFunc(news, func(t *store.Twt) bool { return b.printed[t.Hash] })
	for _, t := range slices.Concat(mentions, news) {
		b.printed[t.Hash] = true
	}
	return news
}

// bgWhose names the account when there are several: " (ada@pod.example)".
func (a *App) bgWhose() string {
	if !a.bg.several {
		return ""
	}
	return " (" + a.who() + ")"
}

// noticeLine is the line printed for a twt in the background:
// "[twtxter] 14:03 lyse: Shipped the new tt2 release…".
func (a *App) noticeLine(t *store.Twt, mention bool, width int) string {
	st := a.st
	when := t.Created.Local()
	stamp := when.Format("15:04")
	if y, m, d := when.Date(); y != a.now.Year() || m != a.now.Month() || d != a.now.Day() {
		stamp = when.Format("Jan 2 15:04")
	}
	line := st.faint.Render("[twtxter] "+stamp+" ") + st.author(t.FeedURL).Render(a.authorNick(t))
	if mention {
		you := "you"
		if a.bg.several {
			you = a.who()
		}
		line += " " + st.mentionMe.Render("mentioned "+you)
	}
	line += st.faint.Render(":") + " " + strings.Join(strings.Fields(a.snippet(t)), " ")
	return ansi.Truncate(line, width, "…")
}

// printOut writes to the terminal outside of Bubble Tea, downsampling
// colours to what it supports.
func (a *App) printOut(s string) {
	a.bg.mu.Lock()
	defer a.bg.mu.Unlock()
	_, _ = lipgloss.Fprint(a.out, s)
}

// outWidth is the width of the terminal printOut writes to.
func (a *App) outWidth() int {
	if f, ok := a.out.(*os.File); ok {
		if w, _, err := term.GetSize(int(f.Fd())); err == nil && w > 0 {
			return w
		}
	}
	if a.width > 0 {
		return a.width
	}
	return 80
}
