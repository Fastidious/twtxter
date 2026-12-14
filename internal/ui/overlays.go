package ui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/media"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// overlay is a modal layer on top of the panes.
type overlay interface {
	// Update handles a message; close removes the overlay.
	Update(a *App, msg tea.Msg) (close bool, cmd tea.Cmd)
	View(a *App) string
}

func (a *App) updateOverlay(msg tea.Msg) tea.Cmd {
	top := a.overlays[len(a.overlays)-1]
	closeIt, cmd := top.Update(a, msg)
	if closeIt {
		// The overlay may have pushed another one; remove this one only.
		for i := len(a.overlays) - 1; i >= 0; i-- {
			if a.overlays[i] == top {
				a.overlays = append(a.overlays[:i], a.overlays[i+1:]...)
				break
			}
		}
		if c, ok := top.(interface{ onClose(a *App) tea.Cmd }); ok {
			cmd = tea.Batch(cmd, c.onClose(a))
		}
	}
	return cmd
}

// modal draws a centered dialog box.
func (a *App) modal(title, body, footer string, width int) string {
	st := a.st
	bc := st.p.BorderFocus
	b := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).Width(width)
	if bc != nil {
		b = b.BorderForeground(bc)
	}
	var parts []string
	if title != "" {
		parts = append(parts, st.titleFocus.Render(title), "")
	}
	parts = append(parts, body)
	if footer != "" {
		parts = append(parts, "", st.faint.Render(footer))
	}
	return b.Render(strings.Join(parts, "\n"))
}

// Toasts.

type toastKind int

const (
	toastInfo toastKind = iota
	toastOK
	toastWarn
	toastErr
	toastMention
)

type toast struct {
	id   int
	kind toastKind
	text string
}

type toastExpireMsg struct{ id int }

func (a *App) toast(kind toastKind, text string) tea.Cmd {
	a.toastID++
	id := a.toastID
	a.toasts = append(a.toasts, toast{id, kind, text})
	if len(a.toasts) > 4 {
		a.toasts = a.toasts[len(a.toasts)-4:]
	}
	d := 3500 * time.Millisecond
	switch kind {
	case toastErr:
		d = 10 * time.Second
	case toastWarn, toastMention:
		d = 6 * time.Second
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return toastExpireMsg{id} })
}

func (a *App) expireToast(id int) {
	for i, t := range a.toasts {
		if t.id == id {
			a.toasts = append(a.toasts[:i], a.toasts[i+1:]...)
			return
		}
	}
}

func (a *App) renderToasts() string {
	if len(a.toasts) == 0 {
		return ""
	}
	st := a.st
	var boxes []string
	w := min(max(a.width/3, 34), 60)
	for _, t := range a.toasts {
		icon, c := "•", st.p.Accent
		switch t.kind {
		case toastOK:
			icon, c = "✓", st.p.Success
		case toastWarn:
			icon, c = "!", st.p.Warn
		case toastErr:
			icon, c = "✗", st.p.Error
		case toastMention:
			icon, c = "@", st.p.Mention
		}
		ic := lipgloss.NewStyle().Bold(true)
		box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).Width(w)
		if c != nil {
			ic = ic.Foreground(c)
			box = box.BorderForeground(c)
		}
		text := strings.Join(wrapStyled(st.text, t.text, w-6), "\n  ")
		boxes = append(boxes, box.Render(ic.Render(icon)+" "+text))
	}
	return lipgloss.JoinVertical(lipgloss.Right, boxes...)
}

// Menu.

type menuOption struct {
	label string
	run   func() tea.Cmd
}

type menuOverlay struct {
	title  string
	opts   []menuOption
	cursor int
	top    int // first option shown when the menu scrolls
}

// rows is how many lines the options may take: the screen less the menu's
// border, title and footer (6 lines) and a line of margin above and below.
func (m *menuOverlay) rows(a *App) int { return max(a.height-8, 3) }

// window returns the options shown, [first, last). When they don't all fit,
// one line above and one below are kept for "more" markers, and the window
// follows the cursor.
func (m *menuOverlay) window(a *App) (first, last int, scroll bool) {
	rows := m.rows(a)
	if len(m.opts) <= rows {
		return 0, len(m.opts), false
	}
	n := rows - 2
	m.top = min(max(m.top, m.cursor-n+1), m.cursor)
	m.top = max(min(m.top, len(m.opts)-n), 0)
	return m.top, m.top + n, true
}

func (a *App) menu(title string, opts []menuOption) tea.Cmd {
	a.overlays = append(a.overlays, &menuOverlay{title: title, opts: opts})
	return nil
}

func (m *menuOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false, nil
	}
	switch s := k.String(); s {
	case "esc", "q":
		return true, nil
	case "up", "shift+tab":
		m.cursor = (m.cursor - 1 + len(m.opts)) % len(m.opts)
	case "down", "tab":
		m.cursor = (m.cursor + 1) % len(m.opts)
	case "pgup":
		m.cursor = max(m.cursor-max(m.rows(a)-2, 1), 0)
	case "pgdown":
		m.cursor = min(m.cursor+max(m.rows(a)-2, 1), len(m.opts)-1)
	case "home":
		m.cursor = 0
	case "end":
		m.cursor = len(m.opts) - 1
	case "enter", "space":
		return true, m.opts[m.cursor].run()
	default:
		if i := strings.Index(menuKeys, s); len(s) == 1 && i >= 0 && i < len(m.opts) {
			return true, m.opts[i].run()
		}
	}
	return false, nil
}

// menuKeys pick menu options by position: 1–9, then letters. "q" closes
// the menu, so it is skipped.
const menuKeys = "123456789abcdefghijklmnoprstuvwxyz"

// Menu widths include the border and padding (4 cells); each option line
// adds a 4-cell "› n " prefix. Long labels (URLs) are cut with "…" rather
// than wrapped.
const (
	menuMinW   = 44
	menuMaxW   = 88
	menuFooter = "↑↓ choose · ⏎ select · esc cancel"
)

func (m *menuOverlay) View(a *App) string {
	st := a.st
	var lines []string
	w := max(menuMinW, ansi.StringWidth(menuFooter)+4, ansi.StringWidth(m.title)+4)
	for _, o := range m.opts {
		w = max(w, ansi.StringWidth(o.label)+8)
	}
	w = max(min(w, menuMaxW, a.width-4), 16)
	first, last, scroll := m.window(a)
	more := func(arrow string, n int) string {
		if n == 0 {
			return ""
		}
		return st.faint.Render(fmt.Sprintf("  %s %d more", arrow, n))
	}
	if scroll {
		lines = append(lines, more("↑", first))
	}
	for i := first; i < last; i++ {
		o := m.opts[i]
		num := "  "
		if i < len(menuKeys) {
			num = st.faint.Render(menuKeys[i:i+1] + " ")
		}
		label := ansi.Truncate(o.label, w-8, "…")
		if i == m.cursor {
			lines = append(lines, st.accent.Render("› ")+num+st.bold.Render(label))
		} else {
			lines = append(lines, "  "+num+st.muted.Render(label))
		}
	}
	if scroll {
		lines = append(lines, more("↓", len(m.opts)-last))
	}
	return a.modal(m.title, strings.Join(lines, "\n"), menuFooter, w)
}

// Confirm.

type confirmOverlay struct {
	title, text, yes string
	run              func() tea.Cmd
	yesSel           bool
}

func (a *App) confirm(title, text, yes string, run func() tea.Cmd) tea.Cmd {
	a.overlays = append(a.overlays, &confirmOverlay{title: title, text: text, yes: yes, run: run})
	return nil
}

func (c *confirmOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false, nil
	}
	switch k.String() {
	case "esc", "n", "q":
		return true, nil
	case "y":
		return true, c.run()
	case "left", "right", "tab", "shift+tab":
		c.yesSel = !c.yesSel
	case "enter":
		if c.yesSel {
			return true, c.run()
		}
		return true, nil
	}
	return false, nil
}

func (c *confirmOverlay) View(a *App) string {
	st := a.st
	btn := func(label string, on bool, danger bool) string {
		s := lipgloss.NewStyle().Padding(0, 2)
		if on {
			bg := st.p.Accent
			if danger {
				bg = st.p.Error
			}
			if bg != nil {
				return s.Background(bg).Foreground(st.p.OnAccent).Bold(true).Render(label)
			}
			return s.Reverse(true).Render(label)
		}
		return s.Foreground(st.p.Muted).Render(label)
	}
	buttons := btn("Cancel", !c.yesSel, false) + "  " + btn(c.yes, c.yesSel, true)
	w := min(max(ansi.StringWidth(c.text)+6, 44), 66)
	body := strings.Join(wrapStyled(st.text, c.text, w-4), "\n") + "\n\n" + lipgloss.PlaceHorizontal(w-4, lipgloss.Right, buttons)
	return a.modal(c.title, body, "y confirm · n/esc cancel · ←→ switch", w)
}

// Prompt.

type promptOverlay struct {
	title string
	input textinput.Model
	done  func(string) tea.Cmd
}

func (a *App) newInput(placeholder, value string, width int) textinput.Model {
	ti := textinput.New()
	ti.Placeholder = placeholder
	ti.SetValue(value)
	ti.SetWidth(width)
	ti.Prompt = a.st.accent.Render("› ")
	ti.SetVirtualCursor(true)
	s := ti.Styles()
	s.Focused.Text = a.st.text
	s.Focused.Placeholder = a.st.faint
	s.Blurred.Text = a.st.muted
	s.Blurred.Placeholder = a.st.faint
	if a.st.p.Accent != nil {
		s.Cursor.Color = a.st.p.Accent
	}
	ti.SetStyles(s)
	ti.Focus()
	ti.CursorEnd()
	return ti
}

func (a *App) prompt(title, placeholder, value string, done func(string) tea.Cmd) tea.Cmd {
	p := &promptOverlay{title: title, input: a.newInput(placeholder, value, min(56, a.width-10)), done: done}
	a.overlays = append(a.overlays, p)
	return nil
}

func (p *promptOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			return true, nil
		case "enter":
			return true, p.done(p.input.Value())
		}
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	return false, cmd
}

func (p *promptOverlay) View(a *App) string {
	return a.modal(p.title, p.input.View(), "⏎ ok · esc cancel", min(60, a.width-6))
}

// Help.

type helpOverlay struct{}

func (h *helpOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	_, ok := msg.(tea.KeyPressMsg)
	return ok, nil
}

func (h *helpOverlay) View(a *App) string {
	st := a.st
	groups, by := a.keys.Help(a.applies)
	var cols []string
	for _, g := range groups {
		lines := []string{st.titleFocus.Render(g)}
		for _, b := range by[g] {
			var ks []string
			for _, k := range b.keys {
				ks = append(ks, prettyKey(k))
			}
			lines = append(lines, st.key.Render(pad(strings.Join(ks, " "), 10))+" "+st.keyDesc.Render(b.help))
		}
		cols = append(cols, strings.Join(lines, "\n"))
	}
	var body string
	if a.width >= 150 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, intersperse(cols, "   ")...)
	} else {
		left := lipgloss.JoinVertical(lipgloss.Left, cols[0], "", cols[1])
		right := lipgloss.JoinVertical(lipgloss.Left, cols[2:]...)
		if len(cols) > 3 {
			right = lipgloss.JoinVertical(lipgloss.Left, cols[2], "", cols[3])
		}
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, "   ", right)
	}
	thread := st.faint.Render("In the thread pane: ⏎ zooms into a branch, esc zooms out, +/- folds replies.")
	foot := fmt.Sprintf("twtxter %s · images: %s/%s · terminal: %s · any key closes", VersionLabel(a.version, a.commit), a.media.Caps.Inline, a.media.Caps.Overlay, orDash(a.media.Caps.Term))
	return a.modal("Keyboard", body+"\n\n"+thread, foot, min(lipgloss.Width(body)+4, a.width-2))
}

// tagline says what twtxter is, in one line.
const tagline = "A terminal client for twtxt, the decentralised microblog."

// aboutOverlay names the app, says what it is and shows its version.
type aboutOverlay struct{}

func (o *aboutOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	_, ok := msg.(tea.KeyPressMsg)
	return ok, nil
}

func (o *aboutOverlay) View(a *App) string {
	st := a.st
	body := strings.Join([]string{
		st.accent.Bold(true).Render("twtxter"),
		st.text.Render(tagline),
		st.muted.Render("Version " + VersionLabel(a.version, a.commit)),
	}, "\n")
	return a.modal("About", body, "any key closes", min(lipgloss.Width(body)+4, a.width-2))
}

func orDash(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func intersperse(xs []string, sep string) []string {
	var out []string
	for i, x := range xs {
		if i > 0 {
			out = append(out, sep)
		}
		out = append(out, x)
	}
	return out
}

// Image viewer.

type imageOverlay struct {
	urls    []string
	idx     int
	drawn   string // url drawn with a raw protocol
	rawSent bool
}

func (a *App) viewImage() tea.Cmd {
	var urls []string
	if t := a.selectedTwt(); t != nil {
		for _, tk := range a.ix.Doc(t).Tokens {
			if tk.Kind == twtxt.KImage {
				urls = append(urls, tk.URL)
			}
		}
		if len(urls) == 0 {
			if u := avatarURL(a.ix.Feed(t)); u != "" {
				urls = append(urls, u)
			}
		}
	} else if f := a.selectedFeed(); f != nil {
		if u := avatarURL(f); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return a.toast(toastInfo, "No images here")
	}
	if a.media.Caps.Overlay == media.ProtoNone {
		return openURL(urls[0])
	}
	o := &imageOverlay{urls: urls}
	a.overlays = append(a.overlays, o)
	var cmds []tea.Cmd
	for _, u := range urls {
		if fn := a.media.Load(u); fn != nil {
			cmds = append(cmds, func() tea.Msg { return fn() })
		}
	}
	return tea.Batch(a.mediaCmd(tea.Batch(cmds...)), o.draw(a))
}

func (o *imageOverlay) box(a *App) (int, int) {
	return max(a.width-8, 10), max(a.height-8, 4)
}

// draw sends a raw image (iTerm2/Sixel) once the frame is on screen.
func (o *imageOverlay) draw(a *App) tea.Cmd {
	p := a.media.Caps.Overlay
	if p != media.ProtoITerm2 && p != media.ProtoSixel && p != media.ProtoKitty {
		return nil
	}
	u := o.urls[o.idx]
	if o.drawn == u {
		return nil
	}
	mw, mh := o.box(a)
	raw, _, cols, rows, ok := a.media.Overlay(u, mw-4, mh-4)
	if !ok {
		return nil
	}
	o.drawn = u
	if p == media.ProtoKitty {
		return tea.Raw(raw) // placeholders are part of the view
	}
	x := (a.width-cols)/2 + 1
	y := max((a.height-rows)/2, 1) + 1
	seq := "\x1b7" + fmt.Sprintf("\x1b[%d;%dH", y, x) + raw + "\x1b8"
	return tea.Sequence(tea.Tick(80*time.Millisecond, func(time.Time) tea.Msg { return nil }), tea.Raw(seq))
}

func (o *imageOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) {
	switch m := msg.(type) {
	case media.LoadedMsg:
		return false, o.draw(a)
	case tea.KeyPressMsg:
		switch m.String() {
		case "right", "down", "tab", "n":
			if len(o.urls) > 1 {
				o.idx = (o.idx + 1) % len(o.urls)
				return false, tea.Sequence(tea.ClearScreen, o.draw(a))
			}
			return false, nil
		case "left", "up", "shift+tab", "p":
			if len(o.urls) > 1 {
				o.idx = (o.idx - 1 + len(o.urls)) % len(o.urls)
				return false, tea.Sequence(tea.ClearScreen, o.draw(a))
			}
			return false, nil
		case "o", "enter":
			return true, openURL(o.urls[o.idx])
		}
		return true, nil
	}
	return false, nil
}

func (o *imageOverlay) onClose(a *App) tea.Cmd {
	if a.media.Caps.Overlay == media.ProtoKitty {
		return tea.Raw(media.KittyDelete(0x7affff))
	}
	// Raw images live outside the renderer's cell model: repaint.
	return tea.ClearScreen
}

func (o *imageOverlay) View(a *App) string {
	st := a.st
	mw, mh := o.box(a)
	u := o.urls[o.idx]
	var body string
	if _, ok := a.media.Loaded(u); !ok {
		msg := a.spinner() + " loading image…"
		if a.media.Failed(u) {
			msg = "✗ couldn't load this image (o opens it in your browser)"
		}
		body = lipgloss.Place(mw-4, mh-4, lipgloss.Center, lipgloss.Center, st.muted.Render(msg))
	} else {
		var text string
		switch a.media.Caps.Overlay {
		case media.ProtoKitty:
			if c, r, ok := a.media.MediaSize(u, mw-4, mh-4); ok && o.drawn == u {
				text = media.KittyPlaceholders(0x7affff, c, r)
			}
		case media.ProtoITerm2, media.ProtoSixel:
			// drawn raw over this blank area
		default:
			_, text, _, _, _ = a.media.Overlay(u, mw-4, mh-4)
		}
		body = lipgloss.Place(mw-4, mh-4, lipgloss.Center, lipgloss.Center, text)
	}
	title := fmt.Sprintf("Image %d/%d · %s", o.idx+1, len(o.urls), shortURL(u, 50))
	return a.modal(title, body, "←→ next · o open in browser · any key closes", mw)
}

func (o *imageOverlay) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/2, 0)
}

func themeNames(a *App) []string { return theme.Names(a.paths.ThemesDir) }
