package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/pod"
)

// Connecting to an account on a pod, from the interface or in the
// first-run setup: enter the pod's address, open the link it gives in a
// browser, on any device, sign in there and approve. twtxter never sees a
// password, only a token of its own that the pod can take back.

type connectStep int

const (
	connectAddress connectStep = iota // which pod?
	connectAsking                     // asking it for a code
	connectWaiting                    // for the approval
	connectFailed                     // denied, or too late
)

const connectWidth = 74

type connector struct {
	st      *styles
	paths   config.Paths
	version string
	width   int

	step   connectStep
	form   *form
	client *pod.Client
	code   pod.Code
	why    string // what went wrong
	said   string // what a key just did
	add    bool   // another account, next to those here
	gen    int    // tells this attempt's answers from earlier ones'
	ctx    context.Context
	stop   context.CancelFunc
	frame  int

	account *config.Pod // connected: whose account it is
	had     bool        // it was here already
}

// The messages are for the connector they name, and its current attempt.
type (
	connectCodeMsg struct {
		c    *connector
		gen  int
		code pod.Code
		err  error
	}
	connectPollMsg struct {
		c   *connector
		gen int
		got pod.Connected
		err error
	}
	connectTickMsg struct {
		c   *connector
		gen int
	}
)

func newConnector(st *styles, paths config.Paths, version string, width int, address, more string) *connector {
	c := &connector{st: st, paths: paths, version: version, width: min(connectWidth, width)}
	c.build(address, more)
	return c
}

func (c *connector) build(address, more string) {
	fm := &form{st: c.st, title: "Connect to a pod", width: c.width}
	fm.intro = "A pod is a website that runs twtxter-web and keeps your account, such as twtxter.com. twtxter shows that account here: the same timeline, bookmarks and follows, and what you read in one is read in the other.\n\nYou sign in in your browser. twtxter never sees your password."
	if more != "" {
		fm.intro += "\n\n" + more
	}
	fm.addInput("The pod's address", "The website where you have your account.", "twtxter.com", address)
	fm.footer = "enter continue · esc cancel"
	fm.submit = func(v []string) (tea.Cmd, string) {
		u, err := pod.Address(v[0])
		if err != nil {
			return nil, capitalize(err.Error())
		}
		return c.ask(u), ""
	}
	fm.start()
	c.form = fm
}

// appName is how the pod's list of connected apps tells this computer from
// others.
func appName() string {
	host, err := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	if err != nil || host == "" {
		return "twtxter"
	}
	return "twtxter on " + host
}

// ask has the pod at u make a code.
func (c *connector) ask(u string) tea.Cmd {
	c.end()
	c.gen++
	c.step, c.said = connectAsking, ""
	c.client = pod.New(u, "", c.version)
	c.ctx, c.stop = context.WithCancel(context.Background())
	client, ctx, gen := c.client, c.ctx, c.gen
	return tea.Batch(c.tick(), func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		code, err := client.Connect(ctx, appName())
		return connectCodeMsg{c, gen, code, err}
	})
}

// end stops asking.
func (c *connector) end() {
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
}

func (c *connector) tick() tea.Cmd {
	gen := c.gen
	return tea.Tick(90*time.Millisecond, func(time.Time) tea.Msg { return connectTickMsg{c, gen} })
}

// poll asks after a while whether the request was approved.
func (c *connector) poll(after time.Duration) tea.Cmd {
	client, ctx, gen, device := c.client, c.ctx, c.gen, c.code.DeviceCode
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(after):
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		got, err := client.Poll(ctx, device)
		return connectPollMsg{c, gen, got, err}
	}
}

func (c *connector) interval() time.Duration {
	return time.Duration(max(c.code.Interval, 1)) * time.Second
}

func (c *connector) left() time.Duration {
	return time.Until(time.UnixMilli(c.code.ExpiresAt))
}

// update handles a message; done closes the connector, with account set if
// it connected.
func (c *connector) update(msg tea.Msg) (done bool, cmd tea.Cmd) {
	switch m := msg.(type) {
	case connectTickMsg:
		if m.c != c || m.gen != c.gen || c.step != connectAsking && c.step != connectWaiting {
			return false, nil
		}
		c.frame++
		if c.step == connectWaiting && c.left() <= 0 {
			c.fail("Nobody approved it in time.")
			return false, nil
		}
		return false, c.tick()
	case connectCodeMsg:
		if m.c != c || m.gen != c.gen || c.step != connectAsking {
			return false, nil
		}
		if m.err != nil {
			c.end()
			c.step, c.form.err = connectAddress, c.noCode(m.err)
			return false, nil
		}
		c.code, c.step = m.code, connectWaiting
		return false, c.poll(c.interval())
	case connectPollMsg:
		if m.c != c || m.gen != c.gen || c.step != connectWaiting {
			return false, nil
		}
		var e *pod.Error
		switch {
		case pod.Is(m.err, pod.CodeDenied):
			c.fail("The request was denied in the browser.")
		case pod.Is(m.err, pod.CodeExpired) || pod.Refused(m.err):
			c.fail("The code isn't valid any more.")
		case errors.As(m.err, &e) && e.RetryAfter > c.interval():
			return false, c.poll(e.RetryAfter)
		case m.err != nil || m.got.Pending: // not reaching it for a moment is fine
			return false, c.poll(c.interval())
		default:
			return c.connected(m.got)
		}
		return false, nil
	case tea.KeyPressMsg:
		return c.key(m)
	}
	if c.step == connectAddress {
		_, cmd = c.form.update(msg)
	}
	return false, cmd
}

func (c *connector) key(k tea.KeyPressMsg) (done bool, cmd tea.Cmd) {
	switch c.step {
	case connectAddress:
		closed, cmd := c.form.update(k)
		if closed && c.step == connectAddress { // esc, rather than submitted
			return true, nil
		}
		return false, cmd
	case connectAsking:
		if k.String() == "esc" {
			c.back()
		}
	case connectWaiting:
		switch k.String() {
		case "esc":
			c.back()
		case "enter", "o":
			c.said = "Opened it in your browser."
			return false, openURL(c.code.URL)
		case "c", "y":
			c.said = "Copied the link."
			return false, tea.SetClipboard(c.code.URL)
		}
	case connectFailed:
		switch k.String() {
		case "enter":
			return false, c.ask(c.client.URL)
		case "esc":
			c.back()
		}
	}
	return false, nil
}

func (c *connector) back() {
	c.end()
	c.gen++
	c.step, c.form.err = connectAddress, ""
}

func (c *connector) fail(why string) {
	c.end()
	c.step, c.why = connectFailed, why
}

// connected keeps the account's token, and adds the account to the config
// unless it's there already.
func (c *connector) connected(got pod.Connected) (bool, tea.Cmd) {
	c.end()
	account := config.Pod{URL: c.client.URL, Nick: got.Nick}
	home := pod.HomeOf(c.paths.DataDir, account.URL, account.Nick)
	was, _ := home.Token()
	if cfg, _, err := config.Load(c.paths.ConfigFile); err == nil {
		list, _ := cfg.Accounts()
		c.had = slices.ContainsFunc(list, func(a config.Account) bool { return a.Is(account.Name()) })
	}
	err := home.SaveToken(got.Token)
	if err == nil {
		if err = config.AddPod(c.paths.ConfigFile, account); err != nil && was != "" {
			_ = home.SaveToken(was)
		}
	}
	if err != nil {
		c.fail("The pod approved it, but it couldn't be saved here: " + err.Error())
		return false, c.forget(got.Token)
	}
	c.account = &account
	if was != "" && was != got.Token {
		return true, c.forget(was)
	}
	return true, nil
}

// forget gives a token back, so the pod isn't left with an app nobody uses.
func (c *connector) forget(token string) tea.Cmd {
	client := pod.New(c.client.URL, token, c.version)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Disconnect(ctx)
		return nil
	}
}

// noCode says why the pod didn't give a code.
func (c *connector) noCode(err error) string {
	var gone *pod.Unreachable
	if errors.As(err, &gone) {
		return fmt.Sprintf("Can't reach %s: %v", c.client.Host(), gone)
	}
	return podSays(err, c.client)
}

// view draws the connector, its form in at most maxH rows (see form.view).
func (c *connector) view(maxH int) string {
	st := c.st
	inner := c.width - 4
	para := func(text string) string { return strings.Join(wrapStyled(st.muted, text, inner), "\n") }
	spin := st.accent.Render(spinFrames[c.frame%len(spinFrames)]) + " "
	switch c.step {
	case connectAsking:
		return modalWith(st, "Connect to a pod", spin+st.muted.Render("Asking "+c.client.Host()+"…")+"\n", "esc back", c.width)
	case connectWaiting:
		link := strings.Split(ansi.Hardwrap(c.code.URL, inner-2, false), "\n")
		for i, l := range link {
			link[i] = "  " + st.link.Hyperlink(c.code.URL).Render(l)
		}
		left := max(c.left(), 0).Round(time.Second)
		wait := spin + st.muted.Render("Waiting for you to approve it") + st.faint.Render(" · "+fmtLeft(left)+" left")
		if c.said != "" {
			wait = spin + st.muted.Render(c.said+" Waiting for you to approve it") + st.faint.Render(" · "+fmtLeft(left)+" left")
		}
		open := "Open this link in a browser, on this computer or any other device, and sign in:"
		if c.add {
			open = "Open this link in a browser, on this computer or any other device, signed in as the account to add. If the browser has another one open, sign out there first or use a private window:"
		}
		body := strings.Join([]string{
			para(open), "",
			strings.Join(link, "\n"), "",
			para("It asks whether to connect “" + appName() + "”. Check that it shows this code, then choose Approve:"), "",
			"  " + st.accent.Bold(true).Render(c.code.Code), "",
			wait, "",
		}, "\n")
		return modalWith(st, "Connect to "+c.client.Host(), body, "enter open the link here · c copy it · esc back", c.width)
	case connectFailed:
		return modalWith(st, "Not connected to "+c.client.Host(), para(c.why)+"\n", "enter try again · esc back", c.width)
	}
	return c.form.view(maxH)
}

// connectOverlay is the connector in the interface.
type connectOverlay struct{ c *connector }

// openConnect connects to an account on a pod: again to the one open, or
// to one to add.
func (a *App) openConnect(again bool) tea.Cmd {
	address, more := "", "Your feed in "+shortPath(a.cfg.Me.FeedFile)+" and its settings stay as they are"
	if a.onPod() {
		more = "The accounts you have here stay as they are"
	}
	more += "."
	if k := a.keys.First(ActAccounts); k != "" {
		more += " Press " + k + " to switch between them."
	}
	if again {
		address, more = a.cfg.Pod.URL, ""
	}
	c := newConnector(a.st, a.paths, a.version, a.width-4, address, more)
	c.add = a.onPod() && !again
	a.overlays = append(a.overlays, &connectOverlay{c})
	if again { // the address is known
		return c.ask(address)
	}
	return nil
}

func (o *connectOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	done, cmd := o.c.update(msg)
	if done && o.c.account != nil {
		note := "Connected to " + pod.Host(o.c.account.URL) + " as " + o.c.account.Nick
		if o.c.add && o.c.had {
			note = o.c.account.Name() + " was here already. To add another account, sign in to the pod as that one in your browser first"
		}
		sw := Switch{Account: o.c.account.Name(), Notes: []string{note}}
		if cmd != nil {
			sw.After = func() { cmd() }
		}
		return true, a.switchTo(sw)
	}
	return done, cmd
}

func (o *connectOverlay) View(a *App) string { return o.c.view(a.height) }

func (o *connectOverlay) onClose(a *App) tea.Cmd {
	o.c.end()
	return nil
}

func (o *connectOverlay) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/4, 0)
}
