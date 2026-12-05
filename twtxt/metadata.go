package twtxt

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Field is one metadata key/value pair. Key is lower-cased, since field names
// are case-insensitive; Value is kept verbatim (minus surrounding blanks).
type Field struct {
	Key   string
	Value string
}

// Metadata holds a feed's metadata fields in file order. Repeated keys are
// legal and keep their order (e.g. several "url" or "follow" fields).
type Metadata struct {
	Fields []Field
}

// Follow is a "# follow = nick url" entry.
type Follow struct {
	Nick string
	URL  string
}

// Link is a "# link = text url" entry.
type Link struct {
	Text string
	URL  string
}

// Prev is the Archive Feeds "# prev = hash file" pointer.
type Prev struct {
	Hash string // hash of the last twt in the older feed (a hint; may be empty)
	File string // file name relative to the base directory of the feed URL
}

// ParseMetadataLine parses a comment line (starting with '#') as a metadata
// field per https://twtxt.dev/exts/metadata.html. ok is false for ordinary
// comments.
func ParseMetadataLine(line string) (f Field, ok bool) {
	if !strings.HasPrefix(line, "#") {
		return f, false
	}
	rest := strings.TrimLeft(line[1:], " \t")
	i := 0
	for i < len(rest) && isKeyChar(rest[i]) {
		i++
	}
	if i == 0 {
		return f, false
	}
	key := rest[:i]
	rest = strings.TrimLeft(rest[i:], " \t")
	if !strings.HasPrefix(rest, "=") {
		return f, false
	}
	val := strings.TrimSpace(rest[1:])
	if val == "" {
		return f, false
	}
	return Field{Key: strings.ToLower(key), Value: val}, true
}

// FormatMetadataLine renders a metadata field in twtxter's canonical style.
func FormatMetadataLine(key, value string) string {
	return "# " + key + " = " + value
}

func isKeyChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

// Add appends a field.
func (m *Metadata) Add(key, value string) {
	m.Fields = append(m.Fields, Field{Key: strings.ToLower(key), Value: value})
}

// Get returns the first value for key, or "".
func (m Metadata) Get(key string) string {
	key = strings.ToLower(key)
	for _, f := range m.Fields {
		if f.Key == key {
			return f.Value
		}
	}
	return ""
}

// All returns every value for key, in order.
func (m Metadata) All(key string) []string {
	key = strings.ToLower(key)
	var out []string
	for _, f := range m.Fields {
		if f.Key == key {
			out = append(out, f.Value)
		}
	}
	return out
}

// URLs returns the feed's "url" fields. The first one is used for hashing.
func (m Metadata) URLs() []string { return m.All("url") }

// Nick returns the feed's suggested nick.
func (m Metadata) Nick() string { return m.Get("nick") }

// Description returns the feed's description.
func (m Metadata) Description() string { return m.Get("description") }

// Type returns the feed type: "rss", "bot" or "" for a human-managed feed.
func (m Metadata) Type() string { return strings.ToLower(m.Get("type")) }

// Avatar returns the avatar URL resolved against base (the feed's URL).
// Relative URLs are allowed by the spec; a "#fragment" used for cache busting
// is kept so that it changes the cache key.
func (m Metadata) Avatar(base string) string {
	a := m.Get("avatar")
	if a == "" {
		return ""
	}
	return ResolveURL(base, a)
}

// Follows returns the "follow" fields. Entries are "nick url"; tolerate
// "url nick" and a bare "url" as seen in the wild.
func (m Metadata) Follows() []Follow {
	var out []Follow
	for _, v := range m.All("follow") {
		if f, ok := ParseFollow(v); ok {
			out = append(out, f)
		}
	}
	return out
}

// ParseFollow parses the value of a "follow" field.
func ParseFollow(v string) (Follow, bool) {
	parts := strings.Fields(v)
	switch len(parts) {
	case 0:
		return Follow{}, false
	case 1:
		if looksLikeURL(parts[0]) {
			return Follow{URL: parts[0]}, true
		}
		return Follow{}, false
	}
	if looksLikeURL(parts[0]) && !looksLikeURL(parts[1]) {
		return Follow{Nick: parts[1], URL: parts[0]}, true
	}
	// The URL is the last token; the nick is everything before it.
	u := parts[len(parts)-1]
	if !looksLikeURL(u) {
		return Follow{}, false
	}
	return Follow{Nick: strings.Join(parts[:len(parts)-1], " "), URL: u}, true
}

// Following returns the "following" count, if present and valid.
func (m Metadata) Following() (int, bool) {
	v := m.Get("following")
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// Links returns the "link" fields. The URL is the last whitespace-separated
// token; the text before it may contain spaces.
func (m Metadata) Links() []Link {
	var out []Link
	for _, v := range m.All("link") {
		parts := strings.Fields(v)
		if len(parts) == 0 {
			continue
		}
		u := parts[len(parts)-1]
		text := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), u))
		if text == "" {
			text = u
		}
		out = append(out, Link{Text: text, URL: u})
	}
	return out
}

// Prev returns the Archive Feeds pointer of this feed, if any.
func (m Metadata) Prev() (Prev, bool) {
	v := m.Get("prev")
	parts := strings.Fields(v)
	switch len(parts) {
	case 0:
		return Prev{}, false
	case 1:
		return Prev{File: parts[0]}, true
	default:
		return Prev{Hash: parts[0], File: parts[1]}, true
	}
}

// Refresh returns the fetch-interval hint in seconds, if present and valid.
func (m Metadata) Refresh() (time.Duration, bool) {
	n, err := strconv.Atoi(m.Get("refresh"))
	if err != nil || n <= 0 {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// ResolveURL resolves ref against base. On parse errors ref is returned.
func ResolveURL(base, ref string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

func looksLikeURL(s string) bool {
	i := strings.Index(s, "://")
	if i <= 0 {
		return false
	}
	for _, c := range s[:i] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.') {
			return false
		}
	}
	return len(s) > i+3
}
