// Command fixtureserver serves a set of realistic twtxt feeds and prepares a
// throwaway twtxter configuration that follows them, for development and
// demos. Nothing outside the chosen directory is touched.
//
//	go run ./tools/fixtureserver -dir /tmp/twtxter-demo
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/fixtures"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8765", "listen address")
	dir := flag.String("dir", filepath.Join(os.TempDir(), "twtxter-demo"), "demo directory (config, feed, data)")
	flag.Parse()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	me := base + "/me/twtxt.txt"
	fx := fixtures.New(base, me, time.Now())

	if err := os.MkdirAll(*dir, 0o755); err != nil {
		log.Fatal(err)
	}
	feed := filepath.Join(*dir, "feed", "twtxt.txt")
	if _, err := os.Stat(feed); os.IsNotExist(err) {
		os.MkdirAll(filepath.Dir(feed), 0o755)
		if err := os.WriteFile(feed, fx.OwnFeed("me"), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	cfgPath := filepath.Join(*dir, "config.toml")
	hook := `cp "$TWTXTER_FEED_FILE" "` + filepath.Join(*dir, "published.txt") + `" && echo "published $TWTXTER_ACTION $TWTXTER_TWT_HASH"`
	if err := config.WriteNew(cfgPath, config.Me{Nick: "me", URL: me, FeedFile: feed}, hook); err != nil {
		log.Fatal(err)
	}

	// Serve the user's own (local) feed too, so it can be fetched.
	mux := http.NewServeMux()
	mux.HandleFunc("/me/twtxt.txt", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, feed)
	})
	mux.Handle("/", fx.Handler())

	fmt.Printf("Serving fixture feeds on %s\n\nRun twtxter against them with:\n\n", base)
	fmt.Printf("  XDG_DATA_HOME=%s XDG_CACHE_HOME=%s go run ./cmd/twtxter --config %s\n\n",
		filepath.Join(*dir, "data"), filepath.Join(*dir, "cache"), cfgPath)
	log.Fatal(http.Serve(ln, mux))
}
