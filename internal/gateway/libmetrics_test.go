package gateway_test

import (
	"strings"
	"testing"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/gateway"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// Response caches and breakers report by route, and only those of the
// current configuration.
func TestCacheAndBreakerMetrics(t *testing.T) {
	addr, _ := counting(t)
	reader := sdkmetric.NewManualReader()
	ins := telemetry.New(telemetry.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))))
	routes := func(name string) string {
		return `
clusters: [{name: web, endpoints: [{address: "` + addr + `"}]}]
routes:
  - name: ` + name + `
    cluster: web
    plugins:
      auth: {public: true}
      cache: {ttl: 1m}
      circuit_breaker: {failures: 1, cooldown: 1h}
`
	}
	g := apply(t, gateway.Options{Telemetry: ins}, routes("web"))
	serve(g, "GET", "/?Cache-Control=public")
	serve(g, "GET", "/?Cache-Control=public")
	serve(g, "GET", "/?code=503") // opens the breaker

	seen := func() map[string]float64 {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &rm); err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				add := func(attrs string, v float64) { out[m.Name+"{"+attrs+"}"] = v }
				switch d := m.Data.(type) {
				case metricdata.Sum[int64]:
					for _, p := range d.DataPoints {
						add(p.Attributes.Encoded(attribute.DefaultEncoder()), float64(p.Value))
					}
				case metricdata.Gauge[int64]:
					for _, p := range d.DataPoints {
						add(p.Attributes.Encoded(attribute.DefaultEncoder()), float64(p.Value))
					}
				}
			}
		}
		return out
	}
	got := seen()
	for k, want := range map[string]float64{
		"cache.requests{cache.name=web,cache.result=hit}":                      1,
		"resil.breaker.state{resil.breaker.state=open,resil.policy=web}":       1,
		"resil.breaker.transitions{resil.breaker.state=open,resil.policy=web}": 1,
	} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v; recorded %v", k, got[k], want, got)
		}
	}

	if err := g.Apply(decode(t, routes("api"))); err != nil {
		t.Fatal(err)
	}
	for k := range seen() {
		if strings.Contains(k, "=web") && !strings.HasPrefix(k, "resil.breaker.transitions") && !strings.HasPrefix(k, "http") &&
			!strings.HasPrefix(k, "quay.route.requests") {
			t.Errorf("%s still reported after the route was removed", k)
		}
	}
}
