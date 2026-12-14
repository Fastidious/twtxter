package pod_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.mills.io/fastidious/twtxter/internal/pod"
	"git.mills.io/fastidious/twtxter/internal/pod/podtest"
)

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{
		"twtxter.com":                      "https://twtxter.com",
		" TWTXTER.com/ ":                   "https://twtxter.com",
		"https://twtxter.com/~ada?x=1#top": "https://twtxter.com",
		"pod.example:8443":                 "https://pod.example:8443",
		"localhost:8090":                   "http://localhost:8090",
		"127.0.0.1:8090/login":             "http://127.0.0.1:8090",
		"http://[::1]:8090":                "http://[::1]:8090",
		"http://twtxter.com":               "",
		"gopher://twtxter.com":             "",
		"https://user:pw@twtxter.com":      "",
		"":                                 "",
		"two words":                        "",
	} {
		got, err := pod.Address(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("Address(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestConnect(t *testing.T) {
	p := podtest.New("ada")
	defer p.Close()
	ctx := context.Background()
	c := pod.New(p.URL, "", "test")
	code, err := c.Connect(ctx, "twtxter on a test")
	if err != nil || code.Code != "WXYZ-2345" {
		t.Fatalf("%+v %v", code, err)
	}
	if got, err := c.Poll(ctx, code.DeviceCode); err != nil || !got.Pending {
		t.Fatalf("%+v %v", got, err)
	}
	p.Approve()
	got, err := c.Poll(ctx, code.DeviceCode)
	if err != nil || got.Nick != "ada" || got.Token == "" {
		t.Fatalf("%+v %v", got, err)
	}
	c.Token = got.Token
	if err := c.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Changes(ctx, "", ""); !pod.Disconnected(err) {
		t.Errorf("after disconnecting: %v", err)
	}
}

// The token never follows a redirect, and what isn't a pod is said to be so.
func TestNotThePod(t *testing.T) {
	var asked bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer other.Close()
	moved := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusMovedPermanently))
	defer moved.Close()
	_, err := pod.New(moved.URL, "secret", "test").Connect(context.Background(), "x")
	if err == nil || asked || !strings.Contains(err.Error(), "leads to "+pod.Host(other.URL)) {
		t.Errorf("redirect: %v, followed %v", err, asked)
	}
	none := httptest.NewServer(http.NotFoundHandler())
	defer none.Close()
	if _, err := pod.New(none.URL, "", "test").Connect(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("no such page: %v", err)
	}
	if _, err := pod.New(other.URL, "", "test").Connect(context.Background(), "x"); err == nil {
		t.Error("connected to something that isn't a pod")
	}
}

func TestHomeKeepsTheTokenPrivate(t *testing.T) {
	dir := t.TempDir()
	h := pod.HomeOf(dir, "https://pod.example:8443", "../Ada")
	if !strings.HasPrefix(h.DB(), filepath.Join(dir, "pods")+string(filepath.Separator)) || strings.Contains(h.DB(), ":") {
		t.Errorf("database at %s", h.DB())
	}
	if tok, err := h.Token(); tok != "" || err != nil {
		t.Errorf("before: %q %v", tok, err)
	}
	if err := h.SaveToken("secret"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(h.DB()), "token")
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", st.Mode(), err)
	}
	if st, _ := os.Stat(filepath.Dir(path)); st.Mode().Perm() != 0o700 {
		t.Errorf("folder %v", st.Mode())
	}
	if tok, _ := h.Token(); tok != "secret" {
		t.Errorf("read %q", tok)
	}
	if err := h.Forget(); err != nil {
		t.Fatal(err)
	}
	if tok, err := h.Token(); tok != "" || err != nil {
		t.Errorf("after: %q %v", tok, err)
	}
}
