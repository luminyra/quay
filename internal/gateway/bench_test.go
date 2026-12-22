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
clusters: [{name: web, endpoints: [{address: "`+upstream.Listener.Addr().String()+`"}]}]
routes:
  - name: public
    match: {prefix: /public}
    cluster: web
    plugins: {auth: {public: true}}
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
	for _, path := range []string{"public", "breaker", "full"} {
		b.Run(path, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				r := httptest.NewRequestWithContext(ctx, "GET", "/"+path, nil)
				r.Header.Set("X-API-Key", key)
				w := httptest.NewRecorder()
				g.ServeHTTP(w, r)
				if w.Code != 200 {
					b.Fatal(w.Code, w.Body)
				}
			}
		})
	}
}
