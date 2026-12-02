package twtxt

import (
	"bytes"
	"strings"
	"time"
	"unicode"
)

// FeedFile is an editable, line-preserving representation of a twtxt file.
// Every edit keeps unrelated lines (comments, unknown metadata, blank lines,
// ordering) byte-for-byte intact, which is what you want for your own feed.
type FeedFile struct {
	Lines []string
}

// LoadFeedFile splits b into lines (LF; a trailing CR is dropped).
func LoadFeedFile(b []byte) *FeedFile {
	b = bytes.TrimPrefix(b, []byte("\uFEFF"))
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	f := &FeedFile{}
	if s != "" {
		f.Lines = strings.Split(s, "\n")
	}
	return f
}

// Bytes renders the file with LF line endings and a final newline.
func (f *FeedFile) Bytes() []byte {
	if len(f.Lines) == 0 {
		return nil
	}
	return []byte(strings.Join(f.Lines, "\n") + "\n")
}

// Parse parses the current contents.
func (f *FeedFile) Parse() *Feed { return ParseBytes(f.Bytes()) }

// Clone returns a deep copy.
func (f *FeedFile) Clone() *FeedFile {
	return &FeedFile{Lines: append([]string(nil), f.Lines...)}
}

// SanitizeText converts user input into a valid single-line twt text:
// newlines become U+2028, other control characters are removed and tabs
// become spaces. Surrounding whitespace is trimmed.
func SanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteRune(LineSeparator)
		case r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimFunc(b.String(), func(r rune) bool { return unicode.IsSpace(r) || r == LineSeparator })
}

// FormatTwtLine renders a twt line.
func FormatTwtLine(created time.Time, text string) string {
	return FormatTimestamp(created) + "\t" + text
}

// AppendTwt appends a twt at the end of the file (as the Archive Feeds
// extension requires for the main feed) and returns it.
func (f *FeedFile) AppendTwt(created time.Time, text string) Twt {
	created = created.Truncate(time.Second)
	line := FormatTwtLine(created, text)
	if n := len(f.Lines); n > 0 && f.Lines[n-1] == "" {
		f.Lines[n-1] = line
	} else {
		if n > 0 && !f.hasTwts() && strings.HasPrefix(f.Lines[n-1], "#") {
			f.Lines = append(f.Lines, "") // separate metadata from twts
		}
		f.Lines = append(f.Lines, line)
	}
	return Twt{Line: len(f.Lines), Created: created, TSRaw: FormatTimestamp(created), Text: text}
}

func (f *FeedFile) hasTwts() bool {
	for _, l := range f.Lines {
		if _, err := ParseTwtLine(l); err == "" {
			return true
		}
	}
	return false
}

// TwtAt returns the twt on line index i (0-based), if it is one.
func (f *FeedFile) TwtAt(i int) (Twt, bool) {
	if i < 0 || i >= len(f.Lines) {
		return Twt{}, false
	}
	t, err := ParseTwtLine(f.Lines[i])
	if err != "" {
		return Twt{}, false
	}
	t.Line = i + 1
	return t, true
}

// FindTwt locates a twt by hash and returns its 0-based line index.
func (f *FeedFile) FindTwt(hashURL, hash string) (int, Twt, bool) {
	for i := range f.Lines {
		t, ok := f.TwtAt(i)
		if !ok {
			continue
		}
		if h, _ := Hash(hashURL, t.Created, t.Text); h == hash {
			return i, t, true
		}
	}
	return -1, Twt{}, false
}

// ReplaceTwt rewrites the twt on line index i, keeping its timestamp exactly
// as written when keepTS is true.
func (f *FeedFile) ReplaceTwt(i int, text string, keepTS bool, now time.Time) (Twt, bool) {
	t, ok := f.TwtAt(i)
	if !ok {
		return Twt{}, false
	}
	ts := t.TSRaw
	created := t.Created
	if !keepTS {
		created = now.Truncate(time.Second)
		ts = FormatTimestamp(created)
	}
	f.Lines[i] = ts + "\t" + text
	return Twt{Line: i + 1, Created: created, TSRaw: ts, Text: text}, true
}

// DeleteLine removes line index i.
func (f *FeedFile) DeleteLine(i int) {
	if i < 0 || i >= len(f.Lines) {
		return
	}
	f.Lines = append(f.Lines[:i], f.Lines[i+1:]...)
}

// headerEnd returns the index of the first twt line (or len(Lines)).
func (f *FeedFile) headerEnd() int {
	for i := range f.Lines {
		if _, ok := f.TwtAt(i); ok {
			return i
		}
	}
	return len(f.Lines)
}

// fieldLines returns the line indexes holding metadata key.
func (f *FeedFile) fieldLines(key string) []int {
	key = strings.ToLower(key)
	var out []int
	for i, l := range f.Lines {
		if fld, ok := ParseMetadataLine(l); ok && fld.Key == key {
			out = append(out, i)
		}
	}
	return out
}

// insertionPoint picks where a new field for key goes: after the last field
// with the same key, else after the last metadata line of the header, else
// at the top.
func (f *FeedFile) insertionPoint(key string) int {
	if idx := f.fieldLines(key); len(idx) > 0 {
		return idx[len(idx)-1] + 1
	}
	end := f.headerEnd()
	last := -1
	for i := 0; i < end; i++ {
		if _, ok := ParseMetadataLine(f.Lines[i]); ok {
			last = i
		}
	}
	if last >= 0 {
		return last + 1
	}
	// After leading plain comments, so a banner comment stays on top.
	i := 0
	for i < end && strings.HasPrefix(f.Lines[i], "#") {
		i++
	}
	return i
}

func (f *FeedFile) insertAt(i int, lines ...string) {
	f.Lines = append(f.Lines[:i], append(lines, f.Lines[i:]...)...)
	// Keep a blank line between metadata and the first twt.
	after := i + len(lines)
	if after < len(f.Lines) {
		if _, ok := f.TwtAt(after); ok {
			f.Lines = append(f.Lines[:after], append([]string{""}, f.Lines[after:]...)...)
		}
	}
}

// AddField appends a metadata field next to fields with the same key.
func (f *FeedFile) AddField(key, value string) {
	f.insertAt(f.insertionPoint(key), FormatMetadataLine(key, value))
}

// SetField replaces all values of key with values, in place of the first
// existing occurrence. Empty values removes the field entirely.
func (f *FeedFile) SetField(key string, values ...string) {
	idx := f.fieldLines(key)
	var nonEmpty []string
	for _, v := range values {
		if v = strings.TrimSpace(strings.ReplaceAll(v, "\n", "\u2028")); v != "" {
			nonEmpty = append(nonEmpty, v)
		}
	}
	lines := make([]string, len(nonEmpty))
	for i, v := range nonEmpty {
		lines[i] = FormatMetadataLine(key, v)
	}
	if len(idx) == 0 {
		if len(lines) > 0 {
			f.insertAt(f.insertionPoint(key), lines...)
		}
		return
	}
	at := idx[0]
	for j := len(idx) - 1; j >= 0; j-- {
		f.DeleteLine(idx[j])
	}
	f.Lines = append(f.Lines[:at], append(lines, f.Lines[at:]...)...)
}

// RemoveFields deletes fields of key whose value satisfies match, returning
// how many were removed.
func (f *FeedFile) RemoveFields(key string, match func(value string) bool) int {
	idx := f.fieldLines(key)
	n := 0
	for j := len(idx) - 1; j >= 0; j-- {
		fld, _ := ParseMetadataLine(f.Lines[idx[j]])
		if match(fld.Value) {
			f.DeleteLine(idx[j])
			n++
		}
	}
	return n
}

// Follows returns the follow list stored in this file.
func (f *FeedFile) Follows() []Follow {
	return f.Parse().Meta.Follows()
}

// AddFollow adds "# follow = nick url". It returns false if url is already
// followed.
func (f *FeedFile) AddFollow(nick, url string) bool {
	for _, fl := range f.Follows() {
		if SameFeedURL(fl.URL, url) {
			return false
		}
	}
	f.AddField("follow", strings.TrimSpace(nick+" "+url))
	f.syncFollowingCount()
	return true
}

// RemoveFollow removes the follow entry for url.
func (f *FeedFile) RemoveFollow(url string) bool {
	n := f.RemoveFields("follow", func(v string) bool {
		fl, ok := ParseFollow(v)
		return ok && SameFeedURL(fl.URL, url)
	})
	if n > 0 {
		f.syncFollowingCount()
	}
	return n > 0
}

// RenameFollow changes the local nick of a followed feed.
func (f *FeedFile) RenameFollow(url, nick string) bool {
	for _, i := range f.fieldLines("follow") {
		fld, _ := ParseMetadataLine(f.Lines[i])
		if fl, ok := ParseFollow(fld.Value); ok && SameFeedURL(fl.URL, url) {
			f.Lines[i] = FormatMetadataLine("follow", nick+" "+fl.URL)
			return true
		}
	}
	return false
}

// syncFollowingCount keeps an existing "following" field accurate.
func (f *FeedFile) syncFollowingCount() {
	if len(f.fieldLines("following")) == 0 {
		return
	}
	f.SetField("following", itoa(len(f.Follows())))
}

// SameFeedURL compares feed URLs ignoring scheme-insensitive trivia: case of
// scheme/host and a trailing slash.
func SameFeedURL(a, b string) bool {
	return NormalizeFeedURL(a) == NormalizeFeedURL(b)
}

// NormalizeFeedURL lower-cases the scheme and host and strips a trailing
// slash and fragment, for comparisons only.
func NormalizeFeedURL(u string) string {
	u = strings.TrimSpace(u)
	if i := strings.IndexByte(u, '#'); i >= 0 {
		u = u[:i]
	}
	if i := strings.Index(u, "://"); i > 0 {
		rest := u[i+3:]
		host, path := rest, ""
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			host, path = rest[:j], rest[j:]
		}
		u = strings.ToLower(u[:i]) + "://" + strings.ToLower(host) + path
	}
	return strings.TrimSuffix(u, "/")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
