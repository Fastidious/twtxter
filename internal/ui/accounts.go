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
	Skip    string   // not this one then: it can't be opened now
	Setup   bool     // set up a local feed instead
	Checked bool     // the local feed was just found not to be on a pod
	Fresh   bool     // the local feed was just set up
	Notes   []string // what to say there
	// After runs once this account is closed, without waiting for it: it
	// gives up a token this one may still need to quit.
	After func()
	// Remove is the local feed to take out first: the one left.
	Remove *config.Account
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
	still := "Still on " + a.who() + ": switch again once that works"
	if a.next.Remove != nil {
		still = a.who() + " wasn't removed: try again once that works"
	}
	a.next = nil
	return a.toast(toastWarn, still)
}

// accountList is every account there is now, with the configuration they
// come from. The one open is always in it.
func (a *App) accountList() (*config.Config, []config.Account) {
	here := a.account()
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

// account is the one open.
func (a *App) account() config.Account {
	acc := a.cfg.Account
	if acc.Pod = a.cfg.Pod; acc.Local() {
		acc.Me, acc.System = a.cfg.Me, a.cfg.SystemMe
	}
	return acc
}

// isOpen reports whether an account is the one open.
func (a *App) isOpen(acc config.Account) bool { return acc.Is(a.account().Name()) }

// who is the account open, as shown.
func (a *App) who() string { return a.account().Label() }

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
	check    core.PodCheck
	checking bool   // looking whether the local feed at the cursor is on a pod
	said     string // what a key just met
}

// localCheckedMsg is whether the local feed chosen is on a pod; err is nil
// if not.
type localCheckedMsg struct {
	o   *accountsOverlay
	err *core.PodFeedError
}

func (a *App) openAccounts() tea.Cmd {
	a.overlays = append(a.overlays, a.newAccounts())
	return nil
}

func (a *App) newAccounts() *accountsOverlay {
	_, list := a.accountList()
	o := &accountsOverlay{check: core.NewPodCheck(a.paths.DataDir, list, a.svc.Fetcher, a.version)}
	for i := range list {
		acc := list[i]
		r := accountRow{acc: &acc, label: acc.Label()}
		if acc.Local() {
			r.detail = "local feed, " + shortPath(config.ExpandHome(acc.Me.FeedFile))
			if !acc.System && !a.isOpen(acc) {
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
	o.rows = append(o.rows,
		accountRow{label: "Add a pod account…", run: func() tea.Cmd { return a.openConnect(false) }},
		accountRow{label: "Set up a local feed…", run: a.addFeed})
	return o
}

// addFeed sets up another local feed.
func (a *App) addFeed() tea.Cmd { return a.switchTo(Switch{Setup: true}) }

func (o *accountsOverlay) move(d int) { o.cursor = (o.cursor + d + len(o.rows)) % len(o.rows) }

func (o *accountsOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	switch m := msg.(type) {
	case localCheckedMsg:
		if m.o != o || !o.checking {
			return false, nil
		}
		o.checking = false
		r := &o.rows[o.cursor]
		if m.err == nil {
			return true, a.switchTo(Switch{Account: r.acc.Name(), Checked: true})
		}
		r.why = m.err.Error()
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
		case "d", "delete":
			r := o.rows[o.cursor]
			switch {
			case r.acc == nil:
				return false, nil
			case r.acc.System:
				o.said = "This server's setup gives you that feed"
				return false, nil
			}
			return true, a.removeAccount(*r.acc)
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
	o.cursor = i
	r := o.rows[i]
	switch {
	case r.why != "":
		o.said = r.label + " can't be opened: d removes it"
		return false, nil
	case r.acc == nil:
		return true, r.run()
	case a.isOpen(*r.acc):
		return true, nil
	case !r.acc.Local():
		return true, a.switchTo(Switch{Account: r.acc.Name()})
	case r.acc.System:
		return true, a.switchTo(Switch{Account: r.acc.Name(), Checked: true})
	}
	o.checking = true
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
		if i == o.cursor {
			marker, label = st.accent.Render("› "), st.bold.Render(r.label)
		}
		if r.why != "" {
			label = st.faint.Render(r.label)
		}
		num := "  "
		if r.acc != nil && i < 9 {
			num = st.faint.Render(fmt.Sprint(i+1) + " ")
		}
		if r.acc != nil {
			if a.isOpen(*r.acc) {
				label += " " + st.success.Render("✓")
			}
			unread, mentions := a.toRead(*r.acc)
			if s := readText(unread, mentions); s != "" {
				style := st.unread
				if mentions > 0 {
					style = st.mentionMe
				}
				label += "  " + style.Render(s)
			}
		}
		lines = append(lines, ansi.Truncate(marker+num+label, inner, "…"))
		switch {
		case o.checking && i == o.cursor:
			text("Looking for it at " + hostOf(r.acc.Me.URL) + "…")
		case r.why != "":
			text(r.why)
		default:
			if d := a.rowDetail(r); d != "" {
				text(d)
			}
		}
	}
	said := ""
	if o.said != "" {
		said = st.warn.Render(ansi.Truncate(o.said, inner, "…"))
	}
	lines = append(lines, said)
	return a.modal("Accounts", strings.Join(lines, "\n"), "↑↓ or 1–9 choose · ⏎ open · d remove · esc close", w)
}

// rowDetail is what a row says under its account.
func (a *App) rowDetail(r accountRow) string {
	if r.acc != nil {
		switch o := a.otherNamed(r.acc.Name()); {
		case o == nil:
		case o.at.Lost:
			return "disconnected: open it to connect again"
		case o.at.Missing:
			return r.detail + ": the file is missing"
		case o.at.Copying:
			return "copying the account…"
		}
	}
	return r.detail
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

// Removing an account.

// accountRemovedMsg reports that an account that isn't open was removed.
type accountRemovedMsg struct {
	note string
	err  error
}

// removeAccount asks, and takes an account out of twtxter.
func (a *App) removeAccount(acc config.Account) tea.Cmd {
	open, who := a.isOpen(acc), acc.Label()
	if !acc.Local() {
		if open {
			return a.disconnectPod()
		}
		return a.confirm("Disconnect "+who+"?", podLeaveText(who), "Disconnect", func() tea.Cmd {
			a.unwatch(func(b config.Account) bool { return b.Is(acc.Name()) })
			path, dataDir, version := a.cfg.Path, a.paths.DataDir, a.version
			return tea.Batch(a.toast(toastInfo, "Disconnecting…"), func() tea.Msg {
				note, err := leavePod(path, dataDir, acc.Pod, func(ctx context.Context) error {
					token, err := pod.HomeOf(dataDir, acc.Pod.URL, acc.Pod.Nick).Token()
					if err != nil || token == "" {
						return err // no token: it's disconnected already
					}
					return pod.New(acc.Pod.URL, token, version).Disconnect(ctx)
				})
				return accountRemovedMsg{note, err}
			})
		})
	}
	where := acc.File
	if where == "" {
		where = a.cfg.Path
	}
	file := shortPath(config.ExpandHome(acc.Me.FeedFile))
	text := "twtxter forgets this local feed: its settings in " + shortPath(where) + ", the publish command included. The feed file, " + file + ", stays where it is, and so does what's published."
	if open {
		if a.svc.Unpublished() {
			text += "\n\nIt has changes that aren't published yet."
		}
		text += "\n\n" + a.afterwards()
	}
	return a.confirm("Remove "+who+"?", text, "Remove", func() tea.Cmd {
		note := "Removed " + who + ". Its feed file is still " + file
		if open {
			return a.switchTo(Switch{Remove: &acc, Notes: []string{note}})
		}
		a.unwatch(func(b config.Account) bool { return b.Is(acc.Name()) })
		return a.onAccountRemoved(accountRemovedMsg{note, config.RemoveLocal(a.cfg.Path, acc)})
	})
}

func (a *App) onAccountRemoved(m accountRemovedMsg) tea.Cmd {
	if m.err != nil {
		return tea.Batch(a.toast(toastErr, "Not removed: "+m.err.Error()), a.watchOthers())
	}
	_, list := a.accountList()
	a.several = len(list) > 1
	return a.toast(toastOK, m.note)
}

// afterwards says what opens once this account is gone.
func (a *App) afterwards() string {
	switch next, ok := a.nextAccount(); {
	case !ok:
		return "You can then connect to another account, or set up a feed of your own."
	case next.Local():
		return "It goes back to your feed in " + shortPath(config.ExpandHome(next.Me.FeedFile)) + "."
	default:
		return "It opens " + next.Label() + " instead."
	}
}

// podLeaveText says what disconnecting means.
func podLeaveText(who string) string {
	return "twtxter stops showing your account " + who + ". Nothing changes on the pod, and the copy on this computer stays, so connecting again is quick."
}

// leavePod takes an account on a pod out of the configuration at path, has
// disconnect tell the pod, and forgets the token.
func leavePod(path, dataDir string, account config.Pod, disconnect func(context.Context) error) (note string, err error) {
	// First here: whatever happens next, twtxter is disconnected.
	if err := config.RemovePod(path, account); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	note = "Disconnected from " + pod.Host(account.URL) + " as " + account.Nick
	if err := disconnect(ctx); err != nil {
		note += ", but it couldn't be told: remove this app there too, in Settings, Connected apps"
	}
	if err := pod.HomeOf(dataDir, account.URL, account.Nick).Forget(); err != nil {
		note += " (its key is still on this computer: " + err.Error() + ")"
	}
	return note, nil
}

// nextAccount is the one that opens after leaving this one for good, and
// false when none does. One it can tell to be on a pod isn't it.
func (a *App) nextAccount() (config.Account, bool) {
	_, list := a.accountList()
	check := core.NewPodCheck(a.paths.DataDir, list, nil, a.version)
	rest := slices.DeleteFunc(slices.Clone(list), func(acc config.Account) bool {
		return a.isOpen(acc) || acc.Local() && !acc.System && check.Connected(core.LocalURLs(acc.Me)...) != nil
	})
	return config.ChooseAccount(rest, config.Recent(a.paths.DataDir, a.cfg.Path))
}
