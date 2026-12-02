// Package fetch retrieves twtxt feeds over HTTP(S) with conditional
// requests, size limits and redirect bookkeeping.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Request describes one feed fetch.
type Request struct {
	URL          string
	ETag         string
	LastModified string
	UserAgent    string
}

// Result is the outcome of a fetch.
type Result struct {
	Status       int
	Body         []byte
	ETag         string
	LastModified string
	NotModified  bool
	// PermanentRedirect is set when the server answered 301/308 for the
	// requested URL. The content is still fetched from the target, but the
	// feed URL is never changed without asking the user.
	PermanentRedirect string
	Err               error
	Duration          time.Duration
}

// Fetcher performs HTTP fetches.
type Fetcher struct {
	Client   *http.Client
	MaxBytes int64
}

// New returns a Fetcher with the given per-request timeout and size cap.
func New(timeout time.Duration, maxBytes int64) *Fetcher {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 4
	tr.ResponseHeaderTimeout = timeout
	return &Fetcher{
		Client:   &http.Client{Transport: tr, Timeout: timeout},
		MaxBytes: maxBytes,
	}
}

type redirectKey struct{}

// ErrTooLarge is returned for bodies over the size cap.
var ErrTooLarge = errors.New("feed exceeds size limit")

// Fetch performs a conditional GET.
func (f *Fetcher) Fetch(ctx context.Context, req Request) Result {
	start := time.Now()
	res := f.fetch(ctx, req)
	res.Duration = time.Since(start)
	return res
}

func (f *Fetcher) fetch(ctx context.Context, req Request) (res Result) {
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		res.Err = fmt.Errorf("unsupported URL %q (only http and https)", req.URL)
		return res
	}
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
		res.Err = fmt.Errorf("HTTP %s", resp.Status)
		return res
	}
	limit := f.MaxBytes
	if limit <= 0 {
		limit = 10 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		res.Err = err
		return res
	}
	if int64(len(body)) > limit {
		res.Err = ErrTooLarge
		return res
	}
	res.Body = body
	res.ETag = resp.Header.Get("ETag")
	res.LastModified = resp.Header.Get("Last-Modified")
	return res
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
