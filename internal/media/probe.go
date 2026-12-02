// Package media detects terminal graphics capabilities and renders images
// (avatars, inline media) with the best protocol available: Kitty Unicode
// placeholders, half-blocks, or identicons; plus iTerm2/Sixel for the
// static image viewer.
package media

import (
	"bytes"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/muesli/cancelreader"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Protocol is an image rendering method.
type Protocol int

const (
	ProtoNone Protocol = iota
	ProtoIdenticon
	ProtoHalfBlock
	ProtoKitty
	ProtoITerm2
	ProtoSixel
)

func (p Protocol) String() string {
	return [...]string{"none", "identicon", "halfblock", "kitty", "iterm2", "sixel"}[p]
}

// Caps describes what the terminal can do.
type Caps struct {
	Inline  Protocol // for scrolling lists (avatars, previews)
	Overlay Protocol // for the static full-size image viewer
	CellW   int      // cell size in pixels
	CellH   int
	Tmux    bool
	Term    string // detected terminal, for notifications and diagnostics
}

// Probe determines capabilities. setting is the images.protocol config
// value; "auto" detects, anything else forces that protocol.
func Probe(setting string) Caps {
	c := Caps{CellW: 8, CellH: 16, Term: detectTerm()}
	c.Tmux = os.Getenv("TMUX") != ""
	if ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil && ws.Col > 0 && ws.Row > 0 && ws.Xpixel > 0 && ws.Ypixel > 0 {
		c.CellW = int(ws.Xpixel) / int(ws.Col)
		c.CellH = int(ws.Ypixel) / int(ws.Row)
	}
	switch setting {
	case "none":
		c.Inline, c.Overlay = ProtoNone, ProtoNone
		return c
	case "identicon":
		c.Inline, c.Overlay = ProtoIdenticon, ProtoHalfBlock
		return c
	case "halfblock":
		c.Inline, c.Overlay = ProtoHalfBlock, ProtoHalfBlock
		return c
	case "kitty":
		c.Inline, c.Overlay = ProtoKitty, ProtoKitty
		return c
	case "iterm2":
		c.Inline, c.Overlay = ProtoHalfBlock, ProtoITerm2
		return c
	case "sixel":
		c.Inline, c.Overlay = ProtoHalfBlock, ProtoSixel
		return c
	}

	q := query()
	if q.cellW > 0 && q.cellH > 0 {
		c.CellW, c.CellH = q.cellW, q.cellH
	}
	c.Inline, c.Overlay = ProtoHalfBlock, ProtoHalfBlock
	placeholders := c.Term == "kitty" || c.Term == "ghostty"
	switch {
	case q.kitty && placeholders && !c.Tmux:
		c.Inline, c.Overlay = ProtoKitty, ProtoKitty
	case q.kitty && !c.Tmux:
		c.Overlay = ProtoKitty
	case (c.Term == "iterm2" || c.Term == "wezterm") && !c.Tmux:
		c.Overlay = ProtoITerm2
	case q.sixel && !c.Tmux:
		c.Overlay = ProtoSixel
	}
	if c.CellW <= 0 || c.CellH <= 0 {
		c.CellW, c.CellH = 8, 16
	}
	return c
}

func detectTerm() string {
	tp := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	t := os.Getenv("TERM")
	switch {
	case os.Getenv("KITTY_WINDOW_ID") != "" || t == "xterm-kitty":
		return "kitty"
	case tp == "ghostty" || t == "xterm-ghostty" || os.Getenv("GHOSTTY_RESOURCES_DIR") != "":
		return "ghostty"
	case tp == "iterm.app" || os.Getenv("LC_TERMINAL") == "iTerm2":
		return "iterm2"
	case tp == "wezterm" || os.Getenv("WEZTERM_EXECUTABLE") != "":
		return "wezterm"
	case tp == "apple_terminal":
		return "apple"
	case os.Getenv("WT_SESSION") != "":
		return "windows-terminal"
	case os.Getenv("KONSOLE_VERSION") != "":
		return "konsole"
	case strings.HasPrefix(t, "foot"):
		return "foot"
	case tp == "vscode":
		return "vscode"
	}
	return tp
}

type queryResult struct {
	kitty        bool
	sixel        bool
	cellW, cellH int
}

var (
	reKitty = regexp.MustCompile(`\x1b_Gi=31;OK\x1b\\`)
	reCell  = regexp.MustCompile(`\x1b\[6;(\d+);(\d+)t`)
	reDA1   = regexp.MustCompile(`\x1b\[\?([\d;]*)c`)
)

// query asks the terminal about Kitty graphics, cell size and Sixel (via
// DA1). Every terminal answers DA1, so reading stops at its reply; a short
// timeout guards against terminals that answer nothing.
func query() queryResult {
	var res queryResult
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return res
	}
	defer tty.Close()
	old, err := term.MakeRaw(int(tty.Fd()))
	if err != nil {
		return res
	}
	defer term.Restore(int(tty.Fd()), old)
	cr, err := cancelreader.NewReader(tty)
	if err != nil {
		return res
	}
	defer cr.Close()

	if _, err := tty.WriteString("\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\" + "\x1b[16t" + "\x1b[c"); err != nil {
		return res
	}
	done := make(chan []byte, 1)
	go func() {
		var buf bytes.Buffer
		b := make([]byte, 256)
		for {
			n, err := cr.Read(b)
			buf.Write(b[:n])
			if err != nil || reDA1.Match(buf.Bytes()) {
				done <- buf.Bytes()
				return
			}
		}
	}()
	var out []byte
	select {
	case out = <-done:
	case <-time.After(300 * time.Millisecond):
		cr.Cancel()
		out = <-done
	}
	res.kitty = reKitty.Match(out)
	if m := reCell.FindSubmatch(out); m != nil {
		res.cellH, _ = strconv.Atoi(string(m[1]))
		res.cellW, _ = strconv.Atoi(string(m[2]))
	}
	if m := reDA1.FindSubmatch(out); m != nil {
		for _, p := range strings.Split(string(m[1]), ";") {
			if p == "4" {
				res.sixel = true
			}
		}
	}
	return res
}
