package gateway_test

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/quay/internal/testbackend"
	"github.com/luminyra/resil"
	"github.com/luminyra/seal"
)

func apply(t *testing.T, opts gateway.Options, doc string) *gateway.Gateway {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = quiet()
	}
	g := gateway.New(opts)
	t.Cleanup(func() { _ = g.Close() })
	if err := g.Apply(decode(t, doc)); err != nil {
		t.Fatal(err)
	}
	return g
}

// counting serves a numbered body, shaped by the query.
func counting(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	n := new(atomic.Int64)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for _, name := range []string{"Cache-Control", "Set-Cookie", "Vary", "Content-Type"} {
			if v := q.Get(name); v != "" {
				w.Header().Set(name, v)
			}
		}
		call := n.Add(1)
		if code, _ := strconv.Atoi(q.Get("code")); code != 0 {
			w.WriteHeader(code)
		}
		_, _ = io.WriteString(w, strconv.FormatInt(call, 10)+strings.Repeat(".", len(q.Get("pad"))))
	}))
	t.Cleanup(s.Close)
	return s.Listener.Addr().String(), n
}

func TestResponseCache(t *testing.T) {
	addr, _ := counting(t)
	alice, aliceRecord, err := seal.GenerateAPIKey("k")
	if err != nil {
		t.Fatal(err)
	}
	bob, bobRecord, _ := seal.GenerateAPIKey("k")
	key := func(r seal.APIKey, subject string) string {
		return `{id: "` + r.ID + `", sha256: "` + hex.EncodeToString(r.Hash[:]) + `", subject: ` + subject + `}`
	}
	g := apply(t, gateway.Options{}, `
auth: {providers: [{name: keys, api_key: {prefix: k, keys: [`+key(aliceRecord, "alice")+`, `+key(bobRecord, "bob")+`]}}]}
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes:
  - name: open
    match: {prefix: /open}
    cluster: web
    plugins:
      auth: {public: true}
      cache: {ttl: 1m, max_body_bytes: 16, vary: [x-tenant]}
      cors: {allowed_origins: ["https://a.test", "https://b.test"]}
  - name: own
    match: {prefix: /own}
    cluster: web
    plugins: {auth: {providers: [keys]}, cache: {ttl: 1m}}
`)
	body := func(target string, header ...string) string {
		t.Helper()
		return serve(g, "GET", target, header...).Body.String()
	}
	same := func(target string, header ...string) bool {
		t.Helper()
		return body(target, header...) == body(target, header...)
	}

	for name, target := range map[string]string{
		"public":           "/open/a?Cache-Control=public",
		"s-maxage wins":    "/open/c?Cache-Control=max-age%3D0,s-maxage%3D60",
		"vary in the key":  "/open/d?Cache-Control=public&Vary=Accept-Encoding",
		"the largest body": "/open/e?Cache-Control=public&pad=" + strings.Repeat("x", 15),
	} {
		if !same(target) {
			t.Errorf("%s: not cached", name)
		}
	}
	for name, target := range map[string]string{
		"plain": "/open/a", "max-age": "/open/b?Cache-Control=max-age%3D60", "private": "/open/f?Cache-Control=private,public",
		"no-store":     "/open/g?Cache-Control=no-store",
		"expired":      "/open/h?Cache-Control=max-age%3D0",
		"cookie":       "/open/i?Set-Cookie=a%3Db",
		"error":        "/open/j?code=500",
		"not found":    "/open/k?code=404",
		"unknown vary": "/open/l?Vary=X-Other",
		"vary all":     "/open/m?Vary=*",
		"event stream": "/open/n?Content-Type=text/event-stream",
		"too large":    "/open/o?pad=" + strings.Repeat("x", 17),
		"bad max-age":  "/open/p?Cache-Control=max-age%3Dsoon",
	} {
		if same(target) {
			t.Errorf("%s: cached", name)
		}
	}
	for name, header := range map[string][]string{
		"cookie":        {"Cookie", "session=1"},
		"authorization": {"Authorization", "Bearer x"},
		"no-cache":      {"Cache-Control", "no-cache"},
		"range":         {"Range", "bytes=0-1"},
		"conditional":   {"If-None-Match", `"x"`},
	} {
		if same("/open/q", header...) {
			t.Errorf("request with %s: served from the cache", name)
		}
	}

	if body("/open/v", "X-Tenant", "1") == body("/open/v", "X-Tenant", "2") {
		t.Error("a header listed in vary is not part of the key")
	}
	if body("/open/w?x=1") == body("/open/w?x=2") {
		t.Error("the query is not part of the key")
	}

	a, b := body("/own/x", "X-API-Key", alice), body("/own/x", "X-API-Key", bob)
	if a == b {
		t.Error("two subjects share an entry")
	}
	if body("/own/x", "X-API-Key", alice) != a {
		t.Error("an authenticated response was not cached")
	}
	if w := serve(g, "GET", "/own/x"); w.Code != http.StatusUnauthorized {
		t.Errorf("a cached response bypassed authentication: %d", w.Code)
	}

	// A hit keeps the CORS headers of its own request.
	first := serve(g, "GET", "/open/cors?Cache-Control=public", "Origin", "https://a.test")
	hit := serve(g, "GET", "/open/cors?Cache-Control=public", "Origin", "https://b.test")
	if hit.Header().Get("X-Quay-Cache") != "hit" || hit.Body.String() != first.Body.String() || hit.Header().Get("Age") == "" {
		t.Fatalf("not a hit: %v %q", hit.Header(), hit.Body)
	}
	if got := hit.Header().Values("Access-Control-Allow-Origin"); len(got) != 1 || got[0] != "https://b.test" {
		t.Errorf("Access-Control-Allow-Origin = %q", got)
	}
}

func TestCircuitBreaker(t *testing.T) {
	addr, calls := counting(t)
	g := apply(t, gateway.Options{}, `
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes:
  - name: web
    cluster: web
    plugins:
      auth: {public: true}
      circuit_breaker: {failures: 3, cooldown: 1h}
`)
	for range 5 {
		serve(g, "GET", "/?code=404") // the caller's mistake
	}
	for range 3 {
		if w := serve(g, "GET", "/?code=503"); w.Code != 503 {
			t.Fatal(w.Code)
		}
	}
	before := calls.Load()
	w := serve(g, "GET", "/", "Accept-Language", "zh-CN")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "上游服务异常") || calls.Load() != before {
		t.Errorf("open breaker: %d %s, %d calls", w.Code, w.Body, calls.Load()-before)
	}
	if after, _ := strconv.Atoi(w.Header().Get("Retry-After")); after < 3590 || after > 3600 {
		t.Errorf("Retry-After %q, want what is left of the hour", w.Header().Get("Retry-After"))
	}
}

// A client that leaves in the middle of a response, which aborts it with a
// panic, does not open the breaker for the others; an upstream that breaks
// off does.
func TestCircuitBreakerAbortedResponse(t *testing.T) {
	ended := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream":
			_, _ = io.WriteString(w, "first")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			ended <- struct{}{}
		case "/broken":
			_, _ = io.WriteString(w, "first")
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}
	}))
	defer upstream.Close()
	g := apply(t, gateway.Options{}, `
clusters: [{name: web, endpoints: [{address: "`+upstream.Listener.Addr().String()+`"}]}]
routes:
  - name: web
    cluster: web
    plugins:
      auth: {public: true}
      circuit_breaker: {failures: 1, cooldown: 1h}
`)
	left := make(chan struct{}, 1)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			defer func() { left <- struct{}{} }()
		}
		g.ServeHTTP(w, r)
	}))
	defer front.Close()
	get := func(ctx context.Context, path string) *http.Response {
		t.Helper()
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, front.URL+path, nil)
		res, err := front.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	ctx, leave := context.WithCancel(t.Context())
	res := get(ctx, "/stream")
	leave()
	_ = res.Body.Close()
	<-ended
	<-left
	res = get(t.Context(), "/")
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("after a client left: %d", res.StatusCode)
	}

	res = get(t.Context(), "/broken")
	if _, err := io.ReadAll(res.Body); err == nil {
		t.Fatal("the broken response ended cleanly")
	}
	_ = res.Body.Close()
	res = get(t.Context(), "/")
	_ = res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("after the upstream broke off: %d", res.StatusCode)
	}
}

func TestSharedGlobalAndSubjectLimits(t *testing.T) {
	addr, _ := counting(t)
	key, record, err := seal.GenerateAPIKey("k")
	if err != nil {
		t.Fatal(err)
	}
	g := apply(t, gateway.Options{Counters: resil.NewMemoryCounterStore()}, `
shared_store: {nats: {url: "nats://unused:4222"}}
auth: {providers: [{name: keys, api_key: {prefix: k, keys: [{id: "`+record.ID+`", sha256: "`+hex.EncodeToString(record.Hash[:])+`", subject: s}]}}]}
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes:
  - name: all
    match: {prefix: /all}
    cluster: web
    plugins: {auth: {public: true}, rate_limit: {global: {rate: 1, per: 1h, shared: true}}}
  - name: own
    match: {prefix: /own}
    cluster: web
    plugins: {auth: {providers: [keys]}, rate_limit: {per_subject: {rate: 1, per: 1h, shared: true}}}
`)
	for _, path := range []string{"/all", "/own"} {
		first := serve(g, "GET", path, "X-API-Key", key).Code
		second := serve(g, "GET", path, "X-API-Key", key).Code
		if first != 200 || second != 429 {
			t.Errorf("%s: %d then %d", path, first, second)
		}
	}
}

// Two gateways with one store enforce one limit between them.
func TestSharedLimit(t *testing.T) {
	addr, _ := counting(t)
	doc := `
shared_store: {nats: {url: "nats://unused:4222"}}
clusters: [{name: web, endpoints: [{address: "` + addr + `"}]}]
routes:
  - name: web
    cluster: web
    plugins:
      auth: {public: true}
      rate_limit: {per_ip: {rate: 4, per: 1h, shared: true}}
`
	store := resil.NewMemoryCounterStore()
	a := apply(t, gateway.Options{Counters: store}, doc)
	b := apply(t, gateway.Options{Counters: store}, doc)
	var codes []int
	for i := range 6 {
		codes = append(codes, serve([]http.Handler{a, b}[i%2], "GET", "/").Code)
	}
	want := []int{200, 200, 200, 200, 429, 429}
	for i := range want {
		if codes[i] != want[i] {
			t.Fatalf("codes = %v", codes)
		}
	}

	g := gateway.New(gateway.Options{Logger: quiet()})
	defer g.Close()
	if err := g.Apply(decode(t, doc)); err == nil {
		t.Error("a shared limit was accepted without a store")
	}
}

func TestSharedLimitValidation(t *testing.T) {
	route := func(store, limit string) string {
		return store + `
clusters: [{name: web, endpoints: [{address: "127.0.0.1:1"}]}]
routes:
  - name: web
    cluster: web
    plugins: {auth: {public: true}, rate_limit: {global: ` + limit + `}}
`
	}
	const store = `shared_store: {nats: {url: "nats://x:4222"}}`
	for name, doc := range map[string]string{
		"no store":   route("", "{rate: 1, shared: true}"),
		"fraction":   route(store, "{rate: 1.5, shared: true}"),
		"burst":      route(store, "{rate: 1, burst: 2, shared: true}"),
		"long per":   route(store, "{rate: 1, per: 2h, shared: true}"),
		"short per":  route(store, "{rate: 1, per: 1us, shared: true}"),
		"no url":     route("shared_store: {nats: {}}", "{rate: 1, shared: true}"),
		"host alone": route("shared_store: {nats: {url: nats}}", "{rate: 1, shared: true}"),
		"no backend": route("shared_store: {}", "{rate: 1, shared: true}"),
	} {
		if err := decode(t, doc).Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := decode(t, route(store, "{rate: 5, shared: true}")).Validate(); err != nil {
		t.Error(err)
	}
}

// What one address is refused does not count for the route as a whole, or it
// would keep everybody else out.
func TestLimitByAddressBeforeGlobal(t *testing.T) {
	addr, _ := counting(t)
	g := apply(t, gateway.Options{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}, `
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes:
  - name: ws
    cluster: web
    plugins: {auth: {public: true}, rate_limit: {global: {rate: 1, per: 1h, burst: 10}, per_ip: {rate: 1, per: 1h, burst: 5}}}
`)
	from := func(ip string) int { return serve(g, "GET", "/", "X-Forwarded-For", ip).Code } // httptest's peer is 192.0.2.1
	got := map[int]int{}
	for range 100 {
		got[from("203.0.113.1")]++
	}
	if got[200] != 5 || got[429] != 95 {
		t.Fatalf("one address: %v", got)
	}
	for i := range 5 {
		if code := from("203.0.113.2"); code != 200 {
			t.Fatalf("another address, request %d: %d", i, code)
		}
	}
	if code := from("203.0.113.3"); code != 429 {
		t.Fatalf("beyond the limit of the route: %d", code)
	}
}

// The headers that a client names in Connection are gone before the policies,
// so that the cache never keeps an answer under a header the backend did not
// get. What a trusted proxy says of the client stays.
func TestConnectionHeaders(t *testing.T) {
	g := apply(t, gateway.Options{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}, `
clusters: [{name: web, endpoints: [{address: "`+echoTenant(t)+`"}]}]
routes: [{name: web, cluster: web, plugins: {auth: {public: true}, cache: {ttl: 1m, vary: [x-tenant]}}}]
`)
	if got := serve(g, "GET", "/", "X-Tenant", "a", "Connection", "x-tenant").Body.String(); got != "tenant=" {
		t.Errorf("named in Connection: %q", got)
	}
	if got := serve(g, "GET", "/", "X-Tenant", "a").Body.String(); got != "tenant=a" {
		t.Errorf("after it: %q", got)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-For", "198.51.100.7")
	r.Header.Set("Connection", "X-Forwarded-For")
	g.ServeHTTP(httptest.NewRecorder(), r)
	if got := g.ClientIP(r); got != "198.51.100.7" {
		t.Errorf("client address %s", got)
	}
}

func echoTenant(t *testing.T) string {
	address, _ := backend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public")
		_, _ = io.WriteString(w, "tenant="+r.Header.Get("X-Tenant"))
	})
	return address
}

// The breaker leaves out what the client caused: a deadline of its own, a slow
// body, a request that cannot be passed on. It still counts an upstream that
// hangs or says too early that it was too late.
func TestCircuitBreakerIgnoresTheClient(t *testing.T) {
	address, _ := backend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/hang":
			<-r.Context().Done()
		case "/late":
			if r.Header.Get("Grpc-Timeout") == "1S" {
				time.Sleep(700 * time.Millisecond)
			}
			w.Header().Set("Content-Type", "application/grpc")
			w.Header().Set("Grpc-Status", "4")
		}
	})
	start := func(t *testing.T) string {
		return front(t, `
clusters: [{name: web, endpoints: [{address: "`+address+`"}]}]
routes:
  - name: web
    cluster: web
    timeout: 300ms
    stream_timeout: 2s
    plugins: {auth: {public: true}, circuit_breaker: {failures: 1, cooldown: 1h}}
`)
	}
	for _, tc := range []struct {
		name, path string
		header     []string
		body       bool // left unfinished
		opens      bool
	}{
		{"client's gRPC deadline", "/hang", []string{"Content-Type", "application/grpc", "Grpc-Timeout", "1n"}, false, false},
		{"upstream at the client's deadline", "/late", []string{"Content-Type", "application/grpc", "Grpc-Timeout", "1S"}, false, false},
		{"slow body", "/", nil, true, false},
		{"invalid trailer name", "/", []string{"Trailer", "a b", "Transfer-Encoding", "chunked"}, false, false},
		{"upstream long before the client's deadline", "/late", []string{"Content-Type", "application/grpc", "Grpc-Timeout", "1H"}, false, true},
		{"quiet stream", "/hang", []string{"Content-Type", "application/grpc", "Grpc-Timeout", "1H"}, false, false},
		{"upstream's own deadline", "/late", []string{"Content-Type", "application/grpc"}, false, true},
		{"upstream hangs", "/hang", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := start(t)
			c := dial(t, host)
			c.send("POST %s HTTP/1.1\r\nHost: a\r\n", tc.path)
			for i := 0; i < len(tc.header); i += 2 {
				c.send("%s: %s\r\n", tc.header[i], tc.header[i+1])
			}
			switch {
			case tc.body:
				c.send("Content-Length: 20000\r\n\r\nx")
			case slices.Contains(tc.header, "chunked"):
				c.send("\r\n0\r\n\r\n")
			default:
				c.send("Content-Length: 0\r\n\r\n")
			}
			first := c.answer()
			_ = first.Body.Close()
			res, err := http.Get("http://" + host + "/")
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if open := res.StatusCode == http.StatusServiceUnavailable; open != tc.opens {
				t.Errorf("answered %s, then %s", first.Status, res.Status)
			}
		})
	}
}

// The same for a route that turns HTTP into gRPC calls, whose deadlines are
// quay's towards the backend.
func TestCircuitBreakerTranscoded(t *testing.T) {
	b, err := testbackend.Start("b")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	for _, tc := range []struct {
		name, header string
		pause        time.Duration
		opens        bool
	}{
		{"client's deadline", "Grpc-Timeout: 20m\r\n", 0, false},
		{"client's deadline beyond the route's", "Grpc-Timeout: 1H\r\n", 0, true},
		{"slow body", "", 400 * time.Millisecond, false},
		{"upstream hangs", "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := front(t, `
clusters: [{name: echo, protocol: h2c, endpoints: [{address: "`+b.Address+`"}]}]
routes:
  - name: echo
    cluster: echo
    timeout: 600ms
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}, circuit_breaker: {failures: 1, cooldown: 1h}}
`)
			body := `{"text":"hang"}` + strings.Repeat(" ", 20000)
			c := dial(t, host)
			c.send("POST /v1/echo HTTP/1.1\r\nHost: a\r\nContent-Type: application/json\r\nContent-Length: %d\r\n%s\r\n%s", len(body), tc.header, body[:len(body)-1])
			time.Sleep(tc.pause)
			c.send(" ")
			first := c.answer()
			_ = first.Body.Close()
			if first.StatusCode != http.StatusGatewayTimeout {
				t.Errorf("answered %s", first.Status)
			}
			res, err := http.Get("http://" + host + "/v1/echo/hi")
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if open := res.StatusCode == http.StatusServiceUnavailable; open != tc.opens {
				t.Errorf("answered %s, then %s", first.Status, res.Status)
			}
		})
	}
}
