package gateway_test

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/seal"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// holding serves requests that last until release; begun tells of each.
func holding(t *testing.T) (address string, begun chan struct{}, release func()) {
	t.Helper()
	begun, done := make(chan struct{}, 100), make(chan struct{})
	release = sync.OnceFunc(func() { close(done) })
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		begun <- struct{}{}
		<-done
	}))
	t.Cleanup(func() { release(); s.Close() })
	return s.Listener.Addr().String(), begun, release
}

func ask(ctx context.Context, g http.Handler, path string, header ...string) int {
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	r.Header.Set(header[0], header[1])
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w.Code
}

func proxied() gateway.Options {
	return gateway.Options{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}} // httptest's client
}

// The networks of a home, and one next door.
var home = []string{"2001:db8:0:1::1", "2001:db8:0:2::1", "2001:db8:0:3::1", "2001:db8:0:4::1"}

const nextDoor = "2001:db8:0:100::1"

func TestLimitByNetwork(t *testing.T) {
	addr, _ := counting(t)
	const route = `
clusters: [{name: web, endpoints: [{address: "ADDR"}]}]
routes: [{name: web, match: {prefix: /}, cluster: web, plugins: {auth: {public: true}RATE}}]
`
	for name, doc := range map[string]string{
		"route":  strings.Replace(route, "RATE", ", rate_limit: {per_ip: {rate: 0.001, burst: 2}}", 1),
		"limits": "limits: {per_ip: {rate: 0.001, burst: 2}}" + strings.Replace(route, "RATE", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			g := apply(t, proxied(), strings.Replace(doc, "ADDR", addr, 1))
			ask := func(ip string) int { return serve(g, "GET", "/", "X-Forwarded-For", ip).Code }
			// One /64 does not use up what the /56 has, however often it asks.
			for i := range 20 {
				want := 200
				if i >= 2 {
					want = 429
				}
				if got := ask(home[0]); got != want {
					t.Fatalf("request %d: %d", i, got)
				}
			}
			for i, want := range []int{200, 200, 200, 200, 429} {
				if got := ask(home[1+i/2]); got != want {
					t.Fatalf("request %d of the others in the network: %d", i, got)
				}
			}
			for _, ip := range []string{nextDoor, "198.51.100.1", "198.51.100.2"} {
				if got := ask(ip); got != 200 {
					t.Fatalf("%s: %d", ip, got)
				}
			}
		})
	}
}

func TestMaxRequests(t *testing.T) {
	addr, begun, release := holding(t)
	reader := sdkmetric.NewManualReader()
	opts := proxied()
	opts.Telemetry = telemetry.New(telemetry.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))))
	doc := func(limits string) string {
		return "limits: " + limits + `
clusters: [{name: web, endpoints: [{address: "` + addr + `"}]}]
routes: [{name: web, match: {prefix: /web}, cluster: web, plugins: {auth: {public: true}}}]
`
	}
	g := apply(t, opts, doc("{max_requests: 8, max_requests_per_ip: 2}"))
	var wg sync.WaitGroup
	hold := func(ip string) {
		wg.Go(func() {
			if code := serve(g, "GET", "/web", "X-Forwarded-For", ip).Code; code != 200 {
				t.Errorf("%s: %d", ip, code)
				begun <- struct{}{}
			}
		})
		<-begun
	}
	refused := func(ip string, status int) {
		t.Helper()
		// One that is let in after all does not hang.
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if code := ask(ctx, g, "/web", "X-Forwarded-For", ip); code != status {
			t.Fatalf("%s: %d, want %d", ip, code, status)
		}
	}
	for _, ip := range home[:3] {
		hold(ip)
		hold(ip)
		refused(ip, 429)
	}
	refused(home[3], 429)
	// The answer of gRPC is a status, and paths without a route count, too.
	if w := serve(g, "POST", "/none", "X-Forwarded-For", home[3], "Content-Type", "application/grpc"); w.Header().Get("Grpc-Status") != "8" {
		t.Fatal(w.Code, w.Header())
	}
	hold(nextDoor)
	hold("198.51.100.1")
	refused("198.51.100.2", 503)
	// Those in progress count on under a new configuration.
	if err := g.Apply(decode(t, doc("{max_requests: 9}"))); err != nil {
		t.Fatal(err)
	}
	hold("198.51.100.1")
	refused("198.51.100.1", 503)
	release()
	wg.Wait()
	refused("198.51.100.1", 200)

	var got metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &got); err != nil {
		t.Fatal(err)
	}
	counted := int64(0)
	for _, scope := range got.ScopeMetrics {
		for _, m := range scope.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == "quay.limits.refusals" {
				counted = sum.DataPoints[0].Value
			}
		}
	}
	if counted != 7 {
		t.Errorf("%d refusals counted", counted)
	}
}

func TestMaxConcurrencyPerSubject(t *testing.T) {
	addr, begun, release := holding(t)
	var keys, records []string
	for range 2 {
		key, record, err := seal.GenerateAPIKey("k")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
		records = append(records, `{id: "`+record.ID+`", sha256: "`+hex.EncodeToString(record.Hash[:])+`", subject: s`+record.ID+`}`)
	}
	g := apply(t, gateway.Options{}, `
auth: {providers: [{name: keys, api_key: {prefix: k, keys: [`+strings.Join(records, ",")+`]}}]}
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes: [{name: web, match: {prefix: /}, cluster: web, plugins: {auth: {providers: [keys]}, max_concurrency: 3, max_concurrency_per_subject: 2}}]
`)
	var wg sync.WaitGroup
	ask := func(key string) int {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return ask(ctx, g, "/", "X-API-Key", key)
	}
	for _, key := range []string{keys[0], keys[0], keys[1]} {
		if key == keys[1] {
			// One caller cannot use up the route.
			if code := ask(keys[0]); code != 429 {
				t.Fatal(code)
			}
		}
		wg.Go(func() { ask(key) })
		select {
		case <-begun:
		case <-time.After(5 * time.Second):
			t.Fatal("not served")
		}
	}
	release()
	wg.Wait()
	if code := ask(keys[0]); code != 200 {
		t.Fatal(code)
	}
}
