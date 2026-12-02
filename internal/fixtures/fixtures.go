// Package fixtures generates a realistic set of twtxt feeds for tests and
// the development fixture server: threads with branches and deep nesting,
// Markdown, images, mentions, multiline twts, archives, a bot, a nick
// change and broken feeds.
package fixtures

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"git.mills.io/fastidious/twtxter/internal/twtxt"
)

// Server serves the fixture feeds.
type Server struct {
	Base  string // e.g. http://127.0.0.1:1234 (single-host mode)
	MeURL string
	Now   time.Time

	// virtual gives every feed its own host (prologic.example, …); the
	// client must route those hosts to this server.
	virtual bool

	mu    sync.Mutex
	files map[string][]byte
	hits  map[string]string // path -> last User-Agent
}

// Follows are the feeds a fixture user follows (local nick, feed id). Two
// different feeds are both called "xuu".
var Follows = [][2]string{
	{"prologic", "prologic"},
	{"movq", "movq"},
	{"lyse", "lyse"},
	{"xuu", "xuu"},
	{"xuu", "xuu2"},
	{"bender", "bender"},
	{"newsbot", "newsbot"},
	{"ghost", "ghost"},
	{"mover", "mover"},
}

// mentionNick is the nick other feeds use when mentioning a feed id.
func mentionNick(who string) string {
	if who == "xuu2" {
		return "xuu"
	}
	return who
}

type twtSpec struct {
	who  string
	ago  time.Duration
	text string // may reference {{h:name}} (hash of named twt) and {{m:nick}} (mention)
	name string
	tz   int // offset hours
}

// New builds the fixture feeds for base (no trailing slash).
func New(base, meURL string, now time.Time) *Server {
	s := &Server{Base: base, MeURL: meURL, Now: now, files: map[string][]byte{}, hits: map[string]string{}}
	s.build()
	return s
}

// NewVirtual builds fixtures where every feed has its own host name
// (prologic.example, movq.example, a pod.example for the second xuu).
func NewVirtual(meURL string, now time.Time) *Server {
	s := &Server{MeURL: meURL, Now: now, virtual: true, files: map[string][]byte{}, hits: map[string]string{}}
	s.build()
	return s
}

// URL returns the feed URL of a fixture feed id.
func (s *Server) URL(who string) string { return s.url(who) }

func (s *Server) url(who string) string {
	switch {
	case who == "me":
		return s.MeURL
	case s.virtual && who == "xuu2":
		return "http://pod.example/user/xuu/twtxt.txt"
	case s.virtual:
		return "http://" + who + ".example/twtxt.txt"
	}
	return s.Base + "/" + who + "/twtxt.txt"
}

func (s *Server) mediaURL() string {
	if s.virtual {
		return "http://media.example/sunset.png"
	}
	return s.Base + "/media/sunset.png"
}

func (s *Server) movedURL() string {
	if s.virtual {
		return "http://moved.example/twtxt.txt"
	}
	return s.Base + "/moved/twtxt.txt"
}

func (s *Server) build() {
	h := time.Hour
	m := time.Minute
	d := 24 * h
	specs := []twtSpec{
		{who: "prologic", ago: 3 * h, name: "root", text: "Anyone tried the new **Twt Hash v2** epoch yet? Works great here. 12 characters feel so much roomier than 7 😅"},
		{who: "movq", ago: 2*h + 50*m, name: "r1", text: "(#{{h:root}}) {{m:prologic}} Yes! jenny already supports it, see https://movq.de/git/jenny/commit/hashv2-cutoff-date-agreed-upon-2026"},
		{who: "lyse", ago: 2*h + 30*m, name: "r2", tz: 1, text: "(#{{h:r1}}) {{m:movq}} Which version? I'm still on the one from the summer."},
		{who: "movq", ago: 2*h + 10*m, name: "r3", text: "(#{{h:r2}}) {{m:lyse}} Latest master. The cutoff is `2026-07-01T00:00:00Z`, everything before keeps the old 7 char hashes."},
		{who: "lyse", ago: 2 * h, name: "r4", tz: 1, text: "(#{{h:r3}}) {{m:movq}} Ah, that explains why my old threads still work. Thanks!"},
		{who: "xuu", ago: 1*h + 55*m, name: "r5", text: "(#{{h:r4}}) {{m:lyse}} Same here, no breakage at all."},
		{who: "prologic", ago: 1*h + 50*m, name: "r6", text: "(#{{h:r5}}) {{m:xuu}} \U0001F389 that was the whole point of the epoch."},
		{who: "lyse", ago: 1*h + 45*m, name: "r7", tz: 1, text: "(#{{h:r6}}) {{m:prologic}} Deep threads are fun to render in a TUI."},
		{who: "me", ago: 1*h + 40*m, name: "mine1", text: "(#{{h:root}}) {{m:prologic}} Switching twtxter over today. Nice work everyone!"},
		{who: "bender", ago: 1*h + 20*m, name: "r8", text: "(#{{h:mine1}}) {{m:me}} Bite my shiny metal hash."},
		{who: "xuu", ago: 1 * h, name: "md", text: "Some _markdown_ for the TUI folks:\u2028\u2028- **bold** and *italic*\u2028- `inline code` and ~~strike~~\u2028- a [link](https://twtxt.dev/exts/twt-hash-v2.html)\u2028\u2028> quoting someone wise\u2028> across two lines\u2028\u2028```go\u2028fmt.Println(\"hello, twtxt\")\u2028```"},
		{who: "lyse", ago: 45 * m, tz: 1, name: "img", text: "Look at this sunset I shot yesterday ![Sunset over the lake](" + s.mediaURL() + " \"Sunset\") #photography"},
		{who: "xuu2", ago: 1*h + 30*m, name: "x2", text: "(#{{h:root}}) {{m:prologic}} I'm the other xuu 👋 different pod, same nick."},
		{who: "movq", ago: 25 * m, name: "x2r", text: "(#{{h:x2}}) {{m:xuu2}} Ha, two of you! Good thing clients show domains."},
		{who: "prologic", ago: 30 * m, name: "mention", text: "{{m:me}} have you seen the new archive feeds support? Rotating at 1000 twts is lovely. #twtxt"},
		{who: "movq", ago: 20 * m, name: "multi", text: "A multiline twt:\u2028line two\u2028line three, with a very long URL https://example.com/a/very/long/path/that/keeps/going/and/going/until/it/has/to/wrap/somewhere.html"},
		{who: "newsbot", ago: 15 * m, name: "bot", text: "[Go 1.27.5 released](https://go.dev/doc/devel/release) — security fixes for net/http"},
		{who: "bender", ago: 10 * m, name: "missing", text: "(#zzzzzzzzzzzz) {{m:stranger}} replying to something you can't see"},
		{who: "xuu", ago: 5 * m, name: "ping", text: "Morning all ☕ — who's up for a #twtxt meetup?"},
		{who: "me", ago: 2 * d, name: "old", text: "Hello twtxt! My first twt from twtxter."},
		{who: "stranger", ago: 9 * m, name: "s1", text: "(#{{h:mine1}}) {{m:me}} Welcome aboard from a feed you don't follow!"},
	}
	byName := map[string]string{}
	lines := map[string][]string{}
	for _, sp := range specs {
		text := sp.text
		for strings.Contains(text, "{{h:") {
			i := strings.Index(text, "{{h:")
			j := strings.Index(text[i:], "}}") + i
			text = text[:i] + byName[text[i+4:j]] + text[j+2:]
		}
		for strings.Contains(text, "{{m:") {
			i := strings.Index(text, "{{m:")
			j := strings.Index(text[i:], "}}") + i
			who := text[i+4 : j]
			text = text[:i] + "@<" + mentionNick(who) + " " + s.url(who) + ">" + text[j+2:]
		}
		loc := time.UTC
		if sp.tz != 0 {
			loc = time.FixedZone("", sp.tz*3600)
		}
		ts := s.Now.Add(-sp.ago).In(loc).Truncate(time.Second)
		hash, _ := twtxt.Hash(s.url(sp.who), ts, text)
		byName[sp.name] = hash
		if sp.who == "me" {
			continue
		}
		lines[sp.who] = append(lines[sp.who], twtxt.FormatTwtLine(ts, text))
	}
	// Older history so feeds look lived-in.
	for i, who := range []string{"prologic", "movq", "lyse", "xuu"} {
		for k := 0; k < 12; k++ {
			ts := s.Now.Add(-time.Duration(30+k*17+i*5) * h).UTC().Truncate(time.Second)
			lines[who] = append(lines[who], twtxt.FormatTwtLine(ts, fmt.Sprintf("Older twt number %d from %s, just to fill the timeline. #history", k+1, who)))
		}
	}
	meta := map[string]string{
		"prologic": "# nick = prologic\n# url = {{u}}\n# avatar = avatar.png\n# description = Creator of yarn.social. Coffee, code and kids.\n# link = Blog https://prologic.blog\n# link = Yarn https://yarn.social\n# follow = movq {{u:movq}}\n# follow = lyse {{u:lyse}}\n# follow = eaplme https://eaplmx.example/twtxt.txt\n# follow = zed https://zed.example/twtxt.txt\n# following = 4\n# refresh = 600\n",
		"movq":     "# nick = movq\n# url = {{u}}\n# avatar = avatar.png#2026\n# description = jenny developer.\n# follow = prologic {{u:prologic}}\n# follow = zed https://zed.example/twtxt.txt\n",
		"lyse":     "# nick = lyse\n# url = {{u}}\n# avatar = avatar.png\n# description = Photographer and tt maintainer.\n# follow = zed https://zed.example/twtxt.txt\n# follow = eaplmx https://eaplmx.example/twtxt.txt\n",
		"xuu":      "# nick = xuu\n# url = {{u}}\n# description = Salty.im and other fun things.\n",
		"bender":   "# nick = bender_rodriguez\n# url = {{u}}\n# avatar = avatar.png\n",
		"newsbot":  "# nick = newsbot\n# url = {{u}}\n# type = rss\n# description = Go release news, bridged from RSS.\n",
		"stranger": "# nick = stranger\n# url = {{u}}\n# avatar = avatar.png\n",
		"xuu2":     "# nick = xuu\n# url = {{u}}\n# avatar = avatar.png\n# description = A different xuu, on a multi-user pod.\n",
	}
	for who, ls := range lines {
		head := strings.ReplaceAll(meta[who], "{{u}}", s.url(who))
		for _, id := range []string{"prologic", "movq", "lyse"} {
			head = strings.ReplaceAll(head, "{{u:"+id+"}}", s.url(id))
		}
		if who == "prologic" {
			head += "# prev = abcdefg twtxt-archive-1.txt\n"
		}
		s.files[s.url(who)] = []byte(head + "\n" + strings.Join(ls, "\n") + "\n")
	}
	// prologic's archive.
	var arch []string
	for k := 0; k < 5; k++ {
		ts := s.Now.AddDate(0, -6, -k).UTC().Truncate(time.Second)
		arch = append(arch, twtxt.FormatTwtLine(ts, fmt.Sprintf("Archived twt %d from long ago.", k+1)))
	}
	s.files[twtxt.ResolveURL(s.url("prologic"), "twtxt-archive-1.txt")] = []byte("# nick = prologic\n# url = " + s.url("prologic") + "\n\n" + strings.Join(arch, "\n") + "\n")
	// A feed that moved permanently, and its new home.
	s.files[s.movedURL()] = []byte("# nick = mover\n2026-01-01T00:00:00Z\tI moved here!\n")
	// Avatars.
	for i, who := range []string{"prologic", "movq", "lyse", "bender", "stranger", "xuu2"} {
		s.files[twtxt.ResolveURL(s.url(who), "avatar.png")] = avatarPNG(i)
	}
	s.files[s.mediaURL()] = sunsetPNG()
}

// Handler serves the fixtures.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := "http://" + r.Host + r.URL.Path
		s.mu.Lock()
		s.hits[r.URL.Path] = r.UserAgent()
		b, ok := s.files[key]
		s.mu.Unlock()
		switch key {
		case s.url("mover"):
			http.Redirect(w, r, s.movedURL(), http.StatusMovedPermanently)
			return
		case s.url("ghost"):
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".png") {
			w.Header().Set("Content-Type", "image/png")
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		w.Write(b)
	})
}

// AddTwt appends a twt to the feed of a fixture feed id, as if its author
// had just posted it.
func (s *Server) AddTwt(who string, at time.Time, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := s.url(who)
	s.files[key] = append(s.files[key], twtxt.FormatTwtLine(at.UTC().Truncate(time.Second), text)+"\n"...)
}

// UserAgent returns the last User-Agent that requested path.
func (s *Server) UserAgent(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

// OwnFeed returns a starting local feed for the fixture user, following the
// fixture feeds and holding the user's own twts.
func (s *Server) OwnFeed(nick string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# twtxt feed of %s\n# nick = %s\n# url = %s\n# description = Trying out twtxter\n", nick, nick, s.MeURL)
	for _, f := range Follows {
		fmt.Fprintf(&b, "# follow = %s %s\n", f[0], s.url(f[1]))
	}
	b.WriteString("\n")
	// The user's own twts must match the hashes referenced by the fixtures.
	for _, sp := range []struct {
		ago  time.Duration
		text string
	}{
		{48 * time.Hour, "Hello twtxt! My first twt from twtxter."},
		{100 * time.Minute, "(#ROOT) @<prologic " + s.url("prologic") + "> Switching twtxter over today. Nice work everyone!"},
	} {
		text := sp.text
		if strings.Contains(text, "#ROOT") {
			text = strings.Replace(text, "ROOT", s.rootHash(), 1)
		}
		ts := s.Now.Add(-sp.ago).UTC().Truncate(time.Second)
		b.WriteString(twtxt.FormatTwtLine(ts, text) + "\n")
	}
	return []byte(b.String())
}

func (s *Server) rootHash() string {
	text := "Anyone tried the new **Twt Hash v2** epoch yet? Works great here. 12 characters feel so much roomier than 7 😅"
	ts := s.Now.Add(-3 * time.Hour).UTC().Truncate(time.Second)
	h, _ := twtxt.Hash(s.url("prologic"), ts, text)
	return h
}

func avatarPNG(seed int) []byte {
	const n = 96
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	palettes := [][2]color.RGBA{
		{{0xF0, 0xA0, 0x4B, 255}, {0x7A, 0x3E, 0x9D, 255}},
		{{0x4B, 0xA3, 0xF0, 255}, {0x1F, 0x3A, 0x60, 255}},
		{{0x8C, 0xC0, 0x84, 255}, {0x2E, 0x5E, 0x3A, 255}},
		{{0xE5, 0x60, 0x4F, 255}, {0x5A, 0x1E, 0x1E, 255}},
		{{0xCD, 0xB8, 0xEC, 255}, {0x3B, 0x2F, 0x60, 255}},
	}
	p := palettes[seed%len(palettes)]
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			t := float64(x+y) / float64(2*n)
			c := lerp(p[0], p[1], t)
			// a face-ish circle
			dx, dy := float64(x-n/2), float64(y-n/2+6)
			if math.Hypot(dx, dy) < float64(n)/4 {
				c = lerp(c, color.RGBA{255, 255, 255, 255}, 0.55)
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

func sunsetPNG() []byte {
	const w, h = 320, 180
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	sky1, sky2 := color.RGBA{0x2B, 0x1B, 0x4E, 255}, color.RGBA{0xF6, 0x8B, 0x4B, 255}
	water := color.RGBA{0x1D, 0x2B, 0x45, 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var c color.RGBA
			if y < h*6/10 {
				c = lerp(sky1, sky2, float64(y)/float64(h*6/10))
				if math.Hypot(float64(x-w/2), float64(y-h*6/10)) < 34 {
					c = color.RGBA{0xFF, 0xD2, 0x7A, 255}
				}
			} else {
				c = lerp(sky2, water, float64(y-h*6/10)/float64(h*4/10))
				if (x+y*3)%17 == 0 && abs(x-w/2) < 60 {
					c = lerp(c, color.RGBA{0xFF, 0xD2, 0x7A, 255}, 0.6)
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

func lerp(a, b color.RGBA, t float64) color.RGBA {
	f := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t) }
	return color.RGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 255}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
