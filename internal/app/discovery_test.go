package app_test

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/disc"
	discconsul "github.com/luminyra/disc/consul"
	"github.com/luminyra/disc/k8s"
	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/config"
)

// fakeConsul serves one KV document and the health of one service.
type fakeConsul struct {
	mu      sync.Mutex
	index   int
	changed chan struct{}
	kv      string
	address string
}

func (f *fakeConsul) set(kv string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kv = kv
	f.index++
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fakeConsul) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	index, changed := f.index, f.changed
	f.mu.Unlock()
	if want, _ := strconv.Atoi(r.URL.Query().Get("index")); want >= index {
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("X-Consul-Index", strconv.Itoa(f.index))
	if strings.HasPrefix(r.URL.Path, "/v1/kv/") {
		_, _ = w.Write([]byte(f.kv))
		return
	}
	host, port, _ := net.SplitHostPort(f.address)
	_, _ = w.Write([]byte(`[{"Node":{"Address":"` + host + `"},"Service":{"ID":"echo-1","Service":"echo","Address":"` + host + `","Port":` + port + `}}]`))
}

func TestConsul(t *testing.T) {
	a := backend(t, "consul")
	fake := &fakeConsul{index: 1, changed: make(chan struct{}), address: a.Address}
	server := httptest.NewServer(fake)
	// Registered before quay's cleanup, so that it runs after it.
	t.Cleanup(server.Close)

	document := func(path string) string {
		return `
discovery:
  registry: {consul: {addr: "` + server.URL + `"}}
clusters:
  - name: echo
    protocol: h2c
    discovery: {discoverer: registry, service: echo}
routes:
  - name: api
    match: {prefix: ` + path + `}
    cluster: echo
    plugins: {auth: {public: true}}
`
	}
	fake.set(toTOML(t, document("/test.v1.Echo")))
	q := start(t, base, map[string]string{"QUAY_CONSUL_KEY": "quay/config", "QUAY_CONSUL_ADDR": server.URL})
	conn := dial(t, q.addrs["public"].String(), nil)
	if name, _, err := say(t, conn, "hi"); err != nil || name != "consul" {
		t.Fatalf("say = %q %v", name, err)
	}
	// A change of the key reloads.
	fake.set(toTOML(t, document("/elsewhere")))
	waitFor(t, func() bool { _, _, err := say(t, conn, "hi"); return err != nil })
}

func TestDiscoverers(t *testing.T) {
	got, err := app.Discoverers(map[string]config.Discoverer{
		"dns":    {DNS: &config.DNS{Host: "{service}.example", Port: "80"}},
		"plain":  {DNS: &config.DNS{}},
		"consul": {Consul: &discconsul.Config{}},
		"k8s":    {K8s: &k8s.Config{Host: "http://127.0.0.1:1"}},
	}, slog.Default())
	if err != nil || len(got) != 4 {
		t.Fatalf("Discoverers = %v, %v", got, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_ = got["dns"].Watch(ctx, "nothing", func([]disc.Instance) {})
	if _, err := app.Discoverers(map[string]config.Discoverer{"k": {K8s: &k8s.Config{TokenFile: "/nonexistent", Host: "bad"}}}, slog.Default()); err == nil {
		t.Error("a bad discoverer was accepted")
	}
}

func TestStartErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/quay.toml", toTOML(t, base+"routes: []\n"))
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	write(t, dir+"/busy.toml", `
listeners = [{name = "public", address = "`+busy.Addr().String()+`"}]
admin = {disabled = true}
access_log = {disabled = true}
load_shedding = {cpu_threshold = 1}
upgrade = {enabled = true, pid_file = "`+dir+`/quay.pid"}
trusted_proxies = ["10.0.0.0/8"]
clusters = [{name = "a", endpoints = [{address = "127.0.0.1:1"}]}]
routes = [{name = "a", cluster = "a", plugins = {auth = {public = true}}}]
`)
	for _, args := range [][]string{{"-config", dir + "/quay.toml"}, {"-config", dir + "/missing.toml"}, {"-config", dir + "/busy.toml"}, {"-h"}} {
		if err := app.Run(t.Context(), args, app.Options{Log: &logBuffer{}, Lookup: env(nil)}); err == nil {
			t.Errorf("Run(%v) succeeded", args)
		}
	}
}

func TestHotDiscovery(t *testing.T) {
	document := func(name string) string {
		b := backend(t, name)
		server := httptest.NewServer(&fakeConsul{index: 1, changed: make(chan struct{}), address: b.Address})
		t.Cleanup(server.Close)
		return base + `
discovery:
  registry: {consul: {addr: "` + server.URL + `"}}
clusters:
  - name: echo
    protocol: h2c
    discovery: {discoverer: registry, service: echo}
routes:
  - name: api
    match: {prefix: /test.v1.Echo}
    cluster: echo
    plugins: {auth: {public: true}}
`
	}
	one, two := document("one"), document("two")
	q := start(t, one)
	conn := dial(t, q.addrs["public"].String(), nil)
	for _, step := range []struct{ doc, want string }{{one, "one"}, {two, "two"}, {one, "one"}} {
		if r := q.reload(step.doc); r.status != 200 {
			t.Fatal(r)
		}
		if got, _, err := say(t, conn, "hi"); err != nil || got != step.want {
			t.Fatalf("say = %q %v, want %s", got, err, step.want)
		}
	}
}

func TestHotTrust(t *testing.T) {
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Header.Get("X-Forwarded-For")))
	}))
	t.Cleanup(b.Close)
	doc := base + `
clusters: [{name: web, endpoints: [{address: "` + b.Listener.Addr().String() + `"}]}]
routes: [{name: web, cluster: web, plugins: {auth: {public: true}}}]
`
	q := start(t, doc)
	check := func(trusted bool) {
		t.Helper()
		r := q.get("/", "X-Forwarded-For", "203.0.113.12")
		if r.status != 200 || strings.Contains(r.body, "203.0.113.12") != trusted {
			t.Fatal(r)
		}
	}
	check(false)
	trusted := doc + "trusted_proxies: [127.0.0.1/32]\n"
	if r := q.reload(trusted); r.status != 200 {
		t.Fatal(r)
	}
	check(true)
	if r := q.reload(doc + "discovery: {bad: {k8s: {token_file: /nonexistent, host: bad}}}\n"); r.status != 422 {
		t.Fatal(r)
	}
	check(true)
	if r := q.reload(doc); r.status != 200 {
		t.Fatal(r)
	}
	check(false)
}
