package app_test

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestStreaming checks that the middleware around the proxy keeps upgraded
// connections and server-sent events working.
func TestStreaming(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: one\n\n")
			w.(http.Flusher).Flush()
			<-release
		case "/upgrade":
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\nX-Seen: %s\r\n\r\n", r.Header.Get("Identity-Client-Ip"))
			_ = buf.Flush()
			line, err := buf.ReadString('\n')
			if err == nil {
				_, _ = conn.Write([]byte(line))
			}
		}
	}))
	t.Cleanup(upstream.Close)
	q := start(t, base+`
clusters:
  - name: web
    endpoints: [{address: "`+upstream.Listener.Addr().String()+`"}]
routes:
  - name: web
    cluster: web
    plugins:
      auth: {public: true}
      cors: {allowed_origins: ["https://app.example.com"]}
      rate_limit: {global: {rate: 100, burst: 100}}
      max_concurrency: 10
`)
	res, err := client.Get(q.url("/events"))
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	close(release)
	res.Body.Close()
	if err != nil || line != "data: one\n" {
		t.Fatalf("event = %q %v", line, err)
	}

	conn, err := net.Dial("tcp", q.addrs["public"].String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(conn, "GET /upgrade HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	br := bufio.NewReader(conn)
	up, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if up.StatusCode != 101 || up.Header.Get("X-Seen") != "127.0.0.1" {
		t.Fatalf("upgrade = %d %v", up.StatusCode, up.Header)
	}
	fmt.Fprint(conn, "ping\n")
	got, err := br.ReadString('\n')
	if err != nil && err != io.EOF || strings.TrimSpace(got) != "ping" {
		t.Fatalf("echo = %q %v", got, err)
	}
}
