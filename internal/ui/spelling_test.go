package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.mills.io/fastidious/twtxter/internal/media"
)

func TestFindTypos(t *testing.T) {
	bad := func(w string) bool { return !strings.Contains(strings.ToLower(w), "bad") }
	for _, tc := range []struct{ text, want string }{
		{"a badd word, baad!", "badd"},
		{"a badd word and a badly one", "badd badly"},
		{"**badd** _badd_ (badd) \"badd\" bad’s", "badd badd badd badd bad’s"},
		{"one-badd-two bad-word", "badd"}, // "bad-" may be a prefix
		{"good\nthe badd\n> badd\n```\nbadd\n```\nbadd", "badd badd"},
		{"@badd @<badd https://bad.example/bad> #badd #<badd https://x.example> :badd:", ""},
		{"https://bad.example/badd [badd](https://bad.example) badd.example/x ~/badd /badd --badd $badd", "badd"},
		{"`badd` badd2 2badd bad_name HTTPbad BADD bad.go &badd;", ""},
		{"bad/worse", "bad"},
	} {
		var got []string
		for _, p := range findTypos(tc.text, bad) {
			got = append(got, p.word)
			line := []rune(strings.Split(tc.text, "\n")[p.line])
			if s := string(line[p.start:p.end]); s != p.word {
				t.Errorf("%q: %q is said to be at %q", tc.text, p.word, s)
			}
		}
		if s := strings.Join(got, " "); s != tc.want {
			t.Errorf("findTypos(%q) = %q, want %q", tc.text, s, tc.want)
		}
	}
}

// spellHarness opens a composer with the dictionary loaded.
func spellHarness(t *testing.T) (*harness, *composer) {
	t.Helper()
	h := newHarness(t, media.ProtoIdenticon)
	h.app.paths.DictDir = filepath.Join(h.app.paths.DictDir, "dictionaries")
	h.size(160, 48)
	cmd := h.app.openComposer(composeNew, nil, "", "")
	if cmd == nil {
		t.Fatal("the dictionary isn't loaded with the first composer")
	}
	h.app.Update(cmd())
	return h, h.app.overlays[0].(*composer)
}

func (h *harness) typeText(s string) {
	for _, r := range s {
		if r == '\n' {
			h.key("enter")
			continue
		}
		h.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

var ctrlL = tea.KeyPressMsg{Code: 'l', Mod: tea.ModCtrl}

// underlined returns the underlined text of the box, by row.
func underlined(c *composer, a *App) []string {
	var out []string
	for _, l := range strings.Split(c.boxView(a), "\n") {
		on, text := false, ""
		for l != "" {
			if seq, _, n, _ := ansi.DecodeSequence(l, 0, nil); n > 0 {
				if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
					params := strings.Split(strings.TrimSuffix(seq[2:], "m"), ";")
					if params[0] == "" || params[0] == "0" {
						on = false
					}
					for i := 0; i < len(params); i++ {
						if params[i] == "38" || params[i] == "48" {
							i += 4
						} else if params[i] == "4" {
							on = true
						}
					}
				} else if on {
					text += seq
				}
				l = l[n:]
				continue
			}
			break
		}
		if text != "" {
			out = append(out, text)
		}
	}
	return out
}

func TestSpellingMenu(t *testing.T) {
	h, c := spellHarness(t)
	h.typeText("Some Messagess")
	if got := underlined(c, h.app); len(got) != 0 {
		t.Errorf("underlined while it's typed: %q", got)
	}
	h.app.Update(spellIdleMsg{c, c.sp.seq - 1}) // from an earlier key
	if got := underlined(c, h.app); len(got) != 0 {
		t.Errorf("underlined too early: %q", got)
	}
	h.app.Update(spellIdleMsg{c, c.sp.seq})
	if got := underlined(c, h.app); len(got) != 1 || got[0] != "Messagess" {
		t.Errorf("underlined = %q", got)
	}
	h.typeText(" are wich")
	if s := h.screen(); !strings.Contains(s, "ctrl+l spelling") {
		t.Errorf("no hint:\n%s", s)
	}

	// At the end of "wich": its menu, under it. Then on to the first.
	h.app.Update(ctrlL)
	if m := c.sp.menu; m == nil || m.word != "wich" {
		t.Fatalf("the menu is on %+v", m)
	}
	h.app.Update(ctrlL)
	view := h.dump("spelling-menu")
	lines := strings.Split(view, "\n")
	found := false
	for i, l := range lines {
		if at := strings.Index(l, "Some Messagess are wich"); at >= 0 {
			x := ansi.StringWidth(l[:at]) + 5
			below := ansi.Cut(lines[i+2], x, x+8)
			found = below == "Messages"
			if !found {
				t.Errorf("under the word there's %q:\n%s", below, view)
			}
			break
		}
	}
	if !found || !strings.Contains(view, "Add to dictionary") || !strings.Contains(view, "Ignore in this message") {
		t.Errorf("no menu:\n%s", view)
	}
	h.key("enter")
	if got := c.ta.Value(); got != "Some Messages are wich" || c.sp.menu != nil {
		t.Errorf("text = %q", got)
	}

	// Ignored in this twt, and only in it.
	h.app.Update(ctrlL)
	h.key("up", "enter")
	if n := len(c.findTypos(h.app)); n != 0 {
		t.Errorf("%d typos after ignoring one", n)
	}
	h.app.Update(ctrlL)
	if c.sp.menu != nil {
		t.Error("a menu without misspelled words")
	}
	h.app.openComposer(composeNew, nil, "wich", "")
	c2 := h.app.overlays[1].(*composer)
	if n := len(c2.findTypos(h.app)); n != 1 {
		t.Errorf("%d typos in another twt, want 1", n)
	}

	// Added for good.
	h.app.Update(ctrlL)
	h.key("up", "up", "enter")
	if n := len(c2.findTypos(h.app)); n != 0 {
		t.Errorf("%d typos after adding the word", n)
	}
	b, err := os.ReadFile(filepath.Join(h.app.paths.DictDir, "personal.txt"))
	if string(b) != "wich\n" {
		t.Errorf("personal.txt = %q, %v", b, err)
	}
}

// Other keys close the menu and do what they do.
func TestSpellingMenuOtherKeys(t *testing.T) {
	h, c := spellHarness(t)
	h.typeText("teh")
	h.app.Update(ctrlL)
	h.key("esc")
	if c.sp.menu != nil || len(h.app.overlays) != 1 {
		t.Fatal("esc should close the menu only")
	}
	h.app.Update(ctrlL)
	h.typeText("m")
	if c.sp.menu != nil || c.ta.Value() != "tehm" {
		t.Errorf("typing with the menu open: %q", c.ta.Value())
	}
	h.app.Update(ctrlL)
	h.app.Update(tea.PasteMsg{Content: "pasted"})
	if c.sp.menu != nil {
		t.Error("the menu stays after a paste")
	}
}

func TestSpellingOff(t *testing.T) {
	h := newHarness(t, media.ProtoIdenticon)
	h.app.cfg.Spelling.Enabled = false
	h.size(160, 48)
	if cmd := h.app.openComposer(composeNew, nil, "teh", ""); cmd != nil {
		t.Error("the dictionary is read with spell checking off")
	}
	h.app.Update(ctrlL)
	if s := h.screen(); !strings.Contains(s, "Spell checking is off") {
		t.Errorf("ctrl+l doesn't say it's off:\n%s", s)
	}
}

// The nicks of those you follow are right, and a quote isn't checked.
func TestSpellingSkipsNames(t *testing.T) {
	h, c := spellHarness(t)
	c.ta.SetValue("> teh quote\nthanks prologic and movq")
	if got := c.findTypos(h.app); len(got) != 0 {
		t.Errorf("typos = %+v", got)
	}
}

// The underlines are on the words themselves however the text wraps and
// scrolls, and the menu stays inside the window.
func TestSpellingPositions(t *testing.T) {
	h, c := spellHarness(t)
	words := []string{
		strings.Repeat("some words 你好 that wrap 🎉 and a wrongg one, ", 14) + "\n\nshort wrongg\n" + strings.Repeat("1", 76) + "\n" + strings.Repeat("wrongg", 25) + " end",
		strings.Repeat("wrongg ", 24),
		strings.Repeat("wrongg wrongg\n", 12),
	}
	for n, text := range words {
		for _, sz := range [][2]int{{160, 48}, {80, 30}, {50, 24}} {
			h.size(sz[0], sz[1])
			c.ta.SetValue(text)
			c.sp.menu, c.sp.typing = nil, false
			c.ta.MoveToBegin()
			total := len(c.findTypos(h.app))
			if total < 3 {
				t.Fatalf("%d typos", total)
			}
			for i := range total {
				h.app.Update(ctrlL)
				view := c.boxView(h.app)
				if plain := ansi.Strip(view); plain != ansi.Strip(c.ta.View()) {
					t.Fatalf("underlining changes the text:\n%s", plain)
				}
				for _, l := range underlined(c, h.app) {
					// A word longer than the box goes on in the next row.
					if rest := strings.ReplaceAll(l, "wrongg", ""); !strings.Contains("wronggwrongg", rest) {
						t.Fatalf("text %d at %v, word %d: %q is underlined", n, sz, i, l)
					}
				}
				box := c.View(h.app)
				w, ht := lipgloss.Size(box)
				x, y := c.position(h.app, w, ht)
				menu, mx, my := c.popup(h.app, x, y)
				mw, mh := lipgloss.Size(menu)
				if menu == "" || mx < 0 || my < 0 || mx+mw > sz[0] || my+mh > sz[1] {
					t.Fatalf("text %d at %v, word %d: the menu is %dx%d at %d,%d", n, sz, i, mw, mh, mx, my)
				}
				// The word is right above the menu, or below it.
				lines := strings.Split(ansi.Strip(box), "\n")
				row := my - 1 - y
				if at := c.spans(c.sp.menu.line, c.sp.menu.start, c.sp.menu.end); my+mh <= y+c.textY+at[0].row-c.ta.ScrollYOffset() {
					row = my + mh - y
				}
				if row < 0 || row >= len(lines) || !strings.Contains(lines[row], "wrongg") {
					t.Fatalf("text %d at %v, word %d: the menu isn't by its word\n%s", n, sz, i, ansi.Strip(box))
				}
			}
			h.key("esc")
		}
	}
}
