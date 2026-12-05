package fetch

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/fetch/fetchtest"
)

func TestFetch(t *testing.T) {
	var gotUA string
	mux := http.NewServeMux()
	mux.HandleFunc("/twtxt.txt", func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Write([]byte("2024-01-01T00:00:00Z\thello\n"))
	})
	mux.HandleFunc("/old.txt", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/twtxt.txt", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/temp.txt", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/twtxt.txt", http.StatusFound)
	})
	mux.HandleFunc("/big.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("x", 2048)))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := New(5*time.Second, 1024)
	ctx := context.Background()
	ua := "twtxter/1.0 (+https://me.example/twtxt.txt; @me)"
	r := f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt", UserAgent: ua})
	if r.Err != nil || r.Status != 200 || r.ETag != `"v1"` || !strings.Contains(string(r.Body), "hello") {
		t.Fatalf("first fetch: %+v", r)
	}
	if gotUA != ua {
		t.Errorf("UA = %q", gotUA)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/twtxt.txt", ETag: r.ETag, UserAgent: ua})
	if !r.NotModified || r.Err != nil {
		t.Errorf("conditional: %+v", r)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/old.txt", UserAgent: ua})
	if r.Err != nil || r.PermanentRedirect != srv.URL+"/twtxt.txt" {
		t.Errorf("301: %+v", r)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/temp.txt", UserAgent: ua})
	if r.Err != nil || r.PermanentRedirect != "" {
		t.Errorf("302 must not be permanent: %+v", r)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/big.txt", UserAgent: ua})
	if r.Err != ErrTooLarge {
		t.Errorf("size cap: %+v", r.Err)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/missing", UserAgent: ua})
	if r.Err == nil || r.Status != 404 {
		t.Errorf("404: %+v", r)
	}
	r = f.Fetch(ctx, Request{URL: "ftp://x/twtxt.txt"})
	if r.Err == nil {
		t.Errorf("ftp accepted")
	}
}

func TestBackoff(t *testing.T) {
	if Backoff(10*time.Minute, 0) != 10*time.Minute || Backoff(10*time.Minute, 2) != 40*time.Minute || Backoff(time.Hour, 20) != 24*time.Hour {
		t.Errorf("backoff wrong")
	}
}

// Gemini and Gopher connect through NetDialer, so a program that refuses
// some addresses refuses them there too.
func TestNetDialer(t *testing.T) {
	refused := errors.New("refused")
	var dialed []string
	f := New(5*time.Second, 1<<20)
	f.NetDialer = &net.Dialer{Control: func(network, address string, _ syscall.RawConn) error {
		dialed = append(dialed, address)
		return refused
	}}
	gem := fetchtest.NewGemini(t, func(string) (int, string, string) { return 20, "text/plain", feedBody })
	goph := fetchtest.NewGopher(t, func(string) string { return feedBody })
	for _, u := range []string{gem.URL + "/twtxt.txt", goph.URL + "/0/twtxt.txt"} {
		if r := f.Fetch(context.Background(), Request{URL: u}); !errors.Is(r.Err, refused) {
			t.Errorf("%s: err = %v, want the dialer's refusal", u, r.Err)
		}
	}
	if len(dialed) != 2 {
		t.Errorf("dialed %v, want both servers", dialed)
	}
	if f.NetDialer.Timeout != 0 {
		t.Errorf("the Fetcher changed the dialer it was given")
	}

	// Without a refusal the same dialer connects.
	f.NetDialer = &net.Dialer{}
	if r := f.Fetch(context.Background(), Request{URL: goph.URL + "/0/twtxt.txt"}); r.Err != nil || string(r.Body) != feedBody {
		t.Errorf("gopher through NetDialer: %+v", r)
	}
}
