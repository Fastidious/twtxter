package media

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/charmbracelet/x/ansi/sixel"
	"golang.org/x/image/draw"
)

// Fit returns the largest cols x rows box that keeps the image's aspect
// ratio within maxCols x maxRows, given the cell size in pixels.
func Fit(img image.Image, maxCols, maxRows, cellW, cellH int) (cols, rows int) {
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 || maxCols <= 0 || maxRows <= 0 {
		return 0, 0
	}
	// Image size in cells at native resolution.
	w := float64(b.Dx()) / float64(cellW)
	h := float64(b.Dy()) / float64(cellH)
	scale := min(float64(maxCols)/w, float64(maxRows)/h)
	cols = max(1, int(w*scale+0.5))
	rows = max(1, int(h*scale+0.5))
	return min(cols, maxCols), min(rows, maxRows)
}

func resize(img image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
	return dst
}

// cover scales img to fill w x h, center-cropping the overflow (for square
// avatars from non-square images).
func cover(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw*h > sh*w { // too wide
		nw := sh * w / h
		b.Min.X += (sw - nw) / 2
		b.Max.X = b.Min.X + nw
	} else if sh*w > sw*h { // too tall
		nh := sw * h / w
		b.Min.Y += (sh - nh) / 2
		b.Max.Y = b.Min.Y + nh
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}

func sgrFg(c color.RGBA) string { return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", c.R, c.G, c.B) }
func sgrBg(c color.RGBA) string { return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c.R, c.G, c.B) }

// HalfBlock renders img into cols x rows cells using "▀" with truecolor
// foreground (upper pixel) and background (lower pixel). Mostly transparent
// pixels fall back to the terminal background.
func HalfBlock(img *image.RGBA, cols, rows int) string {
	var b strings.Builder
	at := func(x, y int) (color.RGBA, bool) {
		c := img.RGBAAt(x, y)
		if c.A < 128 {
			return c, false
		}
		if c.A < 255 { // un-premultiply
			c.R = uint8(uint32(c.R) * 255 / uint32(c.A))
			c.G = uint8(uint32(c.G) * 255 / uint32(c.A))
			c.B = uint8(uint32(c.B) * 255 / uint32(c.A))
		}
		return c, true
	}
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			top, tok := at(x, 2*y)
			bot, bok := at(x, 2*y+1)
			switch {
			case tok && bok:
				b.WriteString(sgrFg(top) + sgrBg(bot) + "▀")
			case tok:
				b.WriteString(sgrFg(top) + "\x1b[49m▀")
			case bok:
				b.WriteString(sgrFg(bot) + "\x1b[49m▄")
			default:
				b.WriteString("\x1b[39;49m ")
			}
		}
		b.WriteString("\x1b[m")
		if y < rows-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// KittyTransmit returns the escape sequences that upload img under id and
// create a virtual placement of cols x rows cells for Unicode placeholders.
// Upload and placement are separate commands, which is more robust inside
// TUI renderers than the one-shot form.
func KittyTransmit(img image.Image, id uint32, cols, rows int, tmux bool) string {
	var buf bytes.Buffer
	opts := &kitty.Options{
		Action:       kitty.Transmit,
		ID:           int(id),
		Format:       kitty.PNG,
		Transmission: kitty.Direct,
		Quiet:        2,
		Chunk:        true,
	}
	if tmux {
		opts.ChunkFormatter = ansi.TmuxPassthrough
	}
	if err := kitty.EncodeGraphics(&buf, img, opts); err != nil {
		return ""
	}
	place := ansi.KittyGraphics(nil, "a=p", "U=1", fmt.Sprintf("i=%d", id), fmt.Sprintf("c=%d", cols), fmt.Sprintf("r=%d", rows), "q=2")
	if tmux {
		place = ansi.TmuxPassthrough(place)
	}
	buf.WriteString(place)
	return buf.String()
}

// KittyDelete frees an uploaded image.
func KittyDelete(id uint32) string {
	return ansi.KittyGraphics(nil, "a=d", "d=I", fmt.Sprintf("i=%d", id), "q=2")
}

// KittyPlaceholders renders the Unicode placeholder cells for a virtual
// placement: U+10EEEE with row/column diacritics, colored with the image ID.
func KittyPlaceholders(id uint32, cols, rows int) string {
	var b strings.Builder
	fg := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (id>>16)&0xff, (id>>8)&0xff, id&0xff)
	for y := 0; y < rows; y++ {
		b.WriteString(fg)
		for x := 0; x < cols; x++ {
			b.WriteRune(kitty.Placeholder)
			b.WriteRune(kitty.Diacritic(y))
			b.WriteRune(kitty.Diacritic(x))
		}
		b.WriteString("\x1b[39m")
		if y < rows-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// Sixel encodes img as a Sixel sequence.
func Sixel(img image.Image) string {
	var buf bytes.Buffer
	if err := (&sixel.Encoder{}).Encode(&buf, img); err != nil {
		return ""
	}
	return ansi.SixelGraphics(0, 1, 0, buf.Bytes())
}

// ITerm2 encodes img with the iTerm2 inline image protocol, sized in cells.
func ITerm2(img image.Image, cols, rows int) string {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return ""
	}
	payload := make([]byte, base64Len(buf.Len()))
	encodeBase64(payload, buf.Bytes())
	return fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=%d;height=%d;preserveAspectRatio=1;doNotMoveCursor=1:%s\x07",
		buf.Len(), cols, rows, payload)
}
