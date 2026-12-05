package media

import (
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"

	"git.mills.io/fastidious/twtxter/imagecache"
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
	// Cache fetches the images and keeps them on disk. Images on Gemini
	// and Gopher load once its Fetcher is set.
	Cache *imagecache.Cache

	mu      sync.Mutex
	entries map[string]*entry
	kitty   map[kittyKey]uint32 // transmitted virtual placements
	want    map[kittyKey]bool   // placements requested by the last render
	wake    chan struct{}       // signalled when a render queues an upload
	nextID  uint32
}

// NewManager creates a Manager caching files under dir.
func NewManager(caps Caps, dir string, maxBytes int64, userAgent string) *Manager {
	return &Manager{
		Caps:    caps,
		Cache:   imagecache.New(dir, maxBytes, userAgent),
		entries: map[string]*entry{},
		kitty:   map[kittyKey]uint32{},
		want:    map[kittyKey]bool{},
		wake:    make(chan struct{}, 1),
		nextID:  0x7a0001, // arbitrary non-zero base, distinct from other apps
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

func (m *Manager) fetch(url string) (image.Image, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := m.Cache.Get(ctx, url)
	if err != nil {
		return nil, err
	}
	// At most 1024px on the long side, to bound memory.
	return imagecache.Decode(b, 1024)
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
		if !m.want[kk] { // upload on the next Flush; half-blocks meanwhile
			m.want[kk] = true
			select {
			case m.wake <- struct{}{}:
			default: // a wake-up is already pending
			}
		}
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

// Wake receives when a render has queued Kitty uploads. Renders happen in
// View, which can't return commands, so the UI waits on this to Flush right
// after the frame that needs an upload rather than at its next update.
func (m *Manager) Wake() <-chan struct{} { return m.wake }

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

// Register makes img available under key as if it had been loaded, so it
// renders through the same path (half-blocks or Kitty) as fetched images.
func (m *Manager) Register(key string, img func() image.Image) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[key]; ok && e.state == stateOK {
		return
	}
	m.entries[key] = &entry{state: stateOK, img: img(), renders: map[[3]int]string{}}
}
