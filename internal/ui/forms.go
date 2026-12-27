package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/fetch"
	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/twtxt"
)

// field is one form field: a single-line input, a multi-line area, or a
// choice between a few options.
type field struct {
	label   string
	hint    string
	input   textinput.Model
	area    *textarea.Model
	choices []string // a choice: ←→ or space switch
	sel     int
}

func (f *field) value() string {
	if f.choices != nil {
		return f.choices[f.sel]
	}
	if f.area != nil {
		return f.area.Value()
	}
	return f.input.Value()
}

func (f *field) focus(on bool) {
	if f.choices != nil {
		return
	}
	if f.area != nil {
		if on {
			f.area.Focus()
		} else {
			f.area.Blur()
		}
		return
	}
	if on {
		f.input.Focus()
	} else {
		f.input.Blur()
	}
}

// form is a vertical list of fields with Tab navigation.
type form struct {
	st     *styles
	title  string
	intro  string
	fields []*field
	cur    int
	width  int
	top    int // first row of the fields shown, when they don't all fit
	err    string
	submit func(vals []string) (tea.Cmd, string) // returns an error message to keep the form open

	footer    string          // key hints; a default is used when empty
	extraRows int             // fixed rows reserved for extra()
	extra     func() []string // optional content below the hints (e.g. test output)
}

func newInputWith(st *styles, placeholder, value string, width int) textinput.Model {
	ti := textinput.New()
	ti.Placeholder = placeholder
	ti.SetValue(value)
	ti.SetWidth(width)
	ti.Prompt = ""
	ti.SetVirtualCursor(true)
	s := ti.Styles()
	s.Focused.Text = st.text
	s.Focused.Placeholder = st.faint
	s.Blurred.Text = st.muted
	s.Blurred.Placeholder = st.faint
	if st.p.Accent != nil {
		s.Cursor.Color = st.p.Accent
	}
	ti.SetStyles(s)
	ti.CursorEnd()
	return ti
}

func (fm *form) addInput(label, hint, placeholder, value string) {
	fm.fields = append(fm.fields, &field{label: label, hint: hint, input: newInputWith(fm.st, placeholder, value, fm.width-6)})
}

// addChoice adds a choice between options, value selected.
func (fm *form) addChoice(label, hint string, options []string, value string) {
	f := &field{label: label, hint: hint, choices: options}
	for i, o := range options {
		if o == value {
			f.sel = i
		}
	}
	fm.fields = append(fm.fields, f)
}

func (fm *form) addArea(label, hint, value string, dark bool) {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.SetWidth(fm.width - 6)
	ta.SetHeight(3)
	ta.SetVirtualCursor(true)
	ta.SetStyles(fm.st.textareaStyles(dark))
	ta.SetValue(value)
	fm.fields = append(fm.fields, &field{label: label, hint: hint, area: &ta})
}

func (fm *form) start() {
	for i, f := range fm.fields {
		f.focus(i == fm.cur)
	}
}

// update returns done=true when the form was submitted or cancelled.
func (fm *form) update(msg tea.Msg) (done bool, cmd tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			return true, nil
		case "tab", "down":
			// In a multi-line field, ↓ moves between its lines and leaves
			// the field from the last one.
			if a := fm.fields[fm.cur].area; k.String() == "down" && a != nil && a.Line() < a.LineCount()-1 {
				break
			}
			fm.move(1)
			return false, nil
		case "shift+tab", "up":
			// Likewise ↑ leaves a multi-line field from its first line.
			if a := fm.fields[fm.cur].area; k.String() == "up" && a != nil && a.Line() > 0 {
				break
			}
			fm.move(-1)
			return false, nil
		case "enter":
			if fm.fields[fm.cur].area != nil {
				break
			}
			if fm.cur < len(fm.fields)-1 {
				fm.move(1)
				return false, nil
			}
			fallthrough
		case "ctrl+s":
			vals := make([]string, len(fm.fields))
			for i, f := range fm.fields {
				vals[i] = strings.TrimSpace(f.value())
			}
			c, errMsg := fm.submit(vals)
			if errMsg != "" {
				fm.err = errMsg
				return false, nil
			}
			return true, c
		}
	}
	f := fm.fields[fm.cur]
	if f.choices != nil {
		if k, ok := msg.(tea.KeyPressMsg); ok {
			switch k.String() {
			case "left":
				f.sel = (f.sel - 1 + len(f.choices)) % len(f.choices)
			case "right", "space":
				f.sel = (f.sel + 1) % len(f.choices)
			}
		}
		return false, nil
	}
	if f.area != nil {
		ta, c := f.area.Update(msg)
		*f.area = ta
		return false, c
	}
	f.input, cmd = f.input.Update(msg)
	return false, cmd
}

func (fm *form) move(d int) {
	fm.fields[fm.cur].focus(false)
	fm.cur = (fm.cur + d + len(fm.fields)) % len(fm.fields)
	fm.fields[fm.cur].focus(true)
}

// minFormRows is the least of the fields a form shows, however short the
// terminal: the tallest field and the row after it.
const minFormRows = 5

// view draws the form in at most maxH rows (0: as many as it takes). When
// that's too few, the intro and the fields scroll to keep the focused field
// in view, between the title and the hints.
func (fm *form) view(maxH int) string {
	st := fm.st
	var body []string
	if fm.intro != "" {
		body = strings.Split(strings.Join(wrapStyled(st.muted, fm.intro, fm.width-4), "\n"), "\n")
		body = append(body, "")
	}
	from, to := 0, 0 // the focused field's rows in body
	for i, f := range fm.fields {
		start := len(body)
		label := st.muted.Render(f.label)
		marker := "  "
		if i == fm.cur {
			label = st.titleFocus.Render(f.label)
			marker = st.accent.Render("▌ ")
		}
		body = append(body, marker+label)
		var v string
		switch {
		case f.choices != nil:
			v = fm.choiceView(f, i == fm.cur)
		case f.area != nil:
			v = f.area.View()
		default:
			v = f.input.View()
		}
		for _, l := range strings.Split(v, "\n") {
			body = append(body, marker+l)
		}
		if i == fm.cur {
			from, to = start, len(body)
		}
		body = append(body, "")
	}
	// The focused field's hint lives in one area at the bottom, as tall as
	// the longest hint, with a line reserved for errors: the form keeps the
	// same size whichever field is focused.
	hintW := fm.width - 6
	rows := 0
	for _, f := range fm.fields {
		if f.hint != "" {
			rows = max(rows, len(strings.Split(ansi.Wrap(f.hint, hintW, ""), "\n")))
		}
	}
	var hint []string
	if h := fm.fields[fm.cur].hint; h != "" {
		for _, l := range strings.Split(ansi.Wrap(h, hintW, ""), "\n") {
			hint = append(hint, "  "+st.faint.Render(l))
		}
	}
	for len(hint) < rows {
		hint = append(hint, "")
	}
	parts := hint
	errLine := ""
	if fm.err != "" {
		errLine = st.err.Render(ansi.Truncate("✗ "+fm.err, fm.width-4, "…"))
	}
	parts = append(parts, errLine)
	if fm.extraRows > 0 {
		var extra []string
		if fm.extra != nil {
			extra = fm.extra()
		}
		if len(extra) > fm.extraRows {
			extra = extra[:fm.extraRows]
		}
		for len(extra) < fm.extraRows {
			extra = append(extra, "")
		}
		parts = append(parts, extra...)
	}
	footer := fm.footer
	if footer == "" {
		footer = "↑↓ or ⇥/⇧⇥ move between fields · ctrl+s save · esc cancel"
	}
	// The rows after the title and after the fields are blank, or say that
	// there's more that way.
	render := func(up string, body []string) string {
		rows := append([]string{st.titleFocus.Render(fm.title), up}, body...)
		return modalWith(st, "", strings.Join(append(rows, parts...), "\n"), footer, fm.width)
	}
	full := render("", body)
	over := lipgloss.Height(full) - maxH
	if maxH <= 0 || over <= 0 {
		fm.top = 0
		return full
	}
	last := len(body) - 1 // the blank row after the fields
	shown := min(max(len(body)-over, minFormRows)-1, last)
	if fm.cur == 0 {
		from = 0 // the intro comes with the first field
	}
	from = max(from, to-shown)
	fm.top = min(max(min(fm.top, from), to-shown), last-shown)
	up, down := "", ""
	if fm.top > 0 {
		up = "  " + st.faint.Render("↑ more")
	}
	end := fm.top + shown
	if end < last {
		down = "  " + st.faint.Render("↓ more")
	}
	return render(up, append(body[fm.top:end:end], down))
}

// choiceView renders a choice as "● Off   ○ On".
func (fm *form) choiceView(f *field, focused bool) string {
	st := fm.st
	var opts []string
	for i, o := range f.choices {
		switch {
		case i == f.sel && focused:
			opts = append(opts, st.accent.Render("● ")+st.bold.Render(o))
		case i == f.sel:
			opts = append(opts, st.muted.Render("● "+o))
		default:
			opts = append(opts, st.faint.Render("○ "+o))
		}
	}
	return strings.Join(opts, "   ")
}

func modalWith(st *styles, title, body, footer string, width int) string {
	b := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).Width(width)
	if st.p.BorderFocus != nil {
		b = b.BorderForeground(st.p.BorderFocus)
	}
	var parts []string
	if title != "" {
		parts = append(parts, st.titleFocus.Render(title), "")
	}
	parts = append(parts, body)
	if footer != "" {
		parts = append(parts, st.faint.Render(footer))
	}
	return b.Render(strings.Join(parts, "\n"))
}

// Metadata editor overlay.

type formOverlay struct{ fm *form }

func (o *formOverlay) Update(a *App, msg tea.Msg) (bool, tea.Cmd) { return o.fm.update(msg) }
func (o *formOverlay) View(a *App) string                         { return o.fm.view(a.height) }
func (o *formOverlay) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/4, 0)
}

func (a *App) openMetaEditor() tea.Cmd {
	if a.onPod() {
		return a.openPodProfile()
	}
	md, err := a.svc.OwnMetadata()
	if err != nil {
		return a.toast(toastErr, err.Error())
	}
	first := a.cfg.Me.URL
	var extra []string
	if len(md.URLs) > 0 {
		first = md.URLs[0]
		extra = md.URLs[1:]
	}
	ownTwts := 0
	if a.ix != nil {
		ownTwts = len(a.ix.FeedTwts(a.ix.OwnFeedID))
	}
	fm := &form{st: a.st, title: "Your feed's metadata", width: min(76, a.width-4)}
	fm.intro = "Shown to everyone who follows you. Saved as \"# key = value\" lines at the top of " + filepath.Base(a.cfg.Me.FeedFile) + "; everything else in the file is left untouched."
	fm.addInput("Nick", "The nick other clients suggest when someone follows you.", "nick", md.Nick)
	urlHint := "The public URL of this file. It's part of every twt's hash, so set it once and keep it."
	if ownTwts > 0 {
		urlHint = fmt.Sprintf("The public URL of this file. It's part of every twt's hash: changing it re-hashes your %d %s, and replies to them won't link anymore.", ownTwts, plural(ownTwts, "twt", "twts"))
	}
	fm.addInput("Feed URL", urlHint, "https://example.com/twtxt.txt", first)
	fm.addInput("Avatar", "Absolute URL, or relative to your feed. Append #2024-12-01 to bust caches after changing the image.", "avatar.png", md.Avatar)
	fm.addInput("Description", "A short bio.", "Tell people about yourself", md.Description)
	fm.addInput("Other URLs", "Mirrors of this feed (space separated), e.g. the same file served over Gemini or Gopher.", "gemini://…  gopher://…", strings.Join(extra, " "))
	fm.addArea("Links", linksHint, strings.Join(md.Links, "\n"), a.dark)
	fm.addInput("Refresh", "Seconds clients should wait between fetches (optional).", "3600", md.Refresh)
	client := clientOff
	if a.cfg.Publish.StampClient {
		client = clientOn
	}
	fm.addChoice("Client",
		"←→ switch. On: each save writes # client = "+twtxt.ClientID(a.version)+" in your feed. Off: twtxter takes that line out.",
		[]string{clientOff, clientOn}, client)
	confirmURL := false
	fm.submit = func(v []string) (tea.Cmd, string) {
		nick, feedURL, avatar, desc, others, linkText, refresh, stamp := v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7] == clientOn
		if strings.ContainsAny(nick, " \t") {
			return nil, "Nicks can't contain spaces"
		}
		if !fetch.Supported(feedURL) {
			return nil, "The feed URL must start with https:// (or http://, gemini://, gopher://)"
		}
		if feedURL != first && ownTwts > 0 && !confirmURL {
			confirmURL = true
			return nil, fmt.Sprintf("This re-hashes your %d %s. Press ctrl+s again to confirm.", ownTwts, plural(ownTwts, "twt", "twts"))
		}
		if refresh != "" {
			var n int
			if _, err := fmt.Sscanf(refresh, "%d", &n); err != nil || n <= 0 {
				return nil, "Refresh must be a positive number of seconds"
			}
		}
		links, msg := parseLinks(linkText)
		if msg != "" {
			return nil, msg
		}
		// Your feed URL lives in two places: the feed's "# url" (used for
		// hashes) and me.url in the config (used to identify you). Keep
		// them in step.
		if feedURL != a.cfg.Me.URL && a.cfg.Path != "" {
			_, list := a.accountList()
			if err := config.InUse(slices.DeleteFunc(list, a.isOpen), "", feedURL); err != nil {
				return nil, err.Error()
			}
			if err := config.SetMeURL(a.cfg.FeedPath(), feedURL); err != nil {
				return nil, err.Error()
			}
			a.cfg.Me.URL = feedURL
		}
		// Before the save below, which writes the line or takes it out.
		if stamp != a.cfg.Publish.StampClient {
			if a.cfg.Path != "" {
				if err := config.SetStampClient(a.cfg.FeedPath(), stamp); err != nil {
					return nil, err.Error()
				}
			}
			a.cfg.Publish.StampClient = stamp
		}
		urls := append([]string{feedURL}, strings.Fields(others)...)
		nmd := core.Metadata{Nick: nick, Avatar: avatar, Description: desc, URLs: urls, Links: links, Refresh: refresh}
		svc := a.svc
		return a.runChange(func(ctx context.Context) (core.Change, error) { return svc.SetMetadata(ctx, nmd) }), ""
	}
	fm.start()
	a.overlays = append(a.overlays, &formOverlay{fm})
	return nil
}

// The choices of "Client".
const (
	clientOff = "Off"
	clientOn  = "On"
)

const linksHint = "One per line: text, then URL. e.g. \"Blog https://example.com\""

// parseLinks reads a feed's links, one per line; msg says what's wrong.
func parseLinks(text string) (links []string, msg string) {
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if len(strings.Fields(l)) < 2 && !strings.Contains(l, "://") {
				return nil, fmt.Sprintf("Link %q needs a URL", l)
			}
			links = append(links, l)
		}
	}
	return links, ""
}

// shortPath shows p with "~" for the home folder.
func shortPath(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && strings.HasPrefix(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
