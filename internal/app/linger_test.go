package app_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A trusted proxy on this machine that never sends the rest of a refused
// request, or leaves in the middle of one, has its connection reset, which
// takes no port. Everybody else has an ordinary end.
func TestAbandonedProxyConnection(t *testing.T) {
	t.Parallel()
	left := make(chan struct{}, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open/large" {
			_, _ = io.WriteString(w, strings.Repeat("x", 1<<20))
			return
		}
		<-r.Context().Done()
		left <- struct{}{}
	}))
	t.Cleanup(backend.Close)
	for _, trusted := range []bool{true, false} {
		proxies := "[]"
		if trusted {
			proxies = `["127.0.0.1"]`
		}
		q := start(t, `
listeners: [{name: public, address: "127.0.0.1:0"}]
trusted_proxies: `+proxies+`
admin: {address: "127.0.0.1:0"}
clusters: [{name: web, endpoints: [{address: "`+backend.Listener.Addr().String()+`"}]}]
routes: [{name: web, match: {prefix: /open}, cluster: web, plugins: {auth: {public: true}}}]
`)
		open := func(request string) (*net.TCPConn, *bufio.Reader) {
			t.Helper()
			c, err := net.Dial("tcp", q.addrs["public"].String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			_, _ = fmt.Fprint(c, request)
			return c.(*net.TCPConn), bufio.NewReader(c)
		}
		// end reads to the end, which is a reset or an ordinary one.
		end := func(what string, r io.Reader, reset bool) {
			t.Helper()
			if _, err := io.Copy(io.Discard, r); errors.Is(err, syscall.ECONNRESET) != reset || !reset && err != nil {
				t.Fatalf("%s, trusted %v: %v", what, trusted, err)
			}
		}

		_, r := open("POST /none HTTP/1.1\r\nHost: a\r\nContent-Length: 1000\r\n\r\n{")
		res, err := http.ReadResponse(r, nil)
		if err != nil || res.StatusCode != http.StatusNotFound {
			t.Fatalf("the answer: %v, %v", res, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		end("unsent", r, trusted)

		c, r := open("GET /open/wait HTTP/1.1\r\nHost: a\r\n\r\n")
		time.Sleep(100 * time.Millisecond)
		_ = c.CloseWrite() // as far as the gateway sees, the proxy leaves
		<-left
		end("left", r, false) // it is told so, and closes after that

		// An answer that ends the connection arrives whole.
		_, r = open("POST /open/large HTTP/1.1\r\nHost: a\r\nConnection: close\r\nContent-Length: 2\r\n\r\n{}")
		time.Sleep(200 * time.Millisecond)
		if res, err = http.ReadResponse(r, nil); err != nil {
			t.Fatal(err)
		}
		if n, err := io.Copy(io.Discard, res.Body); n != 1<<20 || err != nil {
			t.Fatalf("%d bytes, %v", n, err)
		}
		end("whole", r, false)

		// So does one after which the proxy closes a connection that rests.
		c, r = open("GET /none HTTP/1.1\r\nHost: a\r\n\r\n")
		if res, err = http.ReadResponse(r, nil); err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = c.CloseWrite()
		end("at rest", r, trusted)
	}
}
