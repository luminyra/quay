package app_test

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestTLSPassthrough(t *testing.T) {
	front, back := newPKI(t, "127.0.0.1", "web.example.test"), newPKI(t, "turn.example.test")
	relay, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{back.pair(t, "relay", "turn.example.test")}})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	go func() {
		c, err := relay.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.Copy(c, c)
	}()
	q := start(t, `
listeners:
  - name: public
    address: "127.0.0.1:0"
    tls: {cert_file: `+front.cert+`, key_file: `+front.key+`}
    tls_passthrough: {"turn.example.test": "turn"}
    sites: [{action: deny, status: 403}]
clusters: [{name: turn, endpoints: [{address: "`+relay.Addr().String()+`"}]}]
`)
	addr := q.addrs["public"].String()
	// A stalled ClientHello must not hold up either protocol.
	slow, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 4 * time.Second}, "tcp", addr, &tls.Config{RootCAs: back.pool, ServerName: "turn.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, host := range []string{"web.example.test", "127.0.0.1"} {
		tr := &http.Transport{TLSClientConfig: &tls.Config{ServerName: host, RootCAs: front.pool}, ForceAttemptHTTP2: true}
		defer tr.CloseIdleConnections()
		client := &http.Client{Transport: tr, Timeout: 4 * time.Second}
		resp, err := client.Get("https://" + addr)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 || resp.ProtoMajor != 2 {
			t.Fatalf("%s: %s %s", host, resp.Proto, resp.Status)
		}
	}
	// Draining closes incomplete handshakes but preserves active streams.
	stopped := make(chan error, 1)
	go func() { stopped <- q.stop() }()
	_ = slow.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := slow.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("stalled client during shutdown: %v", err)
	}
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	const data = "\x00\xff\x01relay"
	if _, err = io.WriteString(c, data); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(data))
	if _, err = io.ReadFull(c, buf); err != nil || string(buf) != data {
		t.Fatalf("echo %q: %v", buf, err)
	}
	c.Close()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}
