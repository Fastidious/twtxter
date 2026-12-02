// Package fetchtest runs Gemini and Gopher servers for tests, like
// net/http/httptest does for HTTP.
package fetchtest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// GeminiHandler answers one Gemini request for path with a status, meta and
// body (sent only for 2x statuses).
type GeminiHandler func(path string) (status int, meta, body string)

// Gemini is a Gemini server on a loopback port, with a self-signed
// certificate that tests can replace.
type Gemini struct {
	URL string // gemini://127.0.0.1:port

	mu      sync.Mutex
	cert    tls.Certificate
	handler GeminiHandler
	ln      net.Listener
}

// NewGemini starts a Gemini server; it stops when the test ends.
func NewGemini(t testing.TB, h GeminiHandler) *Gemini {
	t.Helper()
	g := &Gemini{handler: h}
	g.SetCert(t, time.Now().Add(365*24*time.Hour))
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			g.mu.Lock()
			defer g.mu.Unlock()
			c := g.cert
			return &c, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	g.ln = ln
	g.URL = "gemini://" + ln.Addr().String()
	t.Cleanup(func() { ln.Close() })
	go g.serve()
	return g
}

// SetCert switches to a new self-signed certificate (a new key) that
// expires at notAfter.
func (g *Gemini) SetCert(t testing.TB, notAfter time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-48 * time.Hour),
		NotAfter:     notAfter,
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	g.cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	g.mu.Unlock()
}

// SetHandler replaces the handler.
func (g *Gemini) SetHandler(h GeminiHandler) {
	g.mu.Lock()
	g.handler = h
	g.mu.Unlock()
}

func (g *Gemini) serve() {
	for {
		c, err := g.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(10 * time.Second))
			line, err := bufio.NewReader(io.LimitReader(c, 1026)).ReadString('\n')
			if err != nil {
				return
			}
			u, err := url.Parse(strings.TrimRight(line, "\r\n"))
			if err != nil || u.Scheme != "gemini" {
				io.WriteString(c, "59 bad request\r\n")
				return
			}
			g.mu.Lock()
			h := g.handler
			g.mu.Unlock()
			status, meta, body := h(u.Path)
			io.WriteString(c, strconv.Itoa(status)+" "+meta+"\r\n")
			if status/10 == 2 {
				io.WriteString(c, body)
			}
		}()
	}
}

// Gopher is a Gopher server on a loopback port.
type Gopher struct {
	URL string // gopher://127.0.0.1:port

	mu      sync.Mutex
	handler func(selector string) string
	ln      net.Listener
}

// NewGopher starts a Gopher server answering each selector with h's reply
// verbatim; it stops when the test ends.
func NewGopher(t testing.TB, h func(selector string) string) *Gopher {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := &Gopher{URL: "gopher://" + ln.Addr().String(), handler: h, ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				line, err := bufio.NewReader(io.LimitReader(c, 4096)).ReadString('\n')
				if err != nil {
					return
				}
				g.mu.Lock()
				h := g.handler
				g.mu.Unlock()
				io.WriteString(c, h(strings.TrimRight(line, "\r\n")))
			}()
		}
	}()
	return g
}
