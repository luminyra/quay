package gateway_test

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/seal"
)

// BenchmarkServeHTTP runs requests through the gateway to a local HTTP/1.1
// upstream, so the numbers include the upstream and the connection to it.
func BenchmarkServeHTTP(b *testing.B) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()
	key, record, err := seal.GenerateAPIKey("bench")
	if err != nil {
		b.Fatal(err)
	}
	cfg := new(config.Config)
	err = config.Decode(toTOML(b, `
listeners: [{name: p, address: ":0"}]
admin: {disabled: true}
auth:
  providers:
    - name: keys
      api_key:
        prefix: bench
        keys: [{id: "`+record.ID+`", sha256: "`+hex.EncodeToString(record.Hash[:])+`", subject: s}]
client_policies:
  - name: apps
    platforms: {ios: {minimum: "2.3.0", recommended: "2.6.0", upgrade_url: "https://apps.example.com/ios"}}
clusters: [{name: web, endpoints: [{address: "`+upstream.Listener.Addr().String()+`"}]}]
routes:
  - name: public
    match: {prefix: /public}
    cluster: web
    plugins: {auth: {public: true}}
  - name: client
    match: {prefix: /client}
    cluster: web
    plugins: {auth: {public: true}, client_policy: apps}
  - name: breaker
    match: {prefix: /breaker}
    cluster: web
    plugins: {auth: {public: true}, circuit_breaker: {}}
  - name: full
    match: {prefix: /full}
    cluster: web
    plugins:
      auth: {providers: [keys]}
      rate_limit: {global: {rate: 1e9, burst: 1000000}, per_ip: {rate: 1e9, burst: 1000000}, per_subject: {rate: 1e9, burst: 1000000}}
      max_concurrency: 1000000
`), cfg)
	if err != nil {
		b.Fatal(err)
	}
	g := gateway.New(gateway.Options{Logger: quiet()})
	defer g.Close()
	if err := g.Apply(cfg); err != nil {
		b.Fatal(err)
	}
	ctx := g.Context(b.Context()) // as the servers' base context
	for _, path := range []string{"public", "client", "breaker", "full"} {
		b.Run(path, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				r := httptest.NewRequestWithContext(ctx, "GET", "/"+path, nil)
				r.Header.Set("X-API-Key", key)
				if path == "client" {
					r.Header.Set("X-Client-Platform", "ios")
					r.Header.Set("X-Client-Version", "2.6.1")
				}
				w := httptest.NewRecorder()
				g.ServeHTTP(w, r)
				if w.Code != 200 {
					b.Fatal(w.Code, w.Body)
				}
			}
		})
	}
}

// BenchmarkClientPolicy is the policy's own cost, as the difference of a route
// that has it and one that has not: both answer from the response cache.
func BenchmarkClientPolicy(b *testing.B) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public")
	}))
	defer upstream.Close()
	g := gateway.New(gateway.Options{Logger: quiet()})
	defer g.Close()
	if err := g.Apply(decode(b, `
client_policies:
  - name: apps
    platforms: {ios: {minimum: "2.3.0", recommended: "2.6.0", upgrade_url: "https://apps.example.com/ios"}}
clusters: [{name: web, endpoints: [{address: "`+upstream.Listener.Addr().String()+`"}]}]
routes:
  - {name: without, match: {prefix: /without}, cluster: web, plugins: {auth: {public: true}, cache: {ttl: 1h}}}
  - {name: with, match: {prefix: /with}, cluster: web, plugins: {auth: {public: true}, cache: {ttl: 1h}, client_policy: apps}}
`)); err != nil {
		b.Fatal(err)
	}
	ctx := g.Context(b.Context())
	for _, c := range []struct {
		name, path, version string
		code                int
	}{
		{"none", "/without", "2.6.1", 200}, {"current", "/with", "2.6.1", 200},
		{"update", "/with", "2.5.0", 200}, {"build", "/with", "2.6.1 (4567)", 200}, {"refused", "/with", "2.2.0", 426},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				r := httptest.NewRequestWithContext(ctx, "GET", c.path, nil)
				r.Header.Set("X-Client-Platform", "ios")
				r.Header.Set("X-Client-Version", c.version)
				w := httptest.NewRecorder()
				g.ServeHTTP(w, r)
				if w.Code != c.code {
					b.Fatal(w.Code, w.Body)
				}
			}
		})
	}
}
