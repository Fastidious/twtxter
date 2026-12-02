package media

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

// A cached image is used as it is for a day; then the server is asked
// whether it changed, and the cached copy stands in when it can't answer.
func TestImageCacheRevalidates(t *testing.T) {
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
	m := NewManager(Caps{}, t.TempDir(), 1<<20, "test")
	url := srv.URL + "/avatar"
	path := m.cachePath(url)
	age := func() {
		old := time.Now().Add(-2 * cacheFresh)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	width := func(want int) {
		t.Helper()
		got, err := m.fetch(url)
		if err != nil {
			t.Fatal(err)
		}
		if w := got.Bounds().Dx(); w != want {
			t.Errorf("width = %d, want %d", w, want)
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
	if _, err := NewManager(Caps{}, t.TempDir(), 1<<20, "test").fetch(url); err == nil {
		t.Errorf("no cache and no server, yet no error")
	}
}
