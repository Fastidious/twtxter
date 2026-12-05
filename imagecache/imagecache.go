// Package imagecache fetches the images feeds link to and keeps them on
// disk, and decodes them within a limit on their size in pixels: a small
// file can unpack to an enormous image (a decompression bomb), and
// decoding one would use up the memory of whatever reads it.
package imagecache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // the formats Config and Decode read
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"git.mills.io/fastidious/twtxter/fetch"
)

// MaxPixels is the most pixels an image may have: 40 megapixels, 160 MB
// once decoded, more than the largest phone photo.
const MaxPixels = 40_000_000

// ErrTooLarge is the error for an image over the Cache's MaxBytes or over
// MaxPixels.
var ErrTooLarge = errors.New("image too large")

// Fresh is how long a cached image is used as it is. After that the server
// is asked again, conditionally where it can answer "not modified", so a
// changed avatar shows up within a day even at the same URL. When the
// server can't be reached the cached copy is used.
const Fresh = 24 * time.Hour

// Cache fetches images and keeps them in Dir, one file per URL.
type Cache struct {
	Dir string
	// Client fetches http(s) images.
	Client *http.Client
	// Fetcher fetches images on Gemini and Gopher; without one, only
	// http(s) images load.
	Fetcher *fetch.Fetcher
	// MaxBytes caps an image file (8 MiB when not positive).
	MaxBytes  int64
	UserAgent string
}

// New returns a Cache keeping images in dir, with a client that gives up
// on a server after 20 seconds.
func New(dir string, maxBytes int64, userAgent string) *Cache {
	return &Cache{
		Dir:       dir,
		Client:    &http.Client{Timeout: 20 * time.Second},
		MaxBytes:  maxBytes,
		UserAgent: userAgent,
	}
}

// Get returns the image file at url: the cached copy while it is fresh,
// otherwise the server's. It only returns, and only keeps, files that
// Config accepts.
func (c *Cache) Get(ctx context.Context, url string) ([]byte, error) {
	path := c.path(url)
	var cached []byte
	var have validators
	if st, err := os.Stat(path); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			if _, _, err := Config(b); err == nil {
				if time.Since(st.ModTime()) < Fresh {
					return b, nil
				}
				cached = b
				if v, err := os.ReadFile(path + ".v"); err == nil {
					have.ETag, have.LastModified, _ = strings.Cut(string(v), "\n")
				}
			}
		}
	}
	b, got, notModified, err := c.download(ctx, url, have)
	switch {
	case notModified && cached != nil:
		now := time.Now()
		_ = os.Chtimes(path, now, now)
		return cached, nil
	case err != nil && cached != nil:
		return cached, nil
	case err != nil:
		return nil, err
	}
	if _, _, err := Config(b); err != nil {
		return nil, err
	}
	c.store(path, b, got)
	return b, nil
}

// Config returns an image's format and size, reading only its header. It
// fails for a format Decode can't read (GIF, JPEG, PNG and WebP are known)
// and for an image of more than MaxPixels.
func Config(b []byte) (image.Config, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	switch {
	case err != nil:
		return cfg, format, err
	case cfg.Width <= 0 || cfg.Height <= 0:
		return cfg, format, errors.New("image has no pixels")
	case int64(cfg.Width)*int64(cfg.Height) > MaxPixels:
		return cfg, format, fmt.Errorf("%w: %d×%d pixels", ErrTooLarge, cfg.Width, cfg.Height)
	}
	return cfg, format, nil
}

// Decode decodes an image that Config accepts, scaled down to at most
// maxSide pixels on its long side when maxSide is positive.
func Decode(b []byte, maxSide int) (image.Image, error) {
	if _, _, err := Config(b); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	bd := img.Bounds()
	w, h := bd.Dx(), bd.Dy()
	if maxSide <= 0 || (w <= maxSide && h <= maxSide) {
		return img, nil
	}
	if w > h {
		w, h = maxSide, h*maxSide/w
	} else {
		w, h = w*maxSide/h, maxSide
	}
	dst := image.NewRGBA(image.Rect(0, 0, max(1, w), max(1, h)))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, bd, draw.Over, nil)
	return dst, nil
}

func (c *Cache) path(url string) string {
	sum := sha256.Sum256([]byte(url)) // the #fragment (cache buster) is part of the key
	return filepath.Join(c.Dir, hex.EncodeToString(sum[:16]))
}

// validators identify the cached copy of an image to its server.
type validators struct {
	ETag, LastModified string
}

func (c *Cache) maxBytes() int64 {
	if c.MaxBytes > 0 {
		return c.MaxBytes
	}
	return 8 << 20
}

// download reads an image, up to MaxBytes. With validators from a cached
// copy it asks conditionally, and notModified reports that the copy is
// still current.
func (c *Cache) download(ctx context.Context, url string, have validators) (b []byte, got validators, notModified bool, err error) {
	if c.Fetcher != nil && (strings.HasPrefix(url, "gemini://") || strings.HasPrefix(url, "gopher://")) {
		res := c.Fetcher.Fetch(ctx, fetch.Request{URL: url, MaxBytes: c.maxBytes(), ETag: have.ETag})
		if errors.Is(res.Err, fetch.ErrTooLarge) {
			return nil, got, false, ErrTooLarge
		}
		return res.Body, validators{ETag: res.ETag}, res.NotModified, res.Err
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return nil, got, false, errors.New("unsupported image URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, got, false, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	if have.ETag != "" {
		req.Header.Set("If-None-Match", have.ETag)
	}
	if have.LastModified != "" {
		req.Header.Set("If-Modified-Since", have.LastModified)
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, got, false, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified && (have.ETag != "" || have.LastModified != ""):
		return nil, have, true, nil
	case resp.StatusCode != http.StatusOK:
		return nil, got, false, fmt.Errorf("HTTP %s", resp.Status)
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, c.maxBytes()+1))
	if err != nil {
		return nil, got, false, err
	}
	if int64(len(b)) > c.maxBytes() {
		return nil, got, false, ErrTooLarge
	}
	got = validators{ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")}
	return b, got, false, nil
}

// store keeps an image and its validators; a cache that can't be written
// only means fetching again.
func (c *Cache) store(path string, b []byte, v validators) {
	if os.MkdirAll(c.Dir, 0o755) != nil || writeFile(path, b) != nil {
		return
	}
	if v != (validators{}) {
		_ = writeFile(path+".v", []byte(v.ETag+"\n"+v.LastModified))
	} else {
		_ = os.Remove(path + ".v")
	}
}

// writeFile replaces path in one step, so that a Get running at the same
// time never reads half a file.
func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
