// Package twtxt implements the twtxt file format and the extensions published
// at https://twtxt.dev: Twt Hash (v1 and v2), Twt Subject, Multiline,
// Metadata, Multi-User User-Agent and Archive Feeds. It performs no I/O.
package twtxt

import (
	"errors"
	"strconv"
	"time"
)

// ErrTimestamp is returned for strings that are not RFC 3339 timestamps.
var ErrTimestamp = errors.New("twtxt: invalid timestamp")

// ParseTimestamp parses the timestamp of a twt.
//
// It accepts RFC 3339 date-times leniently, the way feeds in the wild are
// written: seconds may be omitted, fractional seconds may have any precision,
// the date/time separator may be 'T', 't' or a space, and the offset may be
// 'Z', '+HH:MM', '+HHMM', '+HH' or absent (which means UTC).
//
// The original offset is preserved, because the Twt Hash extension forbids
// converting timestamps to another zone before hashing. Offsets of +00:00 and
// -00:00 are returned in UTC so that they hash as "Z".
func ParseTimestamp(s string) (time.Time, error) {
	p := tsParser{s: s}
	year := p.digits(4)
	if !p.expect('-') {
		return time.Time{}, ErrTimestamp
	}
	month := p.digits(2)
	if !p.expect('-') {
		return time.Time{}, ErrTimestamp
	}
	day := p.digits(2)
	if p.err || p.i >= len(s) || (s[p.i] != 'T' && s[p.i] != 't' && s[p.i] != ' ') {
		return time.Time{}, ErrTimestamp
	}
	p.i++
	hour := p.digitsRange(1, 2)
	if !p.expect(':') {
		return time.Time{}, ErrTimestamp
	}
	minute := p.digits(2)
	sec, nsec := 0, 0
	if p.peek(':') {
		p.i++
		sec = p.digits(2)
		if p.peek('.') || p.peek(',') {
			p.i++
			start := p.i
			for p.i < len(s) && isDigit(s[p.i]) {
				p.i++
			}
			frac := s[start:p.i]
			if frac == "" {
				return time.Time{}, ErrTimestamp
			}
			if len(frac) > 9 {
				frac = frac[:9]
			}
			n, _ := strconv.Atoi(frac)
			for i := len(frac); i < 9; i++ {
				n *= 10
			}
			nsec = n
		}
	}
	if p.err {
		return time.Time{}, ErrTimestamp
	}

	loc := time.UTC
	if p.i < len(s) {
		switch c := s[p.i]; c {
		case 'Z', 'z':
			p.i++
		case '+', '-':
			p.i++
			oh := p.digits(2)
			om := 0
			if p.peek(':') {
				p.i++
				om = p.digits(2)
			} else if p.i < len(s) && isDigit(s[p.i]) {
				om = p.digits(2)
			}
			if p.err || oh > 23 || om > 59 {
				return time.Time{}, ErrTimestamp
			}
			off := oh*3600 + om*60
			if c == '-' {
				off = -off
			}
			if off != 0 {
				loc = time.FixedZone("", off)
			}
		default:
			return time.Time{}, ErrTimestamp
		}
	}
	if p.i != len(s) {
		return time.Time{}, ErrTimestamp
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || sec > 60 {
		return time.Time{}, ErrTimestamp
	}
	if sec == 60 { // leap second: clamp, as Go's time package cannot represent it
		sec = 59
	}
	t := time.Date(year, time.Month(month), day, hour, minute, sec, nsec, loc)
	if t.Day() != day { // e.g. February 30th
		return time.Time{}, ErrTimestamp
	}
	return t, nil
}

// FormatTimestamp renders t the way twtxter writes timestamps: RFC 3339 with
// second precision, keeping t's zone offset.
func FormatTimestamp(t time.Time) string {
	return t.Truncate(time.Second).Format(time.RFC3339)
}

// NormalizeTimestamp returns the canonical form of t used as Twt Hash input:
// seconds precision (fractions truncated, missing seconds as :00), the
// original offset preserved and a zero offset written as "Z".
func NormalizeTimestamp(t time.Time) string {
	return t.Format(time.RFC3339)
}

type tsParser struct {
	s   string
	i   int
	err bool
}

func (p *tsParser) digits(n int) int {
	return p.digitsRange(n, n)
}

func (p *tsParser) digitsRange(minN, maxN int) int {
	if p.err {
		return 0
	}
	v, n := 0, 0
	for p.i < len(p.s) && n < maxN && isDigit(p.s[p.i]) {
		v = v*10 + int(p.s[p.i]-'0')
		p.i++
		n++
	}
	if n < minN {
		p.err = true
	}
	return v
}

func (p *tsParser) expect(c byte) bool {
	if p.err || p.i >= len(p.s) || p.s[p.i] != c {
		p.err = true
		return false
	}
	p.i++
	return true
}

func (p *tsParser) peek(c byte) bool {
	return !p.err && p.i < len(p.s) && p.s[p.i] == c
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
