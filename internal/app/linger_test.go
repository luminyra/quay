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
		if r.URL.Path == "/open/early" {
			w.Header().Set("Connection", "close") // or it waits for the body
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/open/slow" {
			_, _ = io.Copy(io.Discard, r.Body)
			time.Sleep(700 * time.Millisecond)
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
limits: {body_idle_timeout: 300ms}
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

		// One that is refused and then does send the rest keeps the connection,
		// whose end later is an ordinary one: the wait is not remembered.
		c, r := open("POST /none HTTP/1.1\r\nHost: a\r\nContent-Length: 2\r\n\r\n{")
		time.Sleep(200 * time.Millisecond)
		_, _ = fmt.Fprint(c, "}")
		if res, err = http.ReadResponse(r, nil); err != nil || res.Close {
			t.Fatalf("made up for: %v, %v", res, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		time.Sleep(2100 * time.Millisecond)
		_, _ = fmt.Fprint(c, "GET /open/slow HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n")
		if res, err = http.ReadResponse(r, nil); err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		end("made up for", r, false)

		// Neither is that for the body of one that was read, however long the
		// answer takes then.
		_, r = open("POST /open/slow HTTP/1.1\r\nHost: a\r\nConnection: close\r\nContent-Length: 20000\r\n\r\n" + strings.Repeat("x", 20000))
		if res, err = http.ReadResponse(r, nil); err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		end("answered late", r, false)

		c, r = open("GET /open/wait HTTP/1.1\r\nHost: a\r\n\r\n")
		time.Sleep(100 * time.Millisecond)
		_ = c.CloseWrite() // as far as the gateway sees, the proxy leaves
		<-left
		end("left", r, false) // it is told so, and closes after that

		// The same goes for one that leaves in the middle of a body, after the
		// backend answered without it.
		c, r = open("POST /open/early HTTP/1.1\r\nHost: a\r\nContent-Length: 100000\r\n\r\n" + strings.Repeat("x", 20000))
		if res, err = http.ReadResponse(r, nil); err != nil || res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%v, %v", res, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = c.CloseWrite()
		end("broken off", r, trusted)

		// And when the backend still waits for the body: quay answers then, but
		// nobody reads it.
		c, r = open("POST /open/slow HTTP/1.1\r\nHost: a\r\nContent-Length: 100000\r\n\r\n" + strings.Repeat("x", 20000))
		time.Sleep(100 * time.Millisecond)
		_ = c.CloseWrite()
		end("broken off unanswered", r, trusted)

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

// A refused request whose body came at once leaves nothing behind for the next
// one on its connection: neither a long answer that is read slowly is cut off,
// nor does a WebSocket that the backend ends stay open.
func TestRefusalLeavesNoTrace(t *testing.T) {
	t.Parallel()
	const size = 8 << 20
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "" {
			_, _ = io.WriteString(w, strings.Repeat("x", size))
			return
		}
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		time.Sleep(200 * time.Millisecond)
		_ = c.Close()
	}))
	t.Cleanup(backend.Close)
	q := start(t, `
listeners: [{name: public, address: "127.0.0.1:0"}]
trusted_proxies: ["127.0.0.1"]
admin: {address: "127.0.0.1:0"}
clusters: [{name: web, endpoints: [{address: "`+backend.Listener.Addr().String()+`"}]}]
routes: [{name: web, match: {prefix: /open}, cluster: web, plugins: {auth: {public: true}}}]
`)
	for what, header := range map[string]string{"long answer": "Connection: close\r\n", "upgrade": "Connection: Upgrade\r\nUpgrade: echo\r\n"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			c, err := net.Dial("tcp", q.addrs["public"].String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(15 * time.Second))
			r := bufio.NewReader(c)
			_, _ = fmt.Fprint(c, "POST /none HTTP/1.1\r\nHost: a\r\nContent-Length: 5\r\n\r\nhello")
			res, err := http.ReadResponse(r, nil)
			if err != nil || res.StatusCode != http.StatusNotFound || res.Close {
				t.Fatalf("%v, %v", res, err)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			time.Sleep(3 * time.Second)
			_, _ = fmt.Fprintf(c, "GET /open HTTP/1.1\r\nHost: a\r\n%s\r\n", header)
			if res, err = http.ReadResponse(r, nil); err != nil {
				t.Fatal(err)
			}
			if what == "upgrade" {
				if _, err := io.Copy(io.Discard, r); err != nil || res.StatusCode != http.StatusSwitchingProtocols {
					t.Fatalf("%s, its end: %v", res.Status, err)
				}
				return
			}
			n := 0
			for buf := make([]byte, 256<<10); ; time.Sleep(20 * time.Millisecond) {
				m, err := io.ReadFull(res.Body, buf)
				if n += m; err != nil {
					break
				}
			}
			if _, err := r.ReadByte(); n != size || err != io.EOF {
				t.Fatalf("%d of %d bytes, then %v", n, size, err)
			}
		})
	}
}
