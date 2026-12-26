package gateway_test

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/gateway"
)

// backend serves h and counts the connections made to it.
func backend(t *testing.T, h http.HandlerFunc) (address string, connections *atomic.Int64) {
	t.Helper()
	n := new(atomic.Int64)
	s := httptest.NewUnstartedServer(h)
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			n.Add(1)
		}
	}
	s.Start()
	t.Cleanup(s.Close)
	return s.Listener.Addr().String(), n
}

// front serves a gateway on a real connection, as only that has deadlines.
func front(t *testing.T, doc string) string {
	t.Helper()
	s := httptest.NewServer(apply(t, gateway.Options{}, doc))
	t.Cleanup(s.Close)
	u, _ := url.Parse(s.URL)
	return u.Host
}

// raw is a client that sends what it is told, and when.
type raw struct {
	net.Conn
	r *bufio.Reader
	t *testing.T
}

func dial(t *testing.T, address string) *raw {
	t.Helper()
	c, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	return &raw{c, bufio.NewReader(c), t}
}

func (c *raw) send(format string, args ...any) {
	c.t.Helper()
	if _, err := fmt.Fprintf(c.Conn, format, args...); err != nil {
		c.t.Fatal(err)
	}
}

func (c *raw) answer() *http.Response {
	c.t.Helper()
	res, err := http.ReadResponse(c.r, nil)
	if err != nil {
		c.t.Fatalf("no answer: %v", err)
	}
	return res
}

var bodyRoutes = `
auth: {providers: [{name: keys, api_key: {prefix: quay, keys: [{id: AAAAAAAAAAAAAAAA, sha256: "` + strings.Repeat("0", 64) + `", subject: s}]}}]}
clusters: [{name: web, endpoints: [{address: %q}]}]
routes:
  - {name: open, match: {prefix: /open}, cluster: web, plugins: {auth: {public: true}}}
  - {name: key, match: {prefix: /key}, cluster: web, plugins: {auth: {providers: [keys]}}}
  - {name: rate, match: {prefix: /rate}, cluster: web, plugins: {auth: {public: true}, rate_limit: {per_ip: {rate: 0.001, burst: 1}}}}
  - {name: ask, match: {prefix: /ask}, cluster: web, plugins: {auth: {public: true}, external_auth: {url: "http://%[1]s/deny"}}}
`

// A client that does not send its body is answered and disconnected soon, and
// one that does keeps its connection.
func TestRefusalDoesNotWaitForBody(t *testing.T) {
	t.Parallel()
	address, _ := backend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/deny" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, strings.Repeat("x", 32<<10)) // beyond net/http's buffer
		}
	})
	host := front(t, fmt.Sprintf(bodyRoutes, address))
	res, err := http.Get("http://" + host + "/rate")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	for path, status := range map[string]int{
		"/none": http.StatusNotFound, "/key": http.StatusUnauthorized, "/rate": http.StatusTooManyRequests, "/ask": http.StatusForbidden,
	} {
		for what, header := range map[string]string{"length": "Content-Length: 1000\r\n\r\n{", "chunked": "Transfer-Encoding: chunked\r\n\r\n1\r\n{\r\n"} {
			t.Run(path+" "+what, func(t *testing.T) {
				t.Parallel()
				c, start := dial(t, host), time.Now()
				c.send("POST %s HTTP/1.1\r\nHost: a\r\n%s", path, header)
				res := c.answer()
				if res.StatusCode != status {
					t.Fatal(res.Status)
				}
				_, _ = io.Copy(io.Discard, res.Body)
				if _, err := c.r.ReadByte(); err != io.EOF {
					t.Fatalf("still connected: %v", err)
				}
				if d := time.Since(start); d > 6*time.Second {
					t.Fatalf("closed after %v", d)
				}
			})
		}
		t.Run(path+" whole", func(t *testing.T) {
			t.Parallel()
			c := dial(t, host)
			for range 3 {
				c.send("POST %s HTTP/1.1\r\nHost: a\r\nContent-Length: 2\r\n\r\n{}", path)
				res := c.answer()
				if res.StatusCode != status || res.Close {
					t.Fatalf("%s, close %v", res.Status, res.Close)
				}
				_, _ = io.Copy(io.Discard, res.Body)
			}
		})
	}
}

// An upstream that answers before the body is there does not have the client
// hold on to quay either.
func TestEarlyAnswerDoesNotWaitForBody(t *testing.T) {
	t.Parallel()
	address, _ := backend(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusUnauthorized)
	})
	host := front(t, fmt.Sprintf(bodyRoutes, address))
	c, start := dial(t, host), time.Now()
	c.send("POST /open HTTP/1.1\r\nHost: a\r\nContent-Length: 100000\r\n\r\n{")
	if res := c.answer(); res.StatusCode != http.StatusUnauthorized {
		t.Fatal(res.Status)
	}
	if _, err := io.Copy(io.Discard, c.r); err != nil || time.Since(start) > 6*time.Second {
		t.Fatalf("closed after %v: %v", time.Since(start), err)
	}
}

// Uploads take as long as they take, and answers too: the deadline is for
// what nobody waits for.
func TestSlowBodies(t *testing.T) {
	t.Parallel()
	address, _ := backend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open/stream" {
			// Answers while the body comes, and goes on after its end.
			rc := http.NewResponseController(w)
			_ = rc.EnableFullDuplex()
			_, _ = io.WriteString(w, "started\n")
			_ = rc.Flush()
		}
		n, err := io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/open/stream" {
			for range 6 {
				time.Sleep(500 * time.Millisecond)
				if r.Context().Err() != nil {
					return
				}
				_, _ = io.WriteString(w, ".")
				_ = http.NewResponseController(w).Flush()
			}
		}
		_, _ = fmt.Fprintf(w, "%d %v", n, err)
	})
	host := front(t, fmt.Sprintf(bodyRoutes, address))
	for _, path := range []string{"/open/upload", "/open/stream"} {
		for _, size := range []int{10, 40 << 10} {
			for _, chunked := range []bool{false, true} {
				t.Run(fmt.Sprint(path, size, chunked), func(t *testing.T) {
					t.Parallel()
					c := dial(t, host)
					if chunked {
						c.send("POST %s HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n", path)
					} else {
						c.send("POST %s HTTP/1.1\r\nHost: a\r\nContent-Length: %d\r\n\r\n", path, size)
					}
					for range 5 { // 3.5 s, longer than quay waits for a body that is of no use
						time.Sleep(700 * time.Millisecond)
						part := strings.Repeat("x", size/5)
						if chunked {
							part = fmt.Sprintf("%x\r\n%s\r\n", len(part), part)
						}
						c.send("%s", part)
					}
					if chunked {
						c.send("0\r\n\r\n")
					}
					want := fmt.Sprintf("%d <nil>", size)
					if path == "/open/stream" {
						want = "started\n......" + want
					}
					res := c.answer()
					if got, err := io.ReadAll(res.Body); err != nil || string(got) != want {
						t.Fatalf("%q, %v", got, err)
					}
					// The connection goes on.
					c.send("GET /none HTTP/1.1\r\nHost: a\r\n\r\n")
					if res := c.answer(); res.StatusCode != http.StatusNotFound {
						t.Fatal(res.Status)
					}
				})
			}
		}
	}
}

// A client that leaves before its small body is there does not cost a
// connection to the upstream, which would have to be closed.
func TestUnsentSmallBodyDoesNotReachUpstream(t *testing.T) {
	t.Parallel()
	address, connections := backend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, r.Body)
		_, _ = io.WriteString(w, r.Header.Get("Expect"))
	})
	host := front(t, fmt.Sprintf(bodyRoutes, address))
	for range 5 {
		c := dial(t, host)
		c.send("POST /open HTTP/1.1\r\nHost: a\r\nContent-Length: 2\r\n\r\n{")
		time.Sleep(50 * time.Millisecond)
		_ = c.Close()
	}
	if n := connections.Load(); n != 0 {
		t.Fatalf("%d connections to the upstream", n)
	}
	// One that waits to be asked for its body is asked by quay.
	c := dial(t, host)
	c.send("POST /open HTTP/1.1\r\nHost: a\r\nExpect: 100-continue\r\nContent-Length: 2\r\n\r\n")
	if res := c.answer(); res.StatusCode != http.StatusContinue {
		t.Fatal(res.Status)
	}
	c.send("{}")
	res := c.answer()
	if got, err := io.ReadAll(res.Body); err != nil || string(got) != "{}" {
		t.Fatalf("%q, %v", got, err)
	}
}

// Reading the body first does not hide from the upstream that the client left.
func TestSmallBodyThenClientLeaves(t *testing.T) {
	t.Parallel()
	asked, left := make(chan struct{}), make(chan struct{})
	address, _ := backend(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(asked)
		<-r.Context().Done()
		close(left)
	})
	c := dial(t, front(t, fmt.Sprintf(bodyRoutes, address)))
	c.send("POST /open HTTP/1.1\r\nHost: a\r\nContent-Length: 2\r\n\r\n{}")
	<-asked
	select {
	case <-left:
		t.Fatal("canceled while the client waits")
	case <-time.After(3 * time.Second):
	}
	_ = c.Close()
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Fatal("the upstream goes on")
	}
}

// A client that stops in the middle of a large body, or one of unknown length,
// is disconnected, and so is the upstream. One that goes on slowly is not, nor
// one that waits for its answer.
func TestStalledBody(t *testing.T) {
	t.Parallel()
	const idle = 600 * time.Millisecond
	gone := make(chan struct{}, 10)
	address, _ := backend(t, func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			gone <- struct{}{}
			return
		}
		time.Sleep(3 * idle)
		if r.Context().Err() == nil {
			_, _ = fmt.Fprint(w, n)
		}
	})
	s := httptest.NewServer(apply(t, gateway.Options{BodyIdle: idle}, fmt.Sprintf(bodyRoutes, address)))
	t.Cleanup(s.Close)
	host := s.Listener.Addr().String()
	for what, header := range map[string]string{"length": "Content-Length: 100000\r\n\r\n{", "chunked": "Transfer-Encoding: chunked\r\n\r\n1\r\n{\r\n"} {
		t.Run(what, func(t *testing.T) {
			c, start := dial(t, host), time.Now()
			c.send("POST /open HTTP/1.1\r\nHost: a\r\n%s", header)
			if res := c.answer(); res.StatusCode != 499 { // as when the client breaks off
				t.Fatal(res.Status)
			}
			if _, err := io.Copy(io.Discard, c.r); err != nil || time.Since(start) > 5*time.Second {
				t.Fatalf("closed after %v: %v", time.Since(start), err)
			}
			<-gone
		})
	}
	c := dial(t, host)
	for range 2 { // the connection goes on
		c.send("POST /open HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n")
		for range 8 {
			time.Sleep(idle / 4)
			c.send("1\r\nx\r\n")
		}
		c.send("0\r\n\r\n")
		res := c.answer()
		if got, err := io.ReadAll(res.Body); err != nil || string(got) != "8" {
			t.Fatalf("%q, %v", got, err)
		}
	}
}

// An upstream that reads slowly does not count as a client that sends nothing.
func TestSlowUpstreamIsNotAStalledBody(t *testing.T) {
	t.Parallel()
	const idle, size = 300 * time.Millisecond, 24 << 20 // more than the buffers on the way hold
	address, _ := backend(t, func(w http.ResponseWriter, r *http.Request) {
		n := int64(0)
		for {
			time.Sleep(3 * idle)
			m, err := io.CopyN(io.Discard, r.Body, size/4)
			if n += m; err != nil {
				break
			}
		}
		_, _ = fmt.Fprint(w, n)
	})
	s := httptest.NewServer(apply(t, gateway.Options{BodyIdle: idle}, fmt.Sprintf(bodyRoutes, address)))
	t.Cleanup(s.Close)
	res, err := http.Post(s.URL+"/open", "text/plain", strings.NewReader(strings.Repeat("x", size)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if got, err := io.ReadAll(res.Body); err != nil || string(got) != fmt.Sprint(size) {
		t.Fatalf("%s: %q, %v", res.Status, got, err)
	}
}
