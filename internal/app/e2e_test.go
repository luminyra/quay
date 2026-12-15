package app_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/testbackend"
	"github.com/luminyra/seal"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func clusters(backends ...*testbackend.Backend) string {
	s := "clusters:\n  - name: echo\n    protocol: h2c\n    health_check: {type: grpc, interval: 1s}\n    endpoints:\n"
	for _, b := range backends {
		s += "      - address: " + b.Address + "\n"
	}
	return s
}

func TestProxyGRPC(t *testing.T) {
	a, b := backend(t, "a"), backend(t, "b")
	q := start(t, base+clusters(a, b)+`
routes:
  - name: grpc
    match: {prefix: /test.v1.Echo}
    cluster: echo
    plugins: {auth: {public: true}}
  - name: health
    match: {prefix: /grpc.health.v1.Health}
    cluster: echo
    stream_timeout: 1m
    plugins: {auth: {public: true}}
`)
	conn := dial(t, q.addrs["public"].String(), nil)
	seen := map[string]bool{}
	for range 4 {
		name, headers, err := say(t, conn, "hi",
			"identity-subject", "mallory", "identity-roles", "admin", "identity-client-ip", "6.6.6.6",
			"x-quay-subject", "mallory", "x-custom", "kept")
		if err != nil {
			t.Fatal(err)
		}
		seen[name] = true
		if strings.Contains(headers, "mallory") || strings.Contains(headers, "admin") || strings.Contains(headers, "6.6.6.6") {
			t.Fatalf("spoofed identity reached the backend: %s", headers)
		}
		if !strings.Contains(headers, "x-custom=kept") || !strings.Contains(headers, "identity-client-ip=127.0.0.1") ||
			strings.Contains(headers, "identity-subject") || strings.Contains(headers, "x-quay-") {
			t.Fatalf("headers = %s", headers)
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Errorf("round robin used %v", seen)
	}
	// Naming an identity header in Connection must not make the proxy drop the
	// one quay sets.
	res := q.get("/nothing", "Connection", "Identity-Client-Ip, X-Quay-Subject")
	if res.status != http.StatusNotFound {
		t.Errorf("unmatched = %d", res.status)
	}

	// Server streaming: the health Watch stream passes through.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := healthpb.NewHealthClient(conn).Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := stream.Recv(); err != nil || first.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("watch = %v %v", first, err)
	}

	_, _, err = say(t, conn, "fail")
	if status.Code(err) != codes.Unavailable {
		t.Errorf("fail = %v", err)
	}
}

const transcodeRoute = `
routes:
  - name: api
    match: {prefix: /}
    cluster: echo
    timeout: 5s
    transcode: {services: [test.v1.Echo], grpc_web: true, grpc: true}
    plugins:
      auth: {public: true}
      cors: {allowed_origins: ["https://app.example.com"], allowed_methods: [GET, POST], allowed_headers: [content-type]}
`

func webFrame(t *testing.T, m proto.Message) string {
	t.Helper()
	data, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	frame := append([]byte{0}, binary.BigEndian.AppendUint32(nil, uint32(len(data)))...)
	return string(append(frame, data...))
}

func TestTranscode(t *testing.T) {
	a, b := backend(t, "a"), backend(t, "b")
	q := start(t, base+clusters(a, b)+transcodeRoute)

	seen := map[string]bool{}
	for range 4 {
		res := q.get("/v1/echo/hello", "Identity-Subject", "mallory", "Identity_Org", "evil", "X-Quay-Subject", "mallory")
		if res.status != 200 || !strings.Contains(res.body, `"text":"hello"`) || strings.Contains(res.body, "mallory") || strings.Contains(res.body, "evil") {
			t.Fatalf("GET = %d %s", res.status, res.body)
		}
		seen[strings.Split(strings.Split(res.body, `"backend":"`)[1], `"`)[0]] = true
	}
	if len(seen) != 2 {
		t.Errorf("transcoding did not balance: %v", seen)
	}
	res := do(t, client, "POST", q.url("/v1/echo"), `{"text":"posted"}`, "Content-Type", "application/json")
	if res.status != 200 || !strings.Contains(res.body, `"text":"posted"`) {
		t.Fatalf("POST = %d %s", res.status, res.body)
	}
	res = q.get("/v1/count/3")
	if res.status != 200 || strings.Count(res.body, "\n") != 3 {
		t.Fatalf("stream = %d %q", res.status, res.body)
	}
	if res = q.get("/v1/echo/fail"); res.status != http.StatusServiceUnavailable {
		t.Errorf("fail = %d %s", res.status, res.body)
	}

	// gRPC-Web, binary and text.
	body := webFrame(t, testbackend.Request("web"))
	res = do(t, client, "POST", q.url("/test.v1.Echo/Say"), body, "Content-Type", "application/grpc-web+proto")
	if res.status != 200 || !strings.Contains(res.body, "web") || !strings.Contains(res.body, "grpc-status: 0") {
		t.Fatalf("grpc-web = %d %q", res.status, res.body)
	}
	res = do(t, client, "POST", q.url("/test.v1.Echo/Say"), base64.StdEncoding.EncodeToString([]byte(body)), "Content-Type", "application/grpc-web-text")
	if res.status != 200 {
		t.Fatalf("grpc-web-text = %d %q", res.status, res.body)
	}

	// Native gRPC of a listed service passes through; others do not.
	conn := dial(t, q.addrs["public"].String(), nil)
	if _, _, err := say(t, conn, "native"); err != nil {
		t.Fatal(err)
	}
	_, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Errorf("unlisted service = %v", err)
	}

	// CORS preflight and a cross-origin request from an unlisted origin.
	res = do(t, client, "OPTIONS", q.url("/v1/echo"), "", "Origin", "https://app.example.com", "Access-Control-Request-Method", "POST")
	if res.status != http.StatusNoContent {
		t.Errorf("preflight = %d", res.status)
	}
	res = do(t, client, "POST", q.url("/v1/echo"), `{}`, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site", "Content-Type", "application/json")
	if res.status != http.StatusForbidden {
		t.Errorf("cross-site post = %d %s", res.status, res.body)
	}

	res = q.admin("GET", "/status")
	if !strings.Contains(res.body, `"loaded":true`) {
		t.Fatalf("status = %s", res.body)
	}
	// Naming an internal route does not reach it: the request is served like
	// any other, on the client's side of the transcoder.
	before := a.Calls.Load() + b.Calls.Load()
	res = do(t, client, "GET", q.url("/v1/echo/x"), "", "X-Quay-Route", internalHost("api"), "X_Quay_Route", internalHost("api"))
	if res.status != 200 || !strings.Contains(res.body, "x-forwarded-host="+q.addrs["public"].String()) || a.Calls.Load()+b.Calls.Load() != before+1 {
		t.Errorf("internal route header = %d %s", res.status, res.body)
	}
}

func TestDescriptorSet(t *testing.T) {
	a := backend(t, "a")
	data, err := proto.Marshal(testbackend.DescriptorSet())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "echo.binpb")
	write(t, file, string(data))
	config := base + clusters(a) + `
routes:
  - name: api
    cluster: echo
    transcode: {services: [test.v1.Echo], descriptor_set: ` + file + `}
    plugins: {auth: {public: true}}
`
	q := start(t, config)
	if res := q.get("/v1/echo/set"); res.status != 200 {
		t.Fatalf("GET = %d %s", res.status, res.body)
	}
	// A broken file rejects the reload and keeps serving.
	write(t, file, "not a descriptor set")
	if res := q.admin("POST", "/reload"); res.status != http.StatusUnprocessableEntity {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	if res := q.get("/v1/echo/still"); res.status != 200 {
		t.Fatalf("GET after bad reload = %d %s", res.status, res.body)
	}
	bad := strings.Replace(config, "test.v1.Echo]", "test.v1.Missing]", 1)
	write(t, file, string(data))
	if res := q.reload(bad); res.status != http.StatusUnprocessableEntity {
		t.Fatalf("unknown service = %d %s", res.status, res.body)
	}
}

type testCredentials struct {
	jwt, jwtOtherScope, apiKey string
	hmacSecret                 string
	config                     string
}

func newCredentials(t *testing.T) testCredentials {
	t.Helper()
	var c testCredentials
	key, err := seal.GenerateKey("EdDSA")
	if err != nil {
		t.Fatal(err)
	}
	ring, err := seal.NewKeyRing(key)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := seal.NewSigner(seal.SignerConfig{Issuer: "https://issuer.test", Keys: ring})
	if err != nil {
		t.Fatal(err)
	}
	sign := func(scope string) string {
		raw, err := signer.Sign(context.Background(), seal.Token{Subject: "alice", Tenant: "acme", Audience: []string{"api"}, Scopes: []string{scope}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	c.jwt, c.jwtOtherScope = sign("echo:read"), sign("other")
	jwks := httptestServer(t, ring.Handler(0))
	apiKey, record, err := seal.GenerateAPIKey("quay")
	if err != nil {
		t.Fatal(err)
	}
	c.apiKey = apiKey
	c.hmacSecret = strings.Repeat("s", 32)
	secretFile := filepath.Join(t.TempDir(), "hmac")
	write(t, secretFile, c.hmacSecret+"\n")
	c.config = fmt.Sprintf(`
auth:
  providers:
    - name: jwt
      jwt: {issuer: "https://issuer.test", audience: [api], jwks_url: %q}
    - name: keys
      api_key:
        prefix: quay
        bearer: true
        keys: [{id: %q, sha256: "%x", subject: partner, scopes: ["echo:read"]}]
    - name: signed
      hmac:
        keys: [{id: batch, secret_file: %q, subject: "batch-job", tenant: ops, scopes: ["echo:read"]}]
`, jwks, record.ID, record.Hash, secretFile)
	return c
}

func TestAuth(t *testing.T) {
	a := backend(t, "a")
	c := newCredentials(t)
	q := start(t, base+c.config+clusters(a)+`
routes:
  - name: api
    cluster: echo
    transcode: {services: [test.v1.Echo], grpc_web: true, grpc: true}
    plugins: {auth: {providers: [jwt, keys, signed], scopes: ["echo:read"]}}
`)
	conn := dial(t, q.addrs["public"].String(), nil)

	// Rejections never reach the backend.
	before := a.Calls.Load()
	for _, header := range [][]string{
		nil,
		{"Authorization", "Bearer nonsense"},
		{"X-API-Key", "quay_bad"},
		{"Identity-Subject", "alice"},
		{"X-Quay-Subject", "alice"},
	} {
		res := q.get("/v1/echo/no", header...)
		if res.status != http.StatusUnauthorized || res.header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%v = %d %s", header, res.status, res.body)
		}
	}
	if res := q.get("/v1/echo/no", "Authorization", "Bearer "+c.jwtOtherScope); res.status != http.StatusForbidden {
		t.Errorf("missing scope = %d", res.status)
	}
	if _, _, err := say(t, conn, "no"); status.Code(err) != codes.Unauthenticated {
		t.Errorf("native without credential = %v", err)
	}
	if _, _, err := say(t, conn, "no", "authorization", "Bearer "+c.jwtOtherScope); status.Code(err) != codes.PermissionDenied {
		t.Errorf("native without scope = %v", err)
	}
	res := do(t, client, "POST", q.url("/test.v1.Echo/Say"), webFrame(t, testbackend.Request("x")), "Content-Type", "application/grpc-web")
	if res.header.Get("Grpc-Status") != "16" {
		t.Errorf("grpc-web rejection = %d %v", res.status, res.header)
	}
	if got := a.Calls.Load(); got != before {
		t.Fatalf("%d rejected calls reached the backend", got-before)
	}

	// A JWT is forwarded; the identity is set.
	_, headers, err := say(t, conn, "yes", "authorization", "Bearer "+c.jwt, "identity-subject", "mallory", "x-api-key", "leftover")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"identity-subject=alice", "identity-org=acme", "identity-auth-method=jwt", "identity-scopes=echo:read",
		"identity-issuer=https://issuer.test", "identity-app=api", "identity-client-ip=127.0.0.1", "authorization=Bearer " + c.jwt} {
		if !strings.Contains(headers, want) {
			t.Errorf("missing %q in\n%s", want, headers)
		}
	}
	if strings.Contains(headers, "mallory") || strings.Contains(headers, "leftover") || strings.Contains(headers, "identity-signature") {
		t.Errorf("unverified headers reached the backend:\n%s", headers)
	}
	res = q.get("/v1/echo/yes", "Authorization", "Bearer "+c.jwt)
	if res.status != 200 || !strings.Contains(res.body, "identity-subject=alice") {
		t.Errorf("transcoded = %d %s", res.status, res.body)
	}

	// API keys are not forwarded, in either header.
	for _, header := range [][]string{{"X-API-Key", c.apiKey}, {"Authorization", "Bearer " + c.apiKey}} {
		res = q.get("/v1/echo/key", header...)
		if res.status != 200 || !strings.Contains(res.body, "identity-subject=partner") || !strings.Contains(res.body, "identity-auth-method=api_key") || strings.Contains(res.body, c.apiKey) {
			t.Errorf("api key = %d %s", res.status, res.body)
		}
	}

	// A signed request; a replay fails.
	req, _ := http.NewRequest("POST", q.url("/v1/echo"), strings.NewReader(`{"text":"signed"}`))
	req.Header.Set("Content-Type", "application/json")
	signer := &seal.HMACSigner{KeyID: "batch", Secret: []byte(c.hmacSecret), Nonce: true}
	if err := signer.Sign(req); err != nil {
		t.Fatal(err)
	}
	signature := req.Header.Get("Authorization")
	send := func() response {
		return do(t, client, "POST", q.url("/v1/echo"), `{"text":"signed"}`, "Content-Type", "application/json", "Authorization", signature)
	}
	if res = send(); res.status != 200 || !strings.Contains(res.body, "identity-subject=batch-job") || !strings.Contains(res.body, "identity-org=ops") ||
		!strings.Contains(res.body, "identity-auth-method=hmac") || strings.Contains(res.body, "Signature") {
		t.Errorf("signed = %d %s", res.status, res.body)
	}
	if res = send(); res.status != http.StatusUnauthorized {
		t.Errorf("replay = %d", res.status)
	}
	// The nonce is still known after a reload.
	if res = q.admin("POST", "/reload"); res.status != 200 {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	if res = send(); res.status != http.StatusUnauthorized {
		t.Errorf("replay after reload = %d", res.status)
	}
}

func TestRateLimit(t *testing.T) {
	a := backend(t, "a")
	c := newCredentials(t)
	config := base + c.config + clusters(a) + `
trusted_proxies: [127.0.0.1]
routes:
  - name: global
    match: {path: /v1/echo/global}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}, rate_limit: {global: {rate: 1, per: 1h, burst: 2}}}
  - name: ip
    match: {path: /v1/echo/ip}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}, rate_limit: {per_ip: {rate: 1, per: 1h}}}
  - name: subject
    match: {path: /v1/echo/subject}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {providers: [jwt, keys]}, rate_limit: {per_subject: {rate: 1, per: 1h}}}
  - name: grpc
    match: {prefix: /test.v1.Echo}
    cluster: echo
    plugins: {auth: {public: true}, rate_limit: {global: {rate: 1, per: 1h}}}
`
	q := start(t, config)
	expect := func(want int, path string, header ...string) {
		t.Helper()
		if res := q.get(path, header...); res.status != want {
			t.Errorf("%s %v = %d, want %d: %s", path, header, res.status, want, res.body)
		}
	}
	expect(200, "/v1/echo/global")
	expect(200, "/v1/echo/global")
	expect(429, "/v1/echo/global")
	expect(200, "/v1/echo/ip", "X-Forwarded-For", "10.0.0.1")
	expect(429, "/v1/echo/ip", "X-Forwarded-For", "10.0.0.1")
	expect(200, "/v1/echo/ip", "X-Forwarded-For", "10.0.0.2")
	expect(200, "/v1/echo/ip", "X-Forwarded-For", "2001:db8::1")
	expect(429, "/v1/echo/ip", "X-Forwarded-For", "2001:db8::2") // the same /64
	expect(200, "/v1/echo/subject", "Authorization", "Bearer "+c.jwt)
	expect(429, "/v1/echo/subject", "Authorization", "Bearer "+c.jwt)
	expect(200, "/v1/echo/subject", "X-API-Key", c.apiKey)

	conn := dial(t, q.addrs["public"].String(), nil)
	if _, _, err := say(t, conn, "1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := say(t, conn, "2"); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("limited gRPC = %v", err)
	}

	// A reload keeps the buckets of unchanged rules and renews changed ones.
	changed := strings.Replace(config, "burst: 2", "burst: 3", 1)
	if res := q.reload(changed); res.status != 200 {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	expect(200, "/v1/echo/global")
	expect(429, "/v1/echo/ip", "X-Forwarded-For", "10.0.0.1")
	expect(429, "/v1/echo/subject", "Authorization", "Bearer "+c.jwt)
}

func TestConcurrencyLimit(t *testing.T) {
	a := backend(t, "a")
	q := start(t, base+clusters(a)+`
routes:
  - name: api
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}, max_concurrency: 1}
`)
	var wg sync.WaitGroup
	var rejected atomic.Int64
	for range 4 {
		wg.Go(func() {
			if q.get("/v1/echo/sleep").status == http.StatusServiceUnavailable {
				rejected.Add(1)
			}
		})
	}
	wg.Wait()
	if rejected.Load() == 0 {
		t.Error("no request was rejected")
	}
}

func TestReload(t *testing.T) {
	a, b := backend(t, "a"), backend(t, "b")
	config := func(backend *testbackend.Backend, extra string) string {
		return base + clusters(backend) + `
routes:
  - name: api
    match: {prefix: /v1}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}}
  - name: grpc
    match: {prefix: /test.v1.Echo}
    cluster: echo
    plugins: {auth: {public: true}}
` + extra
	}
	q := start(t, config(a, ""))

	// Traffic continues through many reloads without a failure.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var calls, failures atomic.Int64
	conn := dial(t, q.addrs["public"].String(), nil)
	for i := range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				calls.Add(1)
				if i%2 == 0 {
					if _, _, err := say(t, conn, "x"); err != nil {
						failures.Add(1)
						t.Log(err)
					}
				} else if res := q.get("/v1/echo/x"); res.status != 200 {
					failures.Add(1)
					t.Log(res.status, res.body)
				}
			}
		})
	}
	extra := `
  - name: extra
    match: {path: /extra}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}}
`
	reload := func(i int) {
		t.Helper()
		backend, more := a, ""
		if i%2 == 1 {
			backend, more = b, extra
		}
		c := config(backend, more)
		if i%4 >= 2 {
			// Change the transcoder's settings as well.
			c = strings.Replace(c, "services: [test.v1.Echo]}", "services: [test.v1.Echo], grpc_web: true}", 1)
		}
		if res := q.reload(c); res.status != 200 {
			t.Fatalf("reload %d = %d %s", i, res.status, res.body)
		}
	}
	for i := range 8 {
		reload(i)
	}
	time.Sleep(200 * time.Millisecond)
	goroutines := runtime.NumGoroutine()
	for i := range 24 {
		reload(i)
	}
	close(stop)
	wg.Wait()
	if failures.Load() > 0 {
		t.Errorf("%d of %d calls failed during reloads", failures.Load(), calls.Load())
	}
	reload(0)
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > goroutines+10 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > goroutines+10 {
		buf := make([]byte, 1<<20)
		t.Errorf("goroutines grew from %d to %d\n%s", goroutines, n, buf[:runtime.Stack(buf, true)])
	}

	// An invalid configuration keeps the old one.
	for _, bad := range []string{
		"nonsense = [",
		toTOML(t, strings.Replace(config(b, ""), "auth: {public: true}", "atuh: {public: true}", 1)),
		toTOML(t, strings.Replace(config(b, ""), "plugins: {auth: {public: true}}", "plugins: {max_concurrency: 1}", 1)),
		toTOML(t, strings.Replace(config(b, ""), "cluster: echo\n    transcode", "cluster: nowhere\n    transcode", 1)),
	} {
		if res := q.reloadTOML(bad); res.status != http.StatusUnprocessableEntity {
			t.Errorf("bad config accepted: %d %s", res.status, res.body)
		}
		if res := q.get("/v1/echo/x"); res.status != 200 || !strings.Contains(res.body, `"backend":"a"`) {
			t.Fatalf("after bad config: %d %s", res.status, res.body)
		}
	}
	if res := q.admin("GET", "/status"); !strings.Contains(res.body, "reload_error") {
		t.Errorf("status = %s", res.body)
	}

	// Listeners keep their address until a restart.
	moved := strings.Replace(config(b, ""), "address: 127.0.0.1:0", "address: 127.0.0.1:1", 1)
	if res := q.reload(moved); res.status != 200 {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	if res := q.get("/v1/echo/x"); !strings.Contains(res.body, `"backend":"b"`) {
		t.Errorf("after move: %s", res.body)
	}
	if !strings.Contains(q.log.String(), "needs a restart") {
		t.Error("no restart notice")
	}

	// The file is watched, and SIGHUP reloads.
	write(t, q.config, toTOML(t, config(a, ""))+"# edited\n")
	waitFor(t, func() bool { return strings.Contains(q.get("/v1/echo/x").body, `"backend":"a"`) })
	sighup(t)
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAdmin(t *testing.T) {
	a := backend(t, "a")
	c := newCredentials(t)
	q := start(t, base+c.config+clusters(a)+`
routes:
  - name: api
    cluster: echo
    request_headers: {set: {x-api-token: "${TOKEN}"}}
    plugins: {auth: {providers: [keys]}}
`, map[string]string{"TOKEN": "super-secret"})
	q.get("/x", "X-API-Key", c.apiKey)
	q.get("/x?token=leak", "X-API-Key", c.apiKey)
	for _, path := range []string{"/livez", "/readyz", "/metrics", "/status", "/config"} {
		if res := q.admin("GET", path); res.status != 200 {
			t.Errorf("%s = %d %s", path, res.status, res.body)
		}
	}
	metrics := q.admin("GET", "/metrics").body
	for _, want := range []string{"http_server_request_duration_seconds_count", `http_route="api"`} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics lack %s:\n%s", want, metrics)
		}
	}
	cfg := q.admin("GET", "/config").body
	if strings.Contains(cfg, "null") {
		t.Error("the effective configuration holds null values")
	}
	if strings.Contains(cfg, "super-secret") || !strings.Contains(cfg, `name = "api"`) || !strings.Contains(cfg, "***") {
		t.Errorf("config:\n%s", cfg)
	}
	if strings.Contains(q.log.String(), "leak") {
		t.Error("a token in the query reached the log")
	}
	if res := q.admin("GET", "/config", "Host", "attacker.example"); res.status != http.StatusForbidden {
		t.Errorf("rebinding = %d", res.status)
	}
	if res := q.admin("POST", "/reload", "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"); res.status != http.StatusForbidden {
		t.Errorf("cross-site reload = %d", res.status)
	}
}

// A canary rule of a transcode route reaches its internal calls, and native
// gRPC calls it passes through.
func TestTranscodeCanary(t *testing.T) {
	a, b := backend(t, "a"), backend(t, "b")
	q := start(t, base+clusters(a)+`
  - name: echo-beta
    protocol: h2c
    endpoints: [{address: "`+b.Address+`"}]
routes:
  - name: api
    match: {prefix: /}
    cluster: echo
    timeout: 5s
    transcode: {services: [test.v1.Echo], grpc: true}
    canary: [{cluster: echo-beta, when: {headers: [{name: X-Canary, value: "1"}]}}]
    plugins: {auth: {public: true}}
`)
	backendOf := func(res response) string {
		t.Helper()
		if res.status != 200 || !strings.Contains(res.body, `"backend":"`) {
			t.Fatalf("GET = %d %s", res.status, res.body)
		}
		return strings.Split(strings.Split(res.body, `"backend":"`)[1], `"`)[0]
	}
	for range 3 {
		if got := backendOf(q.get("/v1/echo/hi")); got != "a" {
			t.Errorf("without the header: %s", got)
		}
		if got := backendOf(q.get("/v1/echo/hi", "X-Canary", "1")); got != "b" {
			t.Errorf("with the header: %s", got)
		}
	}
	if res := q.get("/v1/count/3", "X-Canary", "1"); res.status != 200 || strings.Count(res.body, "\n") != 3 {
		t.Errorf("stream = %d %q", res.status, res.body)
	}
	conn := dial(t, q.addrs["public"].String(), nil)
	for md, want := range map[string]string{"0": "a", "1": "b"} {
		if name, _, err := say(t, conn, "native", "x-canary", md); err != nil || name != want {
			t.Errorf("native gRPC with x-canary %s: %s %v", md, name, err)
		}
	}
	if log := q.log.String(); !strings.Contains(log, "echo-beta") || !strings.Contains(log, "rollout") {
		t.Errorf("the access log does not tell the canary:\n%s", log)
	}
}
