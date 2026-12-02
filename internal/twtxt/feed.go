package twtxt

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"time"
)

// Twt is a single status line of a feed.
type Twt struct {
	Line    int       // 1-based line number in the source file
	Created time.Time // parsed timestamp, original offset preserved
	TSRaw   string    // timestamp exactly as written
	Text    string    // raw text after the first TAB (U+2028 kept, not trimmed)
}

// LineError describes a line that could not be parsed as a twt.
type LineError struct {
	Line   int
	Reason string
	Text   string
}

// Feed is a parsed twtxt file.
type Feed struct {
	Meta     Metadata
	Twts     []Twt
	Comments []string // non-metadata comment lines (without the leading '#')
	Errors   []LineError
}

// MaxLineLength bounds a single line; longer lines are reported and skipped.
const MaxLineLength = 1 << 20

// Parse reads a twtxt feed. It never fails on malformed content: invalid
// lines are reported in Feed.Errors and skipped. Only read errors are
// returned.
func Parse(r io.Reader) (*Feed, error) {
	f := &Feed{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), MaxLineLength)
	sc.Split(scanLF)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSuffix(sc.Text(), "\r")
		if n == 1 {
			line = strings.TrimPrefix(line, "\uFEFF") // tolerate a UTF-8 BOM
		}
		f.parseLine(n, line)
	}
	if err := sc.Err(); err != nil {
		if err == bufio.ErrTooLong {
			f.Errors = append(f.Errors, LineError{Line: n + 1, Reason: "line too long"})
			return f, nil
		}
		return f, err
	}
	return f, nil
}

// ParseBytes is a convenience wrapper around Parse.
func ParseBytes(b []byte) *Feed {
	f, _ := Parse(bytes.NewReader(b))
	return f
}

func (f *Feed) parseLine(n int, line string) {
	if line == "" || strings.TrimSpace(line) == "" {
		return
	}
	if line[0] == '#' {
		if fld, ok := ParseMetadataLine(line); ok {
			f.Meta.Fields = append(f.Meta.Fields, fld)
		} else {
			f.Comments = append(f.Comments, line[1:])
		}
		return
	}
	twt, err := ParseTwtLine(line)
	if err != "" {
		f.Errors = append(f.Errors, LineError{Line: n, Reason: err, Text: line})
		return
	}
	twt.Line = n
	f.Twts = append(f.Twts, twt)
}

// ParseTwtLine parses "timestamp<TAB>text". It returns a non-empty reason
// when the line is not a valid twt.
func ParseTwtLine(line string) (Twt, string) {
	tab := strings.IndexByte(line, '\t')
	if tab < 0 {
		return Twt{}, "missing TAB separator"
	}
	ts := strings.TrimSpace(line[:tab])
	created, err := ParseTimestamp(ts)
	if err != nil {
		return Twt{}, "invalid timestamp"
	}
	text := line[tab+1:]
	if strings.TrimSpace(text) == "" {
		return Twt{}, "empty twt"
	}
	return Twt{Created: created, TSRaw: ts, Text: text}, ""
}

// HashURL returns the URL used as Twt Hash input for this feed: its first
// "url" metadata field, or fetchURL when it has none.
func (f *Feed) HashURL(fetchURL string) string {
	if urls := f.Meta.URLs(); len(urls) > 0 {
		return urls[0]
	}
	return fetchURL
}

// scanLF splits on '\n' only. bufio.ScanLines would also work, but being
// explicit documents that U+2028 is NOT a line break at the file level.
func scanLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}
