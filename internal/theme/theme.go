// Package theme defines twtxter's color palettes and derived styles.
package theme

import (
	"fmt"
	"hash/fnv"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/pelletier/go-toml/v2"
)

// Palette is a set of semantic colors for one appearance (dark or light).
type Palette struct {
	Text        color.Color
	Muted       color.Color
	Faint       color.Color
	Accent      color.Color
	AccentSoft  color.Color
	Border      color.Color
	BorderFocus color.Color
	SurfaceSel  color.Color // subtle background of the selected card; nil = none
	Unread      color.Color
	Mention     color.Color
	Warn        color.Color
	Error       color.Color
	Success     color.Color
	Link        color.Color
	Code        color.Color
	CodeBg      color.Color
	OnAccent    color.Color // text on accent backgrounds

	// Author colors: either a fixed list (hashed into) or OKLCH lightness and
	// chroma for hue-hashing.
	Authors []color.Color
	AuthorL float64
	AuthorC float64
}

// Theme is a named pair of palettes.
type Theme struct {
	Name  string
	Dark  Palette
	Light Palette
}

func hex(s string) color.Color { return lipgloss.Color(s) }

func hexes(ss ...string) []color.Color {
	out := make([]color.Color, len(ss))
	for i, s := range ss {
		out[i] = hex(s)
	}
	return out
}

// Builtins are the themes shipped with twtxter.
var Builtins = map[string]*Theme{
	"twtxter": {
		Name: "twtxter",
		// "Ink & amber": warm neutrals with one amber accent.
		Dark: Palette{
			Text: hex("#E6E1D6"), Muted: hex("#A39E92"), Faint: hex("#625E56"),
			Accent: hex("#F0A04B"), AccentSoft: hex("#3B2F22"), Border: hex("#3A3732"), BorderFocus: hex("#F0A04B"),
			SurfaceSel: hex("#23211E"), Unread: hex("#F0A04B"), Mention: hex("#EE8A7A"),
			Warn: hex("#E8C15A"), Error: hex("#E5604F"), Success: hex("#8CC084"),
			Link: hex("#86B6DB"), Code: hex("#CDB8EC"), CodeBg: hex("#2A2733"), OnAccent: hex("#1B1A17"),
			AuthorL: 0.80, AuthorC: 0.10,
		},
		// "Paper & rust".
		Light: Palette{
			Text: hex("#2B2822"), Muted: hex("#6A6459"), Faint: hex("#A59E91"),
			Accent: hex("#B8611A"), AccentSoft: hex("#F4E3D1"), Border: hex("#DAD3C6"), BorderFocus: hex("#B8611A"),
			SurfaceSel: hex("#F2ECE2"), Unread: hex("#B8611A"), Mention: hex("#B4473A"),
			Warn: hex("#9A6A00"), Error: hex("#B3261E"), Success: hex("#3E7B3A"),
			Link: hex("#2F6E9E"), Code: hex("#6B4FA0"), CodeBg: hex("#EFEAF5"), OnAccent: hex("#FFFFFF"),
			AuthorL: 0.50, AuthorC: 0.12,
		},
	},
	"catppuccin": {
		Name: "catppuccin",
		Dark: Palette{ // Mocha
			Text: hex("#CDD6F4"), Muted: hex("#A6ADC8"), Faint: hex("#6C7086"),
			Accent: hex("#CBA6F7"), AccentSoft: hex("#3B3450"), Border: hex("#45475A"), BorderFocus: hex("#CBA6F7"),
			SurfaceSel: hex("#262637"), Unread: hex("#CBA6F7"), Mention: hex("#F38BA8"),
			Warn: hex("#F9E2AF"), Error: hex("#F38BA8"), Success: hex("#A6E3A1"),
			Link: hex("#89B4FA"), Code: hex("#F5C2E7"), CodeBg: hex("#181825"), OnAccent: hex("#1E1E2E"),
			Authors: hexes("#F5E0DC", "#F2CDCD", "#F5C2E7", "#CBA6F7", "#F38BA8", "#EBA0AC", "#FAB387", "#F9E2AF", "#A6E3A1", "#94E2D5", "#89DCEB", "#74C7EC", "#89B4FA", "#B4BEFE"),
		},
		Light: Palette{ // Latte
			Text: hex("#4C4F69"), Muted: hex("#6C6F85"), Faint: hex("#9CA0B0"),
			Accent: hex("#8839EF"), AccentSoft: hex("#E6DAFB"), Border: hex("#CCD0DA"), BorderFocus: hex("#8839EF"),
			SurfaceSel: hex("#E6E9EF"), Unread: hex("#8839EF"), Mention: hex("#D20F39"),
			Warn: hex("#DF8E1D"), Error: hex("#D20F39"), Success: hex("#40A02B"),
			Link: hex("#1E66F5"), Code: hex("#EA76CB"), CodeBg: hex("#E6E9EF"), OnAccent: hex("#EFF1F5"),
			Authors: hexes("#DC8A78", "#DD7878", "#EA76CB", "#8839EF", "#D20F39", "#E64553", "#FE640B", "#DF8E1D", "#40A02B", "#179299", "#04A5E5", "#209FB5", "#1E66F5", "#7287FD"),
		},
	},
	"tokyonight": {
		Name: "tokyonight",
		Dark: Palette{
			Text: hex("#C0CAF5"), Muted: hex("#A9B1D6"), Faint: hex("#565F89"),
			Accent: hex("#7AA2F7"), AccentSoft: hex("#283457"), Border: hex("#3B4261"), BorderFocus: hex("#7AA2F7"),
			SurfaceSel: hex("#222436"), Unread: hex("#FF9E64"), Mention: hex("#F7768E"),
			Warn: hex("#E0AF68"), Error: hex("#DB4B4B"), Success: hex("#9ECE6A"),
			Link: hex("#7DCFFF"), Code: hex("#BB9AF7"), CodeBg: hex("#16161E"), OnAccent: hex("#1A1B26"),
			Authors: hexes("#7AA2F7", "#7DCFFF", "#BB9AF7", "#9ECE6A", "#E0AF68", "#FF9E64", "#F7768E", "#73DACA", "#B4F9F8", "#2AC3DE", "#C0CAF5"),
		},
		Light: Palette{
			Text: hex("#3760BF"), Muted: hex("#6172B0"), Faint: hex("#A8AECB"),
			Accent: hex("#2E7DE9"), AccentSoft: hex("#D5DEF5"), Border: hex("#C4C8DA"), BorderFocus: hex("#2E7DE9"),
			SurfaceSel: hex("#DFE2EE"), Unread: hex("#B15C00"), Mention: hex("#F52A65"),
			Warn: hex("#8C6C3E"), Error: hex("#C64343"), Success: hex("#587539"),
			Link: hex("#007197"), Code: hex("#9854F1"), CodeBg: hex("#E1E2E7"), OnAccent: hex("#FFFFFF"),
			Authors: hexes("#2E7DE9", "#007197", "#9854F1", "#587539", "#8C6C3E", "#B15C00", "#F52A65", "#387068", "#118C74", "#3760BF"),
		},
	},
	"gruvbox": {
		Name: "gruvbox",
		Dark: Palette{
			Text: hex("#EBDBB2"), Muted: hex("#BDAE93"), Faint: hex("#7C6F64"),
			Accent: hex("#FE8019"), AccentSoft: hex("#4A3426"), Border: hex("#504945"), BorderFocus: hex("#FE8019"),
			SurfaceSel: hex("#32302F"), Unread: hex("#FE8019"), Mention: hex("#FB4934"),
			Warn: hex("#FABD2F"), Error: hex("#FB4934"), Success: hex("#B8BB26"),
			Link: hex("#83A598"), Code: hex("#D3869B"), CodeBg: hex("#1D2021"), OnAccent: hex("#282828"),
			Authors: hexes("#FB4934", "#B8BB26", "#FABD2F", "#83A598", "#D3869B", "#8EC07C", "#FE8019", "#EBDBB2"),
		},
		Light: Palette{
			Text: hex("#3C3836"), Muted: hex("#665C54"), Faint: hex("#A89984"),
			Accent: hex("#AF3A03"), AccentSoft: hex("#F2E5BC"), Border: hex("#D5C4A1"), BorderFocus: hex("#AF3A03"),
			SurfaceSel: hex("#EBDBB2"), Unread: hex("#AF3A03"), Mention: hex("#9D0006"),
			Warn: hex("#B57614"), Error: hex("#9D0006"), Success: hex("#79740E"),
			Link: hex("#076678"), Code: hex("#8F3F71"), CodeBg: hex("#F2E5BC"), OnAccent: hex("#FBF1C7"),
			Authors: hexes("#9D0006", "#79740E", "#B57614", "#076678", "#8F3F71", "#427B58", "#AF3A03", "#3C3836"),
		},
	},
	"ansi": ansiTheme(),
}

// ansiTheme uses only the terminal's 16 colors so it inherits whatever
// palette the terminal is configured with.
func ansiTheme() *Theme {
	c := func(n int) color.Color { return lipgloss.ANSIColor(n) }
	p := Palette{
		Text: lipgloss.NoColor{}, Muted: c(7), Faint: c(8),
		Accent: c(3), AccentSoft: nil, Border: c(8), BorderFocus: c(3),
		SurfaceSel: nil, Unread: c(3), Mention: c(1),
		Warn: c(3), Error: c(1), Success: c(2),
		Link: c(4), Code: c(5), CodeBg: nil, OnAccent: c(0),
		Authors: []color.Color{c(1), c(2), c(3), c(4), c(5), c(6), c(9), c(10), c(11), c(12), c(13), c(14)},
	}
	return &Theme{Name: "ansi", Dark: p, Light: p}
}

// Names lists the built-in themes and custom themes found in dir.
func Names(dir string) []string {
	var out []string
	for n := range Builtins {
		out = append(out, n)
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".toml") {
				out = append(out, strings.TrimSuffix(e.Name(), ".toml"))
			}
		}
	}
	sort.Strings(out)
	return out
}

// Load returns a built-in theme or a custom one from dir/<name>.toml.
// Custom themes may set any palette key in [dark] and [light] tables; unset
// keys inherit from the "base" theme (default "twtxter").
func Load(name, dir string) (*Theme, error) {
	if t, ok := Builtins[name]; ok {
		return t, nil
	}
	path := filepath.Join(dir, name+".toml")
	b, err := os.ReadFile(path)
	if err != nil {
		return Builtins["twtxter"], fmt.Errorf("theme %q: %w", name, err)
	}
	var raw struct {
		Base  string            `toml:"base"`
		Dark  map[string]any    `toml:"dark"`
		Light map[string]any    `toml:"light"`
		_     map[string]string `toml:"-"`
	}
	if err := toml.Unmarshal(b, &raw); err != nil {
		return Builtins["twtxter"], fmt.Errorf("%s: %w", path, err)
	}
	base := Builtins["twtxter"]
	if b, ok := Builtins[raw.Base]; ok {
		base = b
	}
	t := &Theme{Name: name, Dark: base.Dark, Light: base.Light}
	if err := apply(&t.Dark, raw.Dark); err != nil {
		return base, fmt.Errorf("%s [dark]: %w", path, err)
	}
	if err := apply(&t.Light, raw.Light); err != nil {
		return base, fmt.Errorf("%s [light]: %w", path, err)
	}
	return t, nil
}

func apply(p *Palette, m map[string]any) error {
	fields := map[string]*color.Color{
		"text": &p.Text, "muted": &p.Muted, "faint": &p.Faint, "accent": &p.Accent, "accent_soft": &p.AccentSoft,
		"border": &p.Border, "border_focus": &p.BorderFocus, "surface_sel": &p.SurfaceSel, "unread": &p.Unread,
		"mention": &p.Mention, "warn": &p.Warn, "error": &p.Error, "success": &p.Success, "link": &p.Link,
		"code": &p.Code, "code_bg": &p.CodeBg, "on_accent": &p.OnAccent,
	}
	for k, v := range m {
		switch k {
		case "authors":
			list, ok := v.([]any)
			if !ok {
				return fmt.Errorf("authors must be a list of colors")
			}
			p.Authors = nil
			for _, x := range list {
				s, _ := x.(string)
				p.Authors = append(p.Authors, hex(s))
			}
		case "author_lightness":
			f, _ := v.(float64)
			p.AuthorL, p.Authors = f, nil
		case "author_chroma":
			f, _ := v.(float64)
			p.AuthorC, p.Authors = f, nil
		default:
			dst, ok := fields[k]
			if !ok {
				return fmt.Errorf("unknown color %q", k)
			}
			s, _ := v.(string)
			if s == "" || s == "none" {
				*dst = nil
				continue
			}
			*dst = hex(s)
		}
	}
	return nil
}

// Author returns the stable color for a feed URL.
func (p *Palette) Author(url string) color.Color {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(strings.TrimSuffix(url, "/"))))
	n := h.Sum32()
	if len(p.Authors) > 0 {
		return p.Authors[n%uint32(len(p.Authors))]
	}
	hue := float64(n%3600) / 10
	c := colorful.OkLch(p.AuthorL, p.AuthorC, hue).Clamped()
	return lipgloss.Color(c.Hex())
}
