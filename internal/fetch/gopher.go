package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"
)

// Gopher (RFC 1436, URLs per RFC 4266): a plain TCP connection per request,
// the request is the selector, and the response is the document until the
// server closes. There are no status codes, headers or redirects.

const gopherPort = "70"

func (f *Fetcher) fetchGopher(ctx context.Context, req Request, u *url.URL) (res Result) {
	itemType, selector := gopherSelector(u)
	if strings.ContainsAny(selector, "\r\n") {
		res.Err = fmt.Errorf("invalid Gopher selector in %q", req.URL)
		return res
	}
	port := u.Port()
	if port == "" {
		port = gopherPort
	}
	d := &net.Dialer{Timeout: f.timeout()}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		res.Err = err
		return res
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		stop()
		conn.Close()
	}()
	conn.SetDeadline(time.Now().Add(f.timeout()))
	if _, err := io.WriteString(conn, selector+"\r\n"); err != nil {
		res.Err = err
		return res
	}
	body, err := readBody(conn, f.limit(req))
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		res.Err = err
		return res
	}
	if msg, ok := gopherError(body); ok {
		res.Err = errors.New("Gopher error: " + msg)
		return res
	}
	if itemType == '0' || itemType == '1' {
		body = trimGopherTerminator(body)
	}
	unchanged(&res, req, body)
	return res
}

// gopherSelector splits a URL's path into the item type and the selector to
// send: gopher://host/0/twtxt.txt asks for "/twtxt.txt", a text file (0).
// An empty path is the server's root menu (1).
func gopherSelector(u *url.URL) (byte, string) {
	p := strings.TrimPrefix(u.Path, "/")
	if p == "" {
		return '1', ""
	}
	sel := p[1:]
	if u.RawQuery != "" || u.ForceQuery {
		sel += "?" + u.RawQuery // "?" is part of a selector, not a query
	}
	return p[0], sel
}

// trimGopherTerminator removes the "." line that ends text documents and
// menus on servers following RFC 1436 to the letter.
func trimGopherTerminator(b []byte) []byte {
	for _, end := range []string{"\r\n.\r\n", "\n.\r\n", "\n.\n", "\r\n.", "\n."} {
		if bytes.HasSuffix(b, []byte(end)) {
			return b[:len(b)-len(end)+strings.Index(end, ".")]
		}
	}
	if s := string(b); s == ".\r\n" || s == ".\n" || s == "." {
		return nil
	}
	return b
}

// gopherError recognises a server's error reply: a single menu line of
// type 3, "3<message>\t<selector>\t<host>\t<port>".
func gopherError(b []byte) (string, bool) {
	if len(b) == 0 || b[0] != '3' {
		return "", false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
	if len(fields) < 4 {
		return "", false
	}
	msg := printable(fields[0][1:])
	if msg == "" {
		msg = "not found"
	}
	return msg, true
}
