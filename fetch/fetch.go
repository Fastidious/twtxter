// Package fetch retrieves twtxt feeds over HTTP(S), Gemini and Gopher with
// conditional requests, size limits and redirect bookkeeping.
package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// Request describes one feed fetch.
type Request struct {
	URL          string
	ETag         string
	LastModified string
	// UserAgent is sent over HTTP only: Gemini and Gopher requests carry
	// nothing but the URL.
	UserAgent string
	// MaxBytes overrides the Fetcher's size cap when positive.
	MaxBytes int64
}

// Result is the outcome of a fetch.
type Result struct {
	Status       int // the HTTP or Gemini status; 0 for Gopher
	Body         []byte
	ETag         string
	LastModified string
	NotModified  bool
	// PermanentRedirect is set when the server answered 301/308 (Gemini: 31)
	// for the requested URL. The content is still fetched from the target,
	// but the feed URL is never changed without asking the user.
	PermanentRedirect string
	Err               error
	Duration          time.Duration
}

// Fetcher performs fetches.
type Fetcher struct {
	Client   *http.Client
	MaxBytes int64
	// Timeout bounds a whole Gemini or Gopher exchange (HTTP uses Client's).
	Timeout time.Duration
	// Pins remembers the certificate each Gemini server presented first.
	Pins PinStore
	// NetDialer, when set, makes the Gemini and Gopher connections, which
	// don't go through Client. A program that must keep away from some
	// addresses checks them in its Control, as it does in the dialer of
	// Client's transport. A zero Timeout becomes the Fetcher's.
	NetDialer *net.Dialer
}

// New returns a Fetcher with the given per-request timeout and size cap.
// Its Gemini certificate pins live in memory until Pins is replaced.
func New(timeout time.Duration, maxBytes int64) *Fetcher {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 4
	tr.ResponseHeaderTimeout = timeout
	return &Fetcher{
		Client:   &http.Client{Transport: tr, Timeout: timeout},
		MaxBytes: maxBytes,
		Timeout:  timeout,
		Pins:     NewMemoryPins(),
	}
}

// Supported reports whether a feed can be fetched from rawURL: an absolute
// http, https, gemini or gopher URL with a host.
func Supported(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "http", "https", "gemini", "gopher":
		return true
	}
	return false
}

// ErrTooLarge is returned for bodies over the size cap.
var ErrTooLarge = errors.New("feed exceeds size limit")

// Fetch retrieves req.URL, conditionally where the protocol allows.
func (f *Fetcher) Fetch(ctx context.Context, req Request) Result {
	start := time.Now()
	res := f.fetch(ctx, req)
	res.Duration = time.Since(start)
	return res
}

func (f *Fetcher) fetch(ctx context.Context, req Request) Result {
	u, err := url.Parse(req.URL)
	if err == nil && u.Host != "" {
		switch u.Scheme {
		case "http", "https":
			return f.fetchHTTP(ctx, req)
		case "gemini":
			return f.fetchGemini(ctx, req, u)
		case "gopher":
			return f.fetchGopher(ctx, req, u)
		}
	}
	return Result{Err: fmt.Errorf("unsupported URL %q (only http, https, gemini and gopher)", req.URL)}
}

func (f *Fetcher) fetchHTTP(ctx context.Context, req Request) (res Result) {
	var permanent string
	client := *f.Client
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		// Only the first hop matters: is the URL we were asked for moved?
		if len(via) == 1 && r.Response != nil {
			if c := r.Response.StatusCode; c == http.StatusMovedPermanently || c == http.StatusPermanentRedirect {
				permanent = r.URL.String()
			}
		}
		return nil
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		res.Err = err
		return res
	}
	hr.Header.Set("User-Agent", req.UserAgent)
	hr.Header.Set("Accept", "text/plain, */*;q=0.5")
	if req.ETag != "" {
		hr.Header.Set("If-None-Match", req.ETag)
	}
	if req.LastModified != "" {
		hr.Header.Set("If-Modified-Since", req.LastModified)
	}
	resp, err := client.Do(hr)
	if err != nil {
		res.Err = err
		return res
	}
	defer resp.Body.Close()
	res.Status = resp.StatusCode
	res.PermanentRedirect = permanent
	switch {
	case resp.StatusCode == http.StatusNotModified:
		res.NotModified = true
		return res
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		res.Err = fmt.Errorf("HTTP %s", printable(resp.Status))
		return res
	}
	res.Body, res.Err = readBody(resp.Body, f.limit(req))
	if res.Err != nil {
		res.Body = nil
		return res
	}
	res.ETag = resp.Header.Get("ETag")
	res.LastModified = resp.Header.Get("Last-Modified")
	return res
}

func (f *Fetcher) limit(req Request) int64 {
	switch {
	case req.MaxBytes > 0:
		return req.MaxBytes
	case f.MaxBytes > 0:
		return f.MaxBytes
	}
	return 10 << 20
}

func (f *Fetcher) timeout() time.Duration {
	switch {
	case f.Timeout > 0:
		return f.Timeout
	case f.Client != nil && f.Client.Timeout > 0:
		return f.Client.Timeout
	}
	return 30 * time.Second
}

// dialer makes Gemini and Gopher connections: NetDialer's settings, with
// the Fetcher's timeout when it sets none.
func (f *Fetcher) dialer() *net.Dialer {
	if f.NetDialer == nil {
		return &net.Dialer{Timeout: f.timeout()}
	}
	d := *f.NetDialer
	if d.Timeout == 0 {
		d.Timeout = f.timeout()
	}
	return &d
}

// readBody reads r to the end, failing with ErrTooLarge past limit bytes.
func readBody(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, ErrTooLarge
	}
	return body, nil
}

// unchanged completes a fetch over a protocol without conditional requests
// (Gemini, Gopher). A hash of the body stands in for the ETag, so a feed
// that hasn't changed since the last fetch reports NotModified and isn't
// parsed and stored again.
func unchanged(res *Result, req Request, body []byte) {
	sum := sha256.Sum256(body)
	tag := "sha256:" + hex.EncodeToString(sum[:16])
	if req.ETag == tag {
		res.NotModified = true
		return
	}
	res.Body, res.ETag = body, tag
}

// printable makes server-supplied text (status lines, error messages) safe
// to show in a terminal: control characters become spaces and it is cut
// to a reasonable length.
func printable(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

// Backoff returns the delay before retrying a feed after n consecutive
// failures: interval doubled per failure, capped at 24 hours.
func Backoff(interval time.Duration, failures int) time.Duration {
	d := interval
	for i := 0; i < failures && d < 24*time.Hour; i++ {
		d *= 2
	}
	return min(d, 24*time.Hour)
}
