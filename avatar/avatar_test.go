package avatar

import (
	"bytes"
	"image/color"
	"testing"
)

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
}

// Seed is part of what other programs rely on: a feed keeps its color
// across them only while these values hold.
func TestSeed(t *testing.T) {
	for url, want := range map[string]uint32{
		"":                                    0x811c9dc5, // FNV-1a's offset basis
		"a":                                   0xe40c292c,
		"https://example.com/~ada/twtxt.txt":  0x091d35bc,
		"HTTPS://Example.com/~ADA/twtxt.txt/": 0x091d35bc, // case and a trailing slash don't count
	} {
		if got := Seed(url); got != want {
			t.Errorf("Seed(%q) = %#x, want %#x", url, got, want)
		}
	}
}
