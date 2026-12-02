package fetch

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Gemini (gemini://geminiprotocol.net/docs/protocol-specification.gmi): one
// TLS connection per request, the request is the URL, the response is a
// "<status> <meta>" line and, on success, the body until the server closes.
//
// Gemini servers almost all use self-signed certificates, so they are
// trusted on first use, as SSH trusts host keys: the first certificate a
// host presents is pinned, and a different one is refused until the user
// accepts it. A new certificate is accepted without asking when the pinned
// one has expired (renewal is expected then) or when it is signed by a
// certificate authority the system trusts for that host name.

const (
	geminiPort         = "1965"
	geminiMaxRedirects = 5
)

// PinStore remembers the certificate trusted for each Gemini server.
// Servers are keyed "host:port"; fingerprints are SHA-256 digests of the
// certificate's public key, so a certificate renewed with the same key
// keeps its pin.
type PinStore interface {
	// Pin returns the fingerprint trusted for server and when that
	// certificate expires.
	Pin(server string) (fingerprint string, notAfter time.Time, ok bool)
	// TrustPin trusts fingerprint for server, replacing any earlier pin.
	TrustPin(server, fingerprint string, notAfter time.Time) error
	// ChangedPin records that server presented an untrusted certificate,
	// for the user to review.
	ChangedPin(server, fingerprint string, notAfter time.Time) error
}

// CertChangedError reports a Gemini server whose certificate differs from
// the one pinned on first use, before the pinned one expired.
type CertChangedError struct {
	Server      string // "host:port"
	Fingerprint string // what it presents now
	Pinned      string // what was trusted
	PinnedUntil time.Time
}

func (e *CertChangedError) Error() string {
	return "the certificate of " + ServerName(e.Server) + " changed since you first connected"
}

// PinKey is the PinStore key of a gemini:// URL's server, or "" for other
// URLs.
func PinKey(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "gemini" || u.Hostname() == "" {
		return ""
	}
	return pinKey(u)
}

func pinKey(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = geminiPort
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// ServerName shows a PinStore key for people: the host, with the port only
// when it isn't Gemini's default.
func ServerName(server string) string {
	if host, port, err := net.SplitHostPort(server); err == nil && port == geminiPort {
		return host
	}
	return server
}

// Fingerprint is the pin of a certificate: the SHA-256 of its public key,
// in hex.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

func (f *Fetcher) fetchGemini(ctx context.Context, req Request, u *url.URL) (res Result) {
	for hops := 0; ; hops++ {
		resp, err := f.geminiDo(ctx, u)
		if err != nil {
			res.Err = err
			return res
		}
		res.Status = resp.status
		switch resp.status / 10 {
		case 2:
			body, err := readBody(resp.body, f.limit(req))
			resp.close()
			if err != nil {
				res.Err = err
				return res
			}
			unchanged(&res, req, body)
			return res
		case 3:
			resp.close()
			next, err := u.Parse(resp.meta)
			if err != nil || next.Scheme != "gemini" || next.Host == "" {
				res.Err = fmt.Errorf("Gemini %d redirect to an unsupported URL %q", resp.status, printable(resp.meta))
				return res
			}
			if hops == geminiMaxRedirects {
				res.Err = errors.New("too many redirects")
				return res
			}
			// Only the first hop matters: is the URL we were asked for moved?
			if hops == 0 && resp.status == 31 {
				res.PermanentRedirect = next.String()
			}
			u = next
		default:
			resp.close()
			res.Err = geminiError(resp.status, resp.meta)
			return res
		}
	}
}

type geminiResponse struct {
	status int
	meta   string
	body   io.Reader
	close  func()
}

// geminiDo sends one request and reads the response header.
func (f *Fetcher) geminiDo(ctx context.Context, u *url.URL) (*geminiResponse, error) {
	target := *u
	target.User, target.Fragment, target.RawFragment = nil, "", ""
	if target.Path == "" {
		target.Path = "/"
	}
	line := target.String()
	if len(line) > 1024 {
		return nil, errors.New("Gemini URL too long")
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = geminiPort
	}
	d := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: f.timeout()},
		Config: &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
			// Checked below, against the pin or the system's CAs.
			InsecureSkipVerify: true,
		},
	}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	conn := c.(*tls.Conn)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	closeAll := func() {
		stop()
		conn.Close()
	}
	if err := f.checkCert(pinKey(u), host, conn.ConnectionState()); err != nil {
		closeAll()
		return nil, err
	}
	conn.SetDeadline(time.Now().Add(f.timeout()))
	if _, err := io.WriteString(conn, line+"\r\n"); err != nil {
		closeAll()
		return nil, err
	}
	br := bufio.NewReaderSize(conn, 2048)
	status, meta, err := readGeminiHeader(br)
	if err != nil {
		closeAll()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return &geminiResponse{status: status, meta: meta, body: br, close: closeAll}, nil
}

// readGeminiHeader parses "<status><space><meta><CR><LF>". Servers that end
// the line with a bare LF or send no meta are tolerated.
func readGeminiHeader(br *bufio.Reader) (int, string, error) {
	line, err := br.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return 0, "", errors.New("malformed Gemini response: header too long")
		}
		if errors.Is(err, io.EOF) {
			return 0, "", errors.New("malformed Gemini response: no header")
		}
		return 0, "", err
	}
	s := strings.TrimRight(string(line), "\r\n")
	if len(s) < 2 || s[0] < '1' || s[0] > '6' || s[1] < '0' || s[1] > '9' || (len(s) > 2 && s[2] != ' ') {
		return 0, "", fmt.Errorf("malformed Gemini response %q", printable(s))
	}
	status, _ := strconv.Atoi(s[:2])
	meta := ""
	if len(s) > 3 {
		meta = s[3:]
	}
	if len(meta) > 1024 {
		return 0, "", errors.New("malformed Gemini response: meta too long")
	}
	return status, meta, nil
}

var geminiStatusText = map[int]string{
	10: "input requested",
	11: "sensitive input requested",
	40: "temporary failure",
	41: "server unavailable",
	42: "CGI error",
	43: "proxy error",
	44: "slow down",
	50: "permanent failure",
	51: "not found",
	52: "gone",
	53: "proxy request refused",
	59: "bad request",
	60: "client certificate required",
	61: "client certificate not authorised",
	62: "client certificate not valid",
}

func geminiError(status int, meta string) error {
	text, ok := geminiStatusText[status]
	if !ok {
		text = geminiStatusText[status/10*10]
	}
	if text == "" {
		text = "failure"
	}
	if m := printable(meta); m != "" && !strings.EqualFold(m, text) {
		text += ": " + m
	}
	return fmt.Errorf("Gemini %d %s", status, text)
}

// checkCert applies trust on first use to the certificate the server at
// key ("host:port") presented.
func (f *Fetcher) checkCert(key, host string, cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		return errors.New("the Gemini server sent no certificate")
	}
	leaf := cs.PeerCertificates[0]
	fp := Fingerprint(leaf)
	pins := f.Pins
	if pins == nil {
		return nil
	}
	pinned, until, ok := pins.Pin(key)
	switch {
	case ok && pinned == fp:
		if !until.Equal(leaf.NotAfter) { // renewed with the same key
			_ = pins.TrustPin(key, fp, leaf.NotAfter)
		}
		return nil
	case !ok, time.Now().After(until), caSigned(cs, host):
		_ = pins.TrustPin(key, fp, leaf.NotAfter)
		return nil
	}
	_ = pins.ChangedPin(key, fp, leaf.NotAfter)
	return &CertChangedError{Server: key, Fingerprint: fp, Pinned: pinned, PinnedUntil: until}
}

// caSigned reports whether the server's chain verifies against the
// system's certificate authorities for host.
func caSigned(cs tls.ConnectionState, host string) bool {
	inter := x509.NewCertPool()
	for _, c := range cs.PeerCertificates[1:] {
		inter.AddCert(c)
	}
	_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{DNSName: host, Intermediates: inter})
	return err == nil
}

// MemoryPins is a PinStore that forgets everything when the process ends.
type MemoryPins struct {
	mu   sync.Mutex
	pins map[string]memoryPin
}

type memoryPin struct {
	fingerprint, pending string
	notAfter             time.Time
}

// NewMemoryPins returns an empty MemoryPins.
func NewMemoryPins() *MemoryPins { return &MemoryPins{pins: map[string]memoryPin{}} }

// Pin implements PinStore.
func (m *MemoryPins) Pin(server string) (string, time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pins[server]
	return p.fingerprint, p.notAfter, ok
}

// TrustPin implements PinStore.
func (m *MemoryPins) TrustPin(server, fingerprint string, notAfter time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pins[server] = memoryPin{fingerprint: fingerprint, notAfter: notAfter}
	return nil
}

// ChangedPin implements PinStore.
func (m *MemoryPins) ChangedPin(server, fingerprint string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pins[server]
	p.pending = fingerprint
	m.pins[server] = p
	return nil
}

// Pending returns the untrusted fingerprint server last presented.
func (m *MemoryPins) Pending(server string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pins[server].pending
}
