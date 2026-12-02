package media

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func pngBytes(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 4), uint8(y * 4), 200, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func TestKittyPipeline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(pngBytes(64, 48))
	}))
	defer srv.Close()
	m := NewManager(Caps{Inline: ProtoKitty, Overlay: ProtoKitty, CellW: 8, CellH: 16}, t.TempDir(), 1<<20, "test")
	u := srv.URL + "/a.png#v2"
	if _, ok := m.Avatar(u, 4, 2); ok {
		t.Fatal("rendered before loading")
	}
	if msg := m.Load(u)(); msg.Err != nil {
		t.Fatal(msg.Err)
	}
	if m.Load(u) != nil {
		t.Error("second Load should be a no-op")
	}
	// Before the upload, half-blocks are shown and an upload is queued.
	s, ok := m.Avatar(u, 4, 2)
	if !ok || !strings.Contains(s, "▀") || !m.HasPending() {
		t.Fatalf("pre-upload render = %q pending=%v", s, m.HasPending())
	}
	seq := m.Flush()
	// a=t (transmit only) is the protocol default, so it may be omitted;
	// it must not display (a=T) the image itself.
	if !strings.HasPrefix(seq, "\x1b_G") || !strings.Contains(seq, "f=100") || strings.Contains(seq, "a=T") {
		t.Errorf("bad transmit command %q", seq[:min(len(seq), 80)])
	}
	if !strings.Contains(seq, "U=1") || !strings.Contains(seq, "c=4") || !strings.Contains(seq, "r=2") {
		t.Errorf("no virtual placement in upload")
	}
	s, _ = m.Avatar(u, 4, 2)
	if strings.Count(s, "\U0010EEEE") != 8 {
		t.Errorf("placeholders = %d, want 8", strings.Count(s, "\U0010EEEE"))
	}
	if w := ansi.StringWidth(strings.Split(s, "\n")[0]); w != 4 {
		t.Errorf("placeholder row width = %d, want 4", w)
	}
	if m.Flush() != "" {
		t.Errorf("upload sent twice")
	}
	// Queuing an upload wakes whoever flushes; queuing it again while it's
	// pending doesn't block or wake twice.
	select {
	case <-m.Wake():
	default:
	}
	m.Avatar(u, 8, 4)
	m.Avatar(u, 8, 4)
	select {
	case <-m.Wake():
	default:
		t.Fatal("queued upload didn't wake")
	}
	select {
	case <-m.Wake():
		t.Error("woke twice for one upload")
	default:
	}
}

func TestHalfBlockAndFit(t *testing.T) {
	img, _ := png.Decode(bytes.NewReader(pngBytes(160, 90)))
	c, r := Fit(img, 40, 10, 8, 16)
	if c != 36 || r != 10 {
		t.Errorf("Fit = %dx%d", c, r)
	}
	s := HalfBlock(resize(img, c, r*2), c, r)
	lines := strings.Split(s, "\n")
	if len(lines) != r || ansi.StringWidth(lines[0]) != c {
		t.Errorf("halfblock %d lines, width %d", len(lines), ansi.StringWidth(lines[0]))
	}
}

func TestDefaultAvatar(t *testing.T) {
	a := DefaultAvatar("https://a.example/twtxt.txt", color.RGBA{200, 120, 60, 255})
	b := DefaultAvatar("https://a.example/twtxt.txt", color.RGBA{200, 120, 60, 255})
	c := DefaultAvatar("https://b.example/twtxt.txt", color.RGBA{200, 120, 60, 255})
	if !bytes.Equal(a.Pix, b.Pix) {
		t.Errorf("default avatar is not deterministic")
	}
	if bytes.Equal(a.Pix, c.Pix) {
		t.Errorf("different feeds got identical avatars")
	}
	// Hard-edged pixel art: every 8x8 block is a single color.
	at := func(x, y int) color.RGBA { return a.RGBAAt(x, y) }
	if at(0, 0) != at(7, 7) || at(8, 0) != at(15, 7) {
		t.Errorf("blocks are not uniform")
	}
	// It renders through the shared path like any loaded image.
	m := NewManager(Caps{Inline: ProtoHalfBlock, CellW: 8, CellH: 16}, t.TempDir(), 1<<20, "test")
	m.Register("default:x", func() image.Image { return a })
	s, ok := m.Avatar("default:x", 4, 2)
	if !ok || len(strings.Split(s, "\n")) != 2 || ansi.StringWidth(strings.Split(s, "\n")[0]) != 4 {
		t.Errorf("registered avatar didn't render as 4x2: %q", s)
	}
}
