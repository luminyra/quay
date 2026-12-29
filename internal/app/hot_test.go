package app_test

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHotSites(t *testing.T) {
	const base = `admin: {address: "127.0.0.1:0"}
listeners:
 - name: public
   address: "127.0.0.1:0"
   max_body_bytes: 3
   sites: [{action: deny, status: 403}]
`
	q := start(t, base)
	if r := q.get("/"); r.status != 403 {
		t.Fatal(r)
	}
	next := strings.NewReplacer("403", "410", "bytes: 3", "bytes: 2", "   address:", "   idle_timeout: 1m\n   address:").Replace(base)
	if r := q.reload(next); r.status != 200 {
		t.Fatal(r)
	}
	if r := q.get("/"); r.status != 410 {
		t.Fatal(r)
	}
	if r := do(t, client, "POST", q.url("/"), "abc"); r.status != 413 {
		t.Fatal(r)
	}
	for _, field := range []string{"restart_required", "listeners[public].idle_timeout", "listeners[public].sites", "listeners[public].max_body_bytes"} {
		if r := q.admin("GET", "/status"); !strings.Contains(r.body, field) {
			t.Fatal(r.body)
		}
	}
	if r := q.reload(strings.Replace(next, "410", "200", 1)); r.status != 422 || q.get("/").status != 410 {
		t.Fatal(r)
	}
	if r := q.reload(base); r.status != 200 || strings.Contains(q.admin("GET", "/status").body, "restart_required") {
		t.Fatal(r)
	}
}

func TestHotCertificates(t *testing.T) {
	p := newPKI(t, "one.test")
	cert, key := p.issue(t, "two", "two.test")
	base := fmt.Sprintf(`admin: {address: "127.0.0.1:0"}
listeners:
 - name: public
   address: "127.0.0.1:0"
   sites: [{action: deny}]
   tls:
     cert_file: %q
     key_file: %q
`, p.cert, p.key)
	next := base + fmt.Sprintf("     certificates: [{cert_file: %q, key_file: %q}]\n", cert, key)
	q := start(t, base)
	check := func(name string, want bool) {
		t.Helper()
		conn, err := tls.Dial("tcp", q.addrs["public"].String(), &tls.Config{ServerName: name, RootCAs: p.pool})
		if err == nil {
			conn.Close()
		}
		if (err == nil) != want {
			t.Fatalf("%s: %v", name, err)
		}
	}
	check("one.test", true)
	check("two.test", false)
	if r := q.reload(next); r.status != 200 {
		t.Fatal(r)
	}
	check("two.test", true)
	if r := q.reload(strings.Replace(next, key, key+".missing", 1)); r.status != 422 {
		t.Fatal(r)
	}
	check("two.test", true)
	if r := q.reload(base); r.status != 200 {
		t.Fatal(r)
	}
	check("two.test", false)
}
func TestPreviewAndLevel(t *testing.T) {
	const token = "0123456789abcdef-token"
	const base = `admin = {address="127.0.0.1:0", write_token="` + token + `"}
listeners = [{name="public", address="127.0.0.1:0", sites=[{action="deny"}]}]
log.level="error"
`
	q := startTOML(t, base)
	next := strings.Replace(base, "error", "debug", 1) + "log.format=\"text\"\n"
	preview := func(body, bearer string) response {
		return do(t, client, "POST", "http://"+q.addrs["admin"].String()+"/config/preview", body, "Authorization", "Bearer "+bearer)
	}
	if r := preview(next, "wrong"); r.status != 401 {
		t.Fatal(r)
	}
	if r := preview("listeners=[]", token); r.status != 422 {
		t.Fatal(r)
	}
	if r := preview(next, token); r.status != 200 || !strings.Contains(r.body, "log.level") || !strings.Contains(r.body, "log.format") || strings.Contains(r.body, token) {
		t.Fatal(r)
	}
	if b, err := os.ReadFile(q.config); err != nil || string(b) != base {
		t.Fatal("preview changed file", err)
	}
	if strings.Contains(q.log.String(), "configuration applied") {
		t.Fatal(q.log.String())
	}
	if r := q.reloadTOML(next); r.status != 200 || !strings.Contains(q.log.String(), "configuration applied") {
		t.Fatal(r, q.log.String())
	}
}

func TestHotPorts(t *testing.T) {
	const base = `admin: {address: "127.0.0.1:0"}
listeners:
 - {name: public, address: "127.0.0.1:0", sites: [{action: deny, status: 403}]}
`
	q := start(t, base)
	reserve := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	l := reserve()
	addr := l.Addr().String()
	l.Close()
	extra := base + fmt.Sprintf(" - {name: extra, address: %q, sites: [{action: deny, status: 410}]}\n", addr)
	busy := reserve()
	defer busy.Close()
	bad := strings.Replace(extra, "403", "404", 1) + fmt.Sprintf(" - {name: conflict, address: %q, sites: [{action: deny}]}\n", busy.Addr().String())
	if r := q.reload(bad); r.status != 422 || q.get("/").status != 403 {
		t.Fatal(r)
	}
	if r := q.reload(extra); r.status != 200 {
		t.Fatal(r)
	}
	if r := do(t, client, "GET", "http://"+addr+"/", ""); r.status != 410 {
		t.Fatal(r)
	}
	if r := q.reload(base); r.status != 200 {
		t.Fatal(r)
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
		t.Fatal("still listening")
	}
}

func TestHotTCPDrain(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	doc := `admin: {address: "127.0.0.1:0"}
clusters: [{name: db, endpoints: [{address: "` + echo(t) + `"}]}]
listeners:
 - {name: public, address: "127.0.0.1:0", sites: [{action: deny}]}
`
	q := start(t, doc)
	if r := q.reload(doc + fmt.Sprintf(" - {name: raw, address: %q, tcp: {cluster: db}}\n", addr)); r.status != 200 {
		t.Fatal(r)
	}
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	ping := func() {
		t.Helper()
		if _, err := io.WriteString(c, "ping"); err != nil {
			t.Fatal(err)
		}
		var buf [4]byte
		if _, err := io.ReadFull(c, buf[:]); err != nil || string(buf[:]) != "ping" {
			t.Fatalf("echo %q: %v", buf, err)
		}
	}
	ping()
	if r := q.reload(doc); r.status != 200 {
		t.Fatal(r)
	}
	if other, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		other.Close()
		t.Fatal("still accepting")
	}
	ping()
}
