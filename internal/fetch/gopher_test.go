package fetch

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"git.mills.io/fastidious/twtxter/internal/fetch/fetchtest"
)

func TestGopher(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := fetchtest.NewGopher(t, func(sel string) string {
		mu.Lock()
		got = append(got, sel)
		mu.Unlock()
		switch sel {
		case "/twtxt.txt":
			return feedBody
		case "/dotted.txt":
			return strings.ReplaceAll(feedBody, "\n", "\r\n") + ".\r\n"
		case "/q?x=1":
			return feedBody
		case "/big.txt":
			return strings.Repeat("x", 2048)
		}
		return "3'" + sel + "' doesn't exist!\t\terror.host\t1\r\n.\r\n"
	})
	f := New(5*time.Second, 1024)
	ctx := context.Background()

	r := f.Fetch(ctx, Request{URL: srv.URL + "/0/twtxt.txt"})
	if r.Err != nil || string(r.Body) != feedBody || r.ETag == "" {
		t.Fatalf("fetch: %+v", r)
	}
	if again := f.Fetch(ctx, Request{URL: srv.URL + "/0/twtxt.txt", ETag: r.ETag}); again.Err != nil || !again.NotModified {
		t.Errorf("unchanged body must be NotModified: %+v", again)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/0/dotted.txt"})
	if want := strings.ReplaceAll(feedBody, "\n", "\r\n"); r.Err != nil || string(r.Body) != want {
		t.Errorf("terminator not removed: %q", r.Body)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/0/q?x=1"}); r.Err != nil {
		t.Errorf("selector with ?: %v", r.Err)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/0/big.txt"}); r.Err != ErrTooLarge {
		t.Errorf("size cap: %v", r.Err)
	}
	r = f.Fetch(ctx, Request{URL: srv.URL + "/0/missing.txt"})
	if r.Err == nil || r.Err.Error() != "Gopher error: '/missing.txt' doesn't exist!" {
		t.Errorf("error reply: %v", r.Err)
	}
	if r = f.Fetch(ctx, Request{URL: srv.URL + "/0/a%0D%0Ab"}); r.Err == nil {
		t.Errorf("CR LF in a selector was sent")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"/twtxt.txt", "/twtxt.txt", "/dotted.txt", "/q?x=1", "/big.txt", "/missing.txt"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("selectors = %q", got)
	}
}
