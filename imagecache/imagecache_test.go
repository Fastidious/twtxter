package imagecache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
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

// pngHeader is the start of a w×h PNG: enough for image.DecodeConfig,
// without the pixels such an image would need.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := []byte("IHDR")
	chunk = binary.BigEndian.AppendUint32(chunk, w)
	chunk = binary.BigEndian.AppendUint32(chunk, h)
	chunk = append(chunk, 8, 2, 0, 0, 0) // 8-bit RGB
	b.Write(binary.BigEndian.AppendUint32(nil, 13))
	b.Write(chunk)
	b.Write(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(chunk)))
	return b.Bytes()
}

// A cached image is used as it is for a day; then the server is asked
// whether it changed, and the cached copy stands in when it can't answer.
func TestRevalidates(t *testing.T) {
	var mu sync.Mutex
	img := pngBytes(10, 10)
	var requests, notModified int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		etag := fmt.Sprintf(`"%x"`, sha256.Sum256(img))
		if r.Header.Get("If-None-Match") == etag {
			notModified++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write(img)
	}))
	c := New(t.TempDir(), 1<<20, "test")
	url := srv.URL + "/avatar"
	path := c.path(url)
	age := func() {
		old := time.Now().Add(-2 * Fresh)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	width := func(want int) {
		t.Helper()
		b, err := c.Get(context.Background(), url)
		if err != nil {
			t.Fatal(err)
		}
		if cfg, _, _ := Config(b); cfg.Width != want {
			t.Errorf("width = %d, want %d", cfg.Width, want)
		}
	}
	counts := func(req, nm int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if requests != req || notModified != nm {
			t.Errorf("requests %d (304s %d), want %d (%d)", requests, notModified, req, nm)
		}
	}

	width(10)
	width(10) // fresh: no request
	counts(1, 0)

	age() // stale and unchanged: one conditional request, 304
	width(10)
	counts(2, 1)
	if st, _ := os.Stat(path); time.Since(st.ModTime()) > time.Minute {
		t.Errorf("a 304 didn't renew the cached copy")
	}

	mu.Lock()
	img = pngBytes(20, 20) // the avatar changes at the same URL
	mu.Unlock()
	age()
	width(20)
	counts(3, 1)

	srv.Close() // the server goes away: the cached copy stands in
	age()
	width(20)
	if _, err := New(t.TempDir(), 1<<20, "test").Get(context.Background(), url); err == nil {
		t.Errorf("no cache and no server, yet no error")
	}
}

// An image of more pixels than MaxPixels is refused from its header, before
// anything is decoded, and isn't kept.
func TestPixelLimit(t *testing.T) {
	bomb := pngHeader(10_000, 10_000) // 100 MP in 33 bytes
	if _, _, err := Config(bomb); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Config: %v, want ErrTooLarge", err)
	}
	if _, err := Decode(bomb, 0); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Decode: %v, want ErrTooLarge", err)
	}
	if cfg, _, err := Config(pngHeader(8000, 5000)); err != nil || cfg.Width != 8000 {
		t.Errorf("a 40 MP header: %v %v, want it accepted", cfg, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bomb.png":
			w.Write(bomb)
		case "/big.png":
			w.Write(make([]byte, 2048))
		default:
			w.Write([]byte("<svg/>"))
		}
	}))
	defer srv.Close()
	c := New(t.TempDir(), 1024, "test")
	for path, want := range map[string]error{"/bomb.png": ErrTooLarge, "/big.png": ErrTooLarge, "/x.svg": image.ErrFormat} {
		if _, err := c.Get(context.Background(), srv.URL+path); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
	}
	if files, _ := os.ReadDir(c.Dir); len(files) != 0 {
		t.Errorf("refused images were kept: %v", files)
	}
}

func TestDecodeScales(t *testing.T) {
	for _, tc := range []struct{ w, h, max, wantW, wantH int }{
		{30, 10, 15, 15, 5},
		{10, 30, 15, 5, 15},
		{30, 10, 0, 30, 10},
		{30, 10, 40, 30, 10},
		{100, 1, 10, 10, 1},
	} {
		img, err := Decode(pngBytes(tc.w, tc.h), tc.max)
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != tc.wantW || b.Dy() != tc.wantH {
			t.Errorf("%d×%d at most %d: %d×%d, want %d×%d", tc.w, tc.h, tc.max, b.Dx(), b.Dy(), tc.wantW, tc.wantH)
		}
	}
}
