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

// A listener holds no more connections than it may, and has room again as soon
// as one ends.
func TestConnectionLimits(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			c, b, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
			_, _ = io.Copy(c, b)
		}
	}))
	t.Cleanup(backend.Close)
	for name, tt := range map[string]struct {
		limits, proxies string
		most            int
	}{
		"per address": {"max_connections: 5, max_connections_per_ip: 2", "[]", 2},
		"in all":      {"max_connections: 3", "[]", 3},
		// One address stands for many clients there.
		"a proxy's": {"max_connections: 4, max_connections_per_ip: 1", `["127.0.0.1"]`, 4},
	} {
		t.Run(name, func(t *testing.T) {
			q := start(t, `
listeners: [{name: public, address: "127.0.0.1:0", `+tt.limits+`}]
trusted_proxies: `+tt.proxies+`
admin: {address: "127.0.0.1:0"}
clusters: [{name: web, endpoints: [{address: "`+backend.Listener.Addr().String()+`"}]}]
routes: [{name: web, match: {prefix: /}, cluster: web, plugins: {auth: {public: true}}}]
`)
			// open returns a connection that was served, or nil. The first
			// ones are upgraded, whose end net/http does not see.
			open := func(header string) net.Conn {
				t.Helper()
				c, err := net.Dial("tcp", q.addrs["public"].String())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = c.Close() })
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: a\r\n%s\r\n", header)
				if _, err := http.ReadResponse(bufio.NewReader(c), nil); err != nil {
					return nil
				}
				return c
			}
			var held []net.Conn
			for i := range tt.most {
				header := ""
				if i == 0 {
					header = "Connection: Upgrade\r\nUpgrade: echo\r\n"
				}
				c := open(header)
				if c == nil {
					t.Fatalf("connection %d refused", i)
				}
				held = append(held, c)
			}
			if open("") != nil {
				t.Fatal("one too many")
			}
			for _, c := range held {
				_ = c.Close()
				end := time.Now().Add(5 * time.Second)
				for open("") == nil {
					if time.Now().After(end) {
						t.Fatal("its place is not given back")
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			if n := strings.Count(q.log.String(), "connections refused"); n != 1 {
				t.Fatalf("told %d times", n)
			}
		})
	}
}

// A WebSocket counts among the requests of its client, and of all, for as long
// as it is open.
func TestUpgradesCountAsRequests(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c, b, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_, _ = io.Copy(c, b)
	}))
	t.Cleanup(backend.Close)
	q := start(t, `
listeners: [{name: public, address: "127.0.0.1:0"}]
trusted_proxies: ["127.0.0.1"]
admin: {address: "127.0.0.1:0"}
limits: {max_requests: 3, max_requests_per_ip: 2}
clusters: [{name: web, endpoints: [{address: "`+backend.Listener.Addr().String()+`"}]}]
routes: [{name: web, match: {prefix: /}, cluster: web, plugins: {auth: {public: true}}}]
`)
	open := func(ip string) (net.Conn, int) {
		t.Helper()
		c, err := net.Dial("tcp", q.addrs["public"].String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: a\r\nX-Forwarded-For: %s\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n", ip)
		res, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		return c, res.StatusCode
	}
	first, _ := open("192.0.2.1")
	for i, want := range []struct {
		ip     string
		status int
	}{{"192.0.2.1", 101}, {"192.0.2.1", 429}, {"192.0.2.2", 101}, {"192.0.2.3", 503}} {
		if _, got := open(want.ip); got != want.status {
			t.Fatalf("%d: %d, want %d", i, got, want.status)
		}
	}
	_ = first.Close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, got := open("192.0.2.1"); got == 101 {
			break
		} else if time.Now().After(end) {
			t.Fatal("its place is not given back")
		}
	}
}
