package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"git.mills.io/fastidious/twtxter/internal/fetch"
)

// LoadedMsg is sent when an image finished loading (or failed).
type LoadedMsg struct {
	URL string
	Err error
}

type state int

const (
	stateLoading state = iota
	stateOK
	stateFailed
)

type entry struct {
	state   state
	img     image.Image
	renders map[[3]int]string // (cols, rows, kind) -> rendered string
}

type kittyKey struct {
	url        string
	cols, rows int
}

// Manager loads, caches and renders images.
type Manager struct {
	Caps Caps
	// Fetcher loads images from Gemini and Gopher; without one, only
	// http(s) images load.
	Fetcher *fetch.Fetcher

	dir      string
	client   *http.Client
	maxBytes int64
	ua       string

	mu      sync.Mutex
	entries map[string]*entry
	kitty   map[kittyKey]uint32 // transmitted virtual placements
	want    map[kittyKey]bool   // placements requested by the last render
	nextID  uint32
}

// NewManager creates a Manager caching files under dir.
func NewManager(caps Caps, dir string, maxBytes int64, userAgent string) *Manager {
	return &Manager{
		Caps:     caps,
		dir:      dir,
		client:   &http.Client{Timeout: 20 * time.Second},
		maxBytes: maxBytes,
		ua:       userAgent,
		entries:  map[string]*entry{},
		kitty:    map[kittyKey]uint32{},
		want:     map[kittyKey]bool{},
		nextID:   0x7a0001, // arbitrary non-zero base, distinct from other apps
	}
}

// Enabled reports whether any image rendering is on.
func (m *Manager) Enabled() bool { return m.Caps.Inline != ProtoNone }

// Loaded returns the decoded image, if available.
func (m *Manager) Loaded(url string) (image.Image, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[url]
	if e == nil || e.state != stateOK {
		return nil, false
	}
	return e.img, true
}

// Failed reports whether loading url failed.
func (m *Manager) Failed(url string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[url]
	return e != nil && e.state == stateFailed
}

// Load starts loading url unless it is loading or loaded. The returned
// function is meant to run as a background command.
func (m *Manager) Load(url string) func() LoadedMsg {
	if url == "" || m.Caps.Inline == ProtoNone || m.Caps.Inline == ProtoIdenticon {
		return nil
	}
	m.mu.Lock()
	if _, ok := m.entries[url]; ok {
		m.mu.Unlock()
		return nil
	}
	m.entries[url] = &entry{state: stateLoading, renders: map[[3]int]string{}}
	m.mu.Unlock()
	return func() LoadedMsg {
		img, err := m.fetch(url)
		m.mu.Lock()
		e := m.entries[url]
		if err != nil {
			e.state = stateFailed
		} else {
			e.state, e.img = stateOK, img
		}
		m.mu.Unlock()
		return LoadedMsg{URL: url, Err: err}
	}
}

func (m *Manager) cachePath(url string) string {
	sum := sha256.Sum256([]byte(url)) // the #fragment (cache buster) is part of the key
	return filepath.Join(m.dir, hex.EncodeToString(sum[:16]))
}

func (m *Manager) fetch(url string) (image.Image, error) {
	path := m.cachePath(url)
	if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) < 7*24*time.Hour {
		if b, err := os.ReadFile(path); err == nil {
			if img, _, err := image.Decode(bytes.NewReader(b)); err == nil {
				return img, nil
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := m.download(ctx, url)
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	// Bound memory: keep at most 1024px on the long side.
	if bd := img.Bounds(); bd.Dx() > 1024 || bd.Dy() > 1024 {
		w, h := bd.Dx(), bd.Dy()
		if w > h {
			h, w = h*1024/w, 1024
		} else {
			w, h = w*1024/h, 1024
		}
		img = resize(img, max(1, w), max(1, h))
	}
	if err := os.MkdirAll(m.dir, 0o755); err == nil {
		_ = os.WriteFile(path, b, 0o644)
	}
	return img, nil
}

// download reads an image, up to maxBytes.
func (m *Manager) download(ctx context.Context, url string) ([]byte, error) {
	if m.Fetcher != nil && (strings.HasPrefix(url, "gemini://") || strings.HasPrefix(url, "gopher://")) {
		res := m.Fetcher.Fetch(ctx, fetch.Request{URL: url, MaxBytes: m.maxBytes})
		if errors.Is(res.Err, fetch.ErrTooLarge) {
			return nil, errors.New("image too large")
		}
		return res.Body, res.Err
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return nil, errors.New("unsupported image URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", m.ua)
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, m.maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > m.maxBytes {
		return nil, errors.New("image too large")
	}
	return b, nil
}

// Kinds of renders.
const (
	kindAvatar = iota
	kindMedia
)

// Avatar renders url as a cols x rows avatar (cropped to fill). It returns
// false when the image isn't loaded yet. With Kitty, the placeholders are
// only used once the placement has been transmitted (see Prepare);
// half-blocks are shown until then.
func (m *Manager) Avatar(url string, cols, rows int) (string, bool) {
	return m.render(url, cols, rows, kindAvatar)
}

// Media renders url as an inline image fitting maxCols x maxRows.
func (m *Manager) Media(url string, maxCols, maxRows int) (string, bool) {
	img, ok := m.Loaded(url)
	if !ok {
		return "", false
	}
	cols, rows := Fit(img, maxCols, maxRows, m.Caps.CellW, m.Caps.CellH)
	if cols == 0 {
		return "", false
	}
	return m.render(url, cols, rows, kindMedia)
}

// MediaSize returns the cell size Media would use.
func (m *Manager) MediaSize(url string, maxCols, maxRows int) (int, int, bool) {
	img, ok := m.Loaded(url)
	if !ok {
		return 0, 0, false
	}
	c, r := Fit(img, maxCols, maxRows, m.Caps.CellW, m.Caps.CellH)
	return c, r, c > 0
}

func (m *Manager) render(url string, cols, rows, kind int) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[url]
	if e == nil || e.state != stateOK {
		return "", false
	}
	if m.Caps.Inline == ProtoKitty {
		kk := kittyKey{url + "\x00" + fmt.Sprint(kind), cols, rows}
		if id, ok := m.kitty[kk]; ok {
			return KittyPlaceholders(id, cols, rows), true
		}
		m.want[kk] = true // upload on the next Flush; half-blocks meanwhile
	}
	k := [3]int{cols, rows, kind}
	if s, ok := e.renders[k]; ok {
		return s, true
	}
	var px *image.RGBA
	if kind == kindAvatar {
		px = cover(e.img, cols, rows*2)
	} else {
		px = resize(e.img, cols, rows*2)
	}
	s := HalfBlock(px, cols, rows)
	e.renders[k] = s
	return s, true
}

// HasPending reports whether renders requested Kitty uploads.
func (m *Manager) HasPending() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.want) > 0
}

// Flush returns the Kitty upload sequences for every placement requested
// since the last call (to be written with tea.Raw).
func (m *Manager) Flush() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	for kk := range m.want {
		delete(m.want, kk)
		if _, ok := m.kitty[kk]; ok {
			continue
		}
		url, kindS, _ := strings.Cut(kk.url, "\x00")
		e := m.entries[url]
		if e == nil || e.state != stateOK {
			continue
		}
		id := m.nextID
		m.nextID++
		pw, ph := kk.cols*m.Caps.CellW, kk.rows*m.Caps.CellH
		var img image.Image
		if kindS == fmt.Sprint(kindAvatar) {
			img = cover(e.img, pw, ph)
		} else {
			img = resize(e.img, pw, ph)
		}
		if seq := KittyTransmit(img, id, kk.cols, kk.rows, m.Caps.Tmux); seq != "" {
			m.kitty[kk] = id
			b.WriteString(seq)
		}
	}
	return b.String()
}

// Overlay renders url for the full-size viewer with the overlay protocol.
// It returns the escape sequence (for raw output) for Kitty/iTerm2/Sixel, or
// a half-block string to embed in the view.
func (m *Manager) Overlay(url string, maxCols, maxRows int) (raw string, text string, cols, rows int, ok bool) {
	img, ok := m.Loaded(url)
	if !ok {
		return "", "", 0, 0, false
	}
	cols, rows = Fit(img, maxCols, maxRows, m.Caps.CellW, m.Caps.CellH)
	if cols == 0 {
		return "", "", 0, 0, false
	}
	switch m.Caps.Overlay {
	case ProtoKitty:
		id := uint32(0x7affff)
		px := resize(img, cols*m.Caps.CellW, rows*m.Caps.CellH)
		return KittyDelete(id) + KittyTransmit(px, id, cols, rows, m.Caps.Tmux), KittyPlaceholders(id, cols, rows), cols, rows, true
	case ProtoITerm2:
		return ITerm2(img, cols, rows), "", cols, rows, true
	case ProtoSixel:
		px := resize(img, cols*m.Caps.CellW, rows*m.Caps.CellH)
		return Sixel(px), "", cols, rows, true
	}
	return "", HalfBlock(resize(img, cols, rows*2), cols, rows), cols, rows, true
}

func base64Len(n int) int { return base64.StdEncoding.EncodedLen(n) }

func encodeBase64(dst, src []byte) { base64.StdEncoding.Encode(dst, src) }
