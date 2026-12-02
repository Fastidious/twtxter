package fetch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/fetch/fetchtest"
)

const feedBody = "# nick = cap\n2026-01-01T00:00:00Z\thello from a capsule\n"

func geminiFeeds(path string) (int, string, string) {
	switch path {
	case "/twtxt.txt":
		return 20, "text/plain; charset=utf-8", feedBody
	case "/old.txt":
		return 31, "/twtxt.txt", ""
	case "/temp.txt":
		return 30, "twtxt.txt", ""
	case "/loop.txt":
		return 30, "/loop.txt", ""
	case "/web.txt":
		return 31, "https://example.com/twtxt.txt", ""
	case "/big.txt":
		return 20, "text/plain", strings.Repeat("x", 2048)
	case "/input":
		return 10, "Your name?", ""
	case "/evil":
		return 51, "gone \x1b[31mred\x1b[0m", ""
	}
	return 51, "Not found", ""
}

func TestGemini(t *testing.T) {
	srv := fetchtest.NewGemini(t, geminiFeeds)
	f := New(5*time.Second, 1024)
	ctx := context.Background()

	r := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt#frag"})
	if r.Err != nil || r.Status != 20 || string(r.Body) != feedBody || r.ETag == "" {
		t.Fatalf("fetch: %+v", r)
	}
	again := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt", ETag: r.ETag})
	if again.Err != nil || !again.NotModified || again.Body != nil {
		t.Errorf("unchanged body must be NotModified: %+v", again)
	}

	r = f.Fetch(ctx, Request{URL: srv.URL + "/old.txt"})
	if r.Err != nil || r.PermanentRedirect != srv.URL+"/twtxt.txt" || string(r.Body) != feedBody {
		t.Errorf("31: %+v", r)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/temp.txt"})
	if r.Err != nil || r.PermanentRedirect != "" || string(r.Body) != feedBody {
		t.Errorf("30 must not be permanent: %+v", r)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/loop.txt"}); r.Err == nil || !strings.Contains(r.Err.Error(), "too many redirects") {
		t.Errorf("redirect loop: %+v", r.Err)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/web.txt"}); r.Err == nil {
		t.Errorf("cross-protocol redirect followed: %+v", r)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/big.txt"}); r.Err != ErrTooLarge {
		t.Errorf("size cap: %v", r.Err)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/big.txt", MaxBytes: 4096}); r.Err != nil {
		t.Errorf("per-request cap: %v", r.Err)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/missing"}); r.Err == nil || r.Status != 51 || r.Err.Error() != "Gemini 51 not found" {
		t.Errorf("51: %+v", r)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/input"}); r.Err == nil || r.Status != 10 {
		t.Errorf("10: %+v", r)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/evil"}); r.Err == nil || strings.ContainsRune(r.Err.Error(), '\x1b') {
		t.Errorf("server text must be made printable: %q", r.Err)
	}
}

func TestGeminiTrustOnFirstUse(t *testing.T) {
	srv := fetchtest.NewGemini(t, geminiFeeds)
	pins := NewMemoryPins()
	f := New(5*time.Second, 1<<20)
	f.Pins = pins
	ctx := context.Background()
	key := PinKey(srv.URL + "/twtxt.txt")
	if key != strings.TrimPrefix(srv.URL, "gemini://") {
		t.Fatalf("PinKey = %q", key)
	}

	// First use pins the certificate.
	if r := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt"}); r.Err != nil {
		t.Fatal(r.Err)
	}
	first, until, ok := pins.Pin(key)
	if !ok || len(first) != 64 || until.Before(time.Now()) {
		t.Fatalf("pin = %q %v %v", first, until, ok)
	}

	// A new key before the pinned certificate expires is refused.
	srv.SetCert(t, time.Now().Add(365*24*time.Hour))
	r := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt"})
	var cc *CertChangedError
	if !errors.As(r.Err, &cc) || cc.Server != key || cc.Pinned != first || cc.Fingerprint == first {
		t.Fatalf("changed cert: %+v", r)
	}
	if r.Body != nil {
		t.Errorf("body read from an untrusted server")
	}
	if pins.Pending(key) != cc.Fingerprint {
		t.Errorf("change not recorded for review")
	}
	if got, _, _ := pins.Pin(key); got != first {
		t.Errorf("pin replaced without asking")
	}

	// Once the user trusts it, it works.
	_ = pins.TrustPin(key, cc.Fingerprint, time.Now().Add(time.Hour))
	if r := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt"}); r.Err != nil {
		t.Fatalf("after trusting: %v", r.Err)
	}

	// When the pinned certificate has expired, a new one is expected.
	_ = pins.TrustPin(key, "0000", time.Now().Add(-time.Hour))
	if r := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt"}); r.Err != nil {
		t.Fatalf("after the pin expired: %v", r.Err)
	}
	if got, _, _ := pins.Pin(key); got != cc.Fingerprint {
		t.Errorf("expired pin not replaced: %q", got)
	}

	// The same key with a new expiry (a renewal) keeps the pin and updates it.
	_ = pins.TrustPin(key, cc.Fingerprint, time.Now().Add(time.Minute))
	if r := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt"}); r.Err != nil {
		t.Fatal(r.Err)
	}
	if _, until, _ := pins.Pin(key); until.Before(time.Now().Add(300 * 24 * time.Hour)) {
		t.Errorf("renewed expiry not recorded: %v", until)
	}
}

func TestSupported(t *testing.T) {
	for u, want := range map[string]bool{
		"https://example.com/twtxt.txt":    true,
		"http://example.com/twtxt.txt":     true,
		"gemini://example.com/twtxt.txt":   true,
		"GEMINI://example.com/twtxt.txt":   true,
		"gopher://example.com/0/twtxt.txt": true,
		"ftp://example.com/twtxt.txt":      false,
		"gemini:/twtxt.txt":                false,
		"example.com/twtxt.txt":            false,
		"":                                 false,
	} {
		if got := Supported(u); got != want {
			t.Errorf("Supported(%q) = %v", u, got)
		}
	}
	if ServerName("example.com:1965") != "example.com" || ServerName("example.com:1966") != "example.com:1966" {
		t.Errorf("ServerName")
	}
	if PinKey("https://example.com/") != "" || PinKey("gemini://Example.COM/x") != "example.com:1965" {
		t.Errorf("PinKey")
	}
}
