package app_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// echo answers each connection with what it receives, and then "bye".
func echo(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if _, err := io.Copy(c, c); err == nil {
					_, _ = io.WriteString(c, "bye")
				}
			}()
		}
	}()
	return l.Addr().String()
}

// cached writes a self-signed certificate for domain as autocert keeps it.
func cached(t *testing.T, dir, domain string) *x509.CertPool {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	if err := os.WriteFile(filepath.Join(dir, domain), data, 0o600); err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return pool
}

func TestTCPListeners(t *testing.T) {
	dir := t.TempDir()
	roots := cached(t, dir, "db.example.test")
	q := start(t, `
listeners:
  - {name: raw, address: "127.0.0.1:0", tcp: {cluster: db, max_connections: 1}}
  - name: secure
    address: "127.0.0.1:0"
    tcp: {cluster: db, idle_timeout: 200ms}
    tls: {acme: {domains: [db.example.test], cache_dir: `+dir+`, accept_tos: true}}
clusters: [{name: db, endpoints: [{address: "`+echo(t)+`"}]}]
`)
	connect := func(name string) net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", q.addrs[name].String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	say := func(c net.Conn, text string) {
		t.Helper()
		if _, err := io.WriteString(c, text); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(text))
		if _, err := io.ReadFull(c, got); err != nil || string(got) != text {
			t.Fatalf("echo: %q, %v", got, err)
		}
	}

	first := connect("raw")
	say(first, "one")
	// The second connection is over max_connections.
	if _, err := connect("raw").Read(make([]byte, 1)); err == nil {
		t.Error("a connection past max_connections was served")
	}
	if !strings.Contains(q.log.String(), "max_connections reached") {
		t.Error("the refused connection was not logged")
	}
	// Ending one direction leaves the other open for what follows.
	if err := first.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(first); err != nil || string(rest) != "bye" {
		t.Errorf("after half close: %q, %v", rest, err)
	}

	secure := tls.Client(connect("secure"), &tls.Config{ServerName: "db.example.test", RootCAs: roots, NextProtos: []string{"postgresql"}})
	say(secure, "two")
	start := time.Now()
	if _, err := io.ReadAll(secure); time.Since(start) < 100*time.Millisecond || time.Since(start) > 4*time.Second {
		t.Errorf("idle connection: closed after %v, %v", time.Since(start), err)
	}
}

// Shutdown cuts the connections that outlast it, and failures only end the
// connection that had them.
func TestTCPFailures(t *testing.T) {
	dir := t.TempDir()
	cached(t, dir, "db.example.test")
	q := start(t, `
lifecycle: {shutdown_timeout: 300ms}
listeners:
  - {name: down, address: "127.0.0.1:0", tcp: {cluster: down}}
  - name: secure
    address: "127.0.0.1:0"
    tcp: {cluster: db}
    tls: {acme: {domains: [db.example.test], cache_dir: `+dir+`, accept_tos: true}}
  - {name: open, address: "127.0.0.1:0", tcp: {cluster: db}}
clusters:
  - {name: db, endpoints: [{address: "`+echo(t)+`"}]}
  - {name: down, endpoints: [{address: "127.0.0.1:1"}]}
`)
	connect := func(name string) net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", q.addrs[name].String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	if _, err := connect("down").Read(make([]byte, 1)); err == nil {
		t.Error("an unreachable upstream kept the connection")
	}
	plain := connect("secure")
	_, _ = io.WriteString(plain, "GET / HTTP/1.1\r\n\r\n")
	if _, err := io.ReadAll(plain); err != nil {
		t.Log(err)
	}
	long := connect("open")
	_, _ = io.WriteString(long, "x")
	if _, err := io.ReadFull(long, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	// The open connection outlasts shutdown_timeout, which is reported.
	if err := q.stop(); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Errorf("stop: %v", err)
	}
	q.stop = func() error { return nil }
	if _, err := io.ReadAll(long); time.Since(begin) > 4*time.Second {
		t.Errorf("the connection outlived quay: %v", err)
	}
}
