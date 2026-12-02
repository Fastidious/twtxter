package ui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
	"git.mills.io/fastidious/twtxter/internal/theme"
	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// field is one form field: a single-line input or a multi-line area.
type field struct {
	label string
	hint  string
	input textinput.Model
	area  *textarea.Model
}

func (f *field) value() string {
	if f.area != nil {
		return f.area.Value()
	}
	return f.input.Value()
}

func (f *field) focus(on bool) {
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

func (fm *form) view() string {
	st := fm.st
	var parts []string
	if fm.intro != "" {
		parts = append(parts, strings.Join(wrapStyled(st.muted, fm.intro, fm.width-4), "\n"), "")
	}
	for i, f := range fm.fields {
		label := st.muted.Render(f.label)
		marker := "  "
		if i == fm.cur {
			label = st.titleFocus.Render(f.label)
			marker = st.accent.Render("▌ ")
		}
		parts = append(parts, marker+label)
		var v string
		if f.area != nil {
			v = f.area.View()
		} else {
			v = f.input.View()
		}
		for _, l := range strings.Split(v, "\n") {
			parts = append(parts, marker+l)
		}
		parts = append(parts, "")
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
	parts = append(parts, hint...)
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
	return modalWith(st, fm.title, strings.Join(parts, "\n"), footer, fm.width)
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
func (o *formOverlay) View(a *App) string                         { return o.fm.view() }
func (o *formOverlay) position(a *App, w, h int) (int, int) {
	return max((a.width-w)/2, 0), max((a.height-h)/4, 0)
}

func (a *App) openMetaEditor() tea.Cmd {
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
	fm.addArea("Links", "One per line: text, then URL. e.g. \"Blog https://example.com\"", strings.Join(md.Links, "\n"), a.dark)
	fm.addInput("Refresh", "Seconds clients should wait between fetches (optional).", "3600", md.Refresh)
	confirmURL := false
	fm.submit = func(v []string) (tea.Cmd, string) {
		nick, feedURL, avatar, desc, others, linkText, refresh := v[0], v[1], v[2], v[3], v[4], v[5], v[6]
		if strings.ContainsAny(nick, " \t") {
			return nil, "Nicks can't contain spaces"
		}
		if !strings.HasPrefix(feedURL, "https://") && !strings.HasPrefix(feedURL, "http://") {
			return nil, "The feed URL must start with https:// (or http://)"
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
		var links []string
		for _, l := range strings.Split(linkText, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				parts := strings.Fields(l)
				if len(parts) < 2 && !strings.Contains(l, "://") {
					return nil, fmt.Sprintf("Link %q needs a URL", l)
				}
				links = append(links, l)
			}
		}
		// Your feed URL lives in two places: the feed's "# url" (used for
		// hashes) and me.url in the config (used to identify you). Keep
		// them in step.
		if feedURL != a.cfg.Me.URL && a.cfg.Path != "" {
			if err := config.SetMeURL(a.cfg.Path, feedURL); err != nil {
				return nil, err.Error()
			}
			a.cfg.Me.URL = feedURL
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

// First-run setup.

type setupModel struct {
	fm     *form
	paths  config.Paths
	cfg    *config.Config
	result *config.Config
	notes  []string
	w, h   int
	dark   bool
	quit   bool
}

// RunSetup shows the first-run wizard and writes the config file. It
// returns nil if the user cancelled.
func RunSetup(paths config.Paths, notes []string) (*config.Config, []string, error) {
	m := &setupModel{paths: paths, dark: true}
	m.build()
	p := tea.NewProgram(m)
	if _, err := p.Run(); err != nil {
		return nil, nil, err
	}
	if m.result == nil {
		return nil, nil, nil
	}
	return m.result, m.notes, nil
}

func (m *setupModel) build() {
	th := theme.Builtins["twtxter"]
	p := th.Dark
	if !m.dark {
		p = th.Light
	}
	st := newStyles(p)
	user := os.Getenv("USER")
	home, _ := os.UserHomeDir()
	defFile := filepath.Join(home, "twtxt", "twtxt.txt")
	var vals []string
	if m.fm != nil {
		for _, f := range m.fm.fields {
			vals = append(vals, f.value())
		}
	}
	fm := &form{st: st, title: "Welcome to twtxter", width: 74}
	fm.intro = "twtxt is a decentralised microblog made of plain text files. Let's set up yours. You can change all of this later in " + shortPath(m.paths.ConfigFile) + "."
	fm.addInput("Your nick", "How you'd like to be called.", "nick", user)
	fm.addInput("Your feed's public URL", "Where people fetch your twtxt.txt, e.g. https://example.com/twtxt.txt. It's also the base for your twt hashes, so pick the one you'll keep.", "https://example.com/twtxt.txt", "")
	fm.addInput("Local feed file", "twtxter edits this file. Keep it in a folder of its own (like the default). If it doesn't exist, it's created, or downloaded from your public URL if you already have a feed.", defFile, shortPath(defFile))
	fm.addInput("Publish command (optional)", "Runs after every change to upload your feed, e.g. rsync -az \"$TWTXTER_FEED_FILE\" me@host:/var/www/twtxt.txt  —  or a git commit && push.", "rsync -az \"$TWTXTER_FEED_FILE\" me@host:/var/www/twtxt.txt", "")
	for i, v := range vals {
		if i < len(fm.fields) {
			fm.fields[i].input.SetValue(v)
		}
	}
	fm.submit = m.submit
	fm.start()
	m.fm = fm
}

func shortPath(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && strings.HasPrefix(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func (m *setupModel) submit(v []string) (tea.Cmd, string) {
	nick, u, file, hook := v[0], v[1], config.ExpandHome(v[2]), v[3]
	switch {
	case nick == "" || strings.ContainsAny(nick, " \t"):
		return nil, "Please choose a nick without spaces"
	case !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://"):
		return nil, "The feed URL must start with https:// (or http://)"
	case file == "":
		return nil, "Please choose where to keep your feed file"
	}
	if _, err := os.Stat(file); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return nil, err.Error()
		}
		if b, ok := download(u); ok {
			if err := os.WriteFile(file, b, 0o644); err != nil {
				return nil, err.Error()
			}
			f := twtxt.ParseBytes(b)
			m.notes = append(m.notes, fmt.Sprintf("Imported your published feed: %d twts, %d follows", len(f.Twts), len(f.Meta.Follows())))
		} else {
			ff := twtxt.LoadFeedFile([]byte("# twtxt feed of " + nick + " — https://twtxt.dev\n"))
			ff.SetField("nick", nick)
			ff.SetField("url", u)
			if err := os.WriteFile(file, ff.Bytes(), 0o644); err != nil {
				return nil, err.Error()
			}
			m.notes = append(m.notes, "Created "+shortPath(file))
		}
	}
	me := config.Me{Nick: nick, URL: u, FeedFile: file}
	if err := config.WriteNew(m.paths.ConfigFile, config.Me{Nick: nick, URL: u, FeedFile: shortPath(file)}, hook); err != nil {
		return nil, err.Error()
	}
	cfg, _, err := config.Load(m.paths.ConfigFile)
	if err != nil {
		return nil, err.Error()
	}
	cfg.Me.FeedFile = me.FeedFile
	m.result = cfg
	return tea.Quit, ""
}

// download fetches an existing published feed.
func download(u string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", twtxt.ClientName)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var b strings.Builder
	buf := make([]byte, 32<<10)
	for b.Len() < 10<<20 {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	f := twtxt.ParseBytes([]byte(b.String()))
	if len(f.Twts) == 0 && len(f.Meta.Fields) == 0 {
		return nil, false
	}
	return []byte(b.String()), true
}

func (m *setupModel) Init() tea.Cmd { return tea.RequestBackgroundColor }

func (m *setupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tea.BackgroundColorMsg:
		if d := msg.IsDark(); d != m.dark {
			m.dark = d
			m.build()
		}
		return m, nil
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
	}
	done, cmd := m.fm.update(msg)
	if done && m.result == nil && cmd == nil {
		return m, tea.Quit // cancelled
	}
	return m, cmd
}

func (m *setupModel) View() tea.View {
	v := tea.NewView(lipgloss.Place(max(m.w, 1), max(m.h, 1), lipgloss.Center, lipgloss.Center, m.fm.view()))
	v.AltScreen = true
	return v
}
