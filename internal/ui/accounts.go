package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/pod"
)

// Several accounts (see config/accounts.go). One is open at a time: to
// switch, the interface quits as it does for good, so everything that waits
// is published or sent first, and says where to go next. The program then
// opens it again on that account.

// Switch is what to open once the interface quits.
type Switch struct {
	Account string   // its name; "" for the one used last that's still there
	Setup   bool     // set up a local feed instead
	Checked bool     // the local feed was just found not to be on a pod
	Fresh   bool     // the local feed is another one than before
	Notes   []string // what to say there
	// After runs once this account is closed, without waiting for it: it
	// gives up a token this one may still need to quit.
	After func()
}

// Switched reports whether the interface quit to open something else, and
// what.
func (a *App) Switched() (Switch, bool) {
	if a.next == nil {
		return Switch{}, false
	}
	return *a.next, true
}

// switchTo quits to open something else. If quitting fails, because your
// feed can't be published, it stays here (see stay).
func (a *App) switchTo(s Switch) tea.Cmd {
	a.next = &s
	return a.quit()
}

// stay gives up quitting, and switching if that was why. It says so in the
// second case: what went wrong is told apart from this.
func (a *App) stay() tea.Cmd {
	a.quitting = false
	if a.next == nil {
		return nil
	}
	a.next = nil
	return a.toast(toastWarn, "Still on "+a.who()+": switch again once that works")
}

// accountList is every account there is now, with the configuration they
// come from. The one open is always in it.
func (a *App) accountList() (*config.Config, []config.Account) {
	here := config.Account{Pod: a.cfg.Pod}
	if here.Local() {
		here.Me = a.cfg.Me
	}
	if a.cfg.Path == "" {
		return a.cfg, []config.Account{here}
	}
	cfg, _, err := config.Load(a.cfg.Path)
	if err != nil {
		return a.cfg, []config.Account{here}
	}
	list, _ := cfg.Accounts()
	if !slices.ContainsFunc(list, a.isOpen) {
		list = append([]config.Account{here}, list...)
	}
	return cfg, list
}

// isOpen reports whether an account is the one open.
func (a *App) isOpen(acc config.Account) bool {
	return acc.Is(config.Account{Pod: a.cfg.Pod}.Name())
}

// accountLabel is how an account is shown: "nick@host", also for a local
// feed.
func accountLabel(acc config.Account) string {
	if acc.Local() {
		return acc.Me.Nick + "@" + hostOf(acc.Me.URL)
	}
	return acc.Name()
}

// who is the account open, as shown.
func (a *App) who() string { return accountLabel(config.Account{Pod: a.cfg.Pod, Me: a.cfg.Me}) }

// namesAccount reports whether to say whose account it is: there's more
// than one, or it's on a pod, where nothing else shows the nick.
func (a *App) namesAccount() bool { return a.several || a.onPod() }

// The picker.

// accountRow is an account in the picker, or something else to do there.
type accountRow struct {
	acc    *config.Account
	label  string
	detail string
	why    string // set: it can't be opened, and this is why
	run    func() tea.Cmd
}

type accountsOverlay struct {
	rows     []accountRow
	cursor   int
	system   bool // the local feed is the server's own setup
	check    core.PodCheck
	checking bool   // looking whether the local feed is on a pod
	said     string // what a key just met
}

// localCheckedMsg is whether the local feed is on a pod; err is nil if not.
type localCheckedMsg struct {
	o   *accountsOverlay
	err *core.PodFeedError
}

func (a *App) openAccounts() tea.Cmd {
	a.overlays = append(a.overlays, a.newAccounts())
	return nil
}

func (a *App) newAccounts() *accountsOverlay {
	cfg, list := a.accountList()
	o := &accountsOverlay{system: cfg.SystemMe, check: core.NewPodCheck(a.paths.DataDir, list, a.svc.Fetcher, a.version)}
	for i := range list {
		acc := list[i]
		r := accountRow{acc: &acc, label: accountLabel(acc)}
		if acc.Local() {
			r.detail = "local feed, " + shortPath(config.ExpandHome(acc.Me.FeedFile))
			if !o.system && !a.isOpen(acc) {
				if e := o.check.Connected(core.LocalURLs(acc.Me)...); e != nil {
					r.why = e.Error()
				}
			}
		} else if tok, err := pod.HomeOf(a.paths.DataDir, acc.Pod.URL, acc.Pod.Nick).Token(); err == nil && tok == "" && !a.isOpen(acc) {
			r.detail = "disconnected: open it to connect again"
		}
		if a.isOpen(acc) {
			o.cursor = i
		}
		o.rows = append(o.rows, r)
	}
	o.rows = append(o.rows, accountRow{label: "Add a pod account…", run: func() tea.Cmd { return a.openConnect(false) }})
	o.offerLocal(a)
	return o
}

// offerLocal adds setting up a local feed when there's none to open.
func (o *accountsOverlay) offerLocal(a *App) {
	for _, r := range o.rows {
		if r.acc != nil && r.acc.Local() && r.why == "" {
			return
		}
	}
	o.rows = append(o.rows, accountRow{label: "Set up a local feed…", run: func() tea.Cmd { return a.switchTo(Switch{Setup: true}) }})
}

func (o *accountsOverlay) move(d int) {
	n := o.cursor
	for range o.rows {
		n = (n + d + len(o.rows)) % len(o.rows)
		if o.rows[n].why == "" {
			o.cursor = n
			return
		}
	}
}

func (o *accountsOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	switch m := msg.(type) {
	case localCheckedMsg:
		if m.o != o || !o.checking {
			return false, nil
		}
		o.checking = false
		if m.err == nil {
			return true, a.switchTo(Switch{Account: config.LocalName, Checked: true})
		}
		for i := range o.rows {
			if r := &o.rows[i]; r.acc != nil && r.acc.Local() {
				r.why = m.err.Error()
			}
		}
		o.offerLocal(a)
		o.move(1)
	case tea.KeyPressMsg:
		k := m.String()
		if k == "esc" {
			return true, nil
		}
		if o.checking {
			return false, nil
		}
		o.said = ""
		switch k {
		case "up", "shift+tab":
			o.move(-1)
		case "down", "tab":
			o.move(1)
		case "enter":
			return o.choose(a, o.cursor)
		default:
			if len(k) == 1 && k[0] >= '1' && k[0] <= '9' {
				if i := int(k[0] - '1'); i < len(o.rows) && o.rows[i].acc != nil {
					return o.choose(a, i)
				}
			}
		}
	}
	return false, nil
}

// choose opens the account in a row, or does what the row says. A local
// feed is looked for first: one that's on a pod by now isn't opened.
func (o *accountsOverlay) choose(a *App, i int) (closed bool, cmd tea.Cmd) {
	r := o.rows[i]
	switch {
	case r.why != "":
		o.said = r.label + " can't be opened"
		return false, nil
	case r.acc == nil:
		return true, r.run()
	case a.isOpen(*r.acc):
		return true, nil
	case !r.acc.Local():
		return true, a.switchTo(Switch{Account: r.acc.Name()})
	case o.system:
		return true, a.switchTo(Switch{Account: config.LocalName, Checked: true})
	}
	o.cursor, o.checking = i, true
	check, urls, ctx := o.check, core.LocalURLs(r.acc.Me), a.ctx
	return false, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return localCheckedMsg{o, check.Find(ctx, urls...)}
	}
}

func (o *accountsOverlay) View(a *App) string {
	st := a.st
	w := min(70, a.width-4)
	inner := w - 4
	var lines []string
	text := func(s string) {
		for _, l := range wrapStyled(st.faint, s, inner-4) {
			lines = append(lines, "    "+l)
		}
	}
	actions := false
	for i, r := range o.rows {
		if r.acc == nil && !actions {
			actions = true
			lines = append(lines, "")
		}
		marker, label := "  ", st.muted.Render(r.label)
		switch {
		case r.why != "":
			label = st.faint.Render(r.label)
		case i == o.cursor:
			marker, label = st.accent.Render("› "), st.bold.Render(r.label)
		}
		num := "  "
		if r.acc != nil && i < 9 {
			num = st.faint.Render(fmt.Sprint(i+1) + " ")
		}
		if r.acc != nil && a.isOpen(*r.acc) {
			label += " " + st.success.Render("✓")
		}
		lines = append(lines, ansi.Truncate(marker+num+label, inner, "…"))
		switch {
		case o.checking && i == o.cursor:
			text("Looking for it at " + hostOf(r.acc.Me.URL) + "…")
		case r.why != "":
			text(r.why)
		case r.detail != "":
			text(r.detail)
		}
	}
	said := ""
	if o.said != "" {
		said = st.warn.Render(ansi.Truncate(o.said, inner, "…"))
	}
	lines = append(lines, said)
	return a.modal("Accounts", strings.Join(lines, "\n"), "↑↓ or 1–9 choose · ⏎ open · esc close", w)
}

func (o *accountsOverlay) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/4, 0)
}

// goToAccount opens an account from the commands: the picker shows how it
// goes when that takes a look first, or can't be done.
func (a *App) goToAccount(name string) tea.Cmd {
	o := a.newAccounts()
	for i, r := range o.rows {
		if r.acc != nil && r.acc.Is(name) {
			closed, cmd := o.choose(a, i)
			if !closed {
				a.overlays = append(a.overlays, o)
			}
			return cmd
		}
	}
	return a.openAccounts()
}

// nextAccount is the one that opens after disconnecting from this one, and
// false when none does. One it can tell to be on a pod isn't it.
func (a *App) nextAccount() (config.Account, bool) {
	cfg, list := a.accountList()
	check := core.NewPodCheck(a.paths.DataDir, list, nil, a.version)
	rest := slices.DeleteFunc(slices.Clone(list), func(acc config.Account) bool {
		return a.isOpen(acc) || acc.Local() && !cfg.SystemMe && check.Connected(core.LocalURLs(acc.Me)...) != nil
	})
	return config.ChooseAccount(rest, config.Recent(a.paths.DataDir, a.cfg.Path))
}
