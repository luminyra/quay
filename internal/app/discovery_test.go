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
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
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
		if err := app.Run(context.Background(), args, app.Options{Log: &logBuffer{}, Lookup: env(nil)}); err == nil {
			t.Errorf("Run(%v) succeeded", args)
		}
	}
}
