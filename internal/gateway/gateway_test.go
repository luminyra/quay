package gateway_test

import (
	"crypto/x509"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/quay/internal/testbackend"
	"github.com/luminyra/resil"
	"github.com/luminyra/seal"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func decode(t testing.TB, doc string) *config.Config {
	t.Helper()
	cfg := new(config.Config)
	if err := config.Decode(toTOML(t, "listeners: [{name: p, address: \":0\"}]\nadmin: {disabled: true}\n"+doc), cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func serve(g http.Handler, method, target string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func upstream(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.Header.Write(w)
	}))
	t.Cleanup(s.Close)
	return s.Listener.Addr().String()
}

// A token signed by a key whose public half is in a file, forwarding turned
// off, and a span for the request.
func TestStaticKeysAndTracing(t *testing.T) {
	key, err := seal.GenerateKey("EdDSA")
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(key.Signer.Public())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	ring, _ := seal.NewKeyRing(key)
	signer, _ := seal.NewSigner(seal.SignerConfig{Issuer: "https://i.test", Keys: ring})
	token, err := signer.Sign(t.Context(), seal.Token{Subject: "bob", Audience: []string{"api"}})
	if err != nil {
		t.Fatal(err)
	}
	doc := `
auth:
  providers:
    - name: static
      forward_credential: false
      jwt: {issuer: "https://i.test", audience: [api], public_keys: [{kid: "` + key.ID + `", file: ` + file + `}]}
    - name: discovered
      jwt: {issuer: "https://i.test", audience: [api], oidc: true}
clusters: [{name: web, endpoints: [{address: "` + upstream(t) + `"}]}]
routes:
  - name: web
    cluster: web
    request_headers: {set: {x-added: yes-please}}
    plugins: {auth: {providers: [static]}}
  - name: oidc
    match: {prefix: /oidc}
    cluster: web
    plugins: {auth: {providers: [discovered]}}
`
	tp := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })
	g := gateway.New(gateway.Options{Logger: quiet(), Telemetry: telemetry.New(telemetry.WithTracerProvider(tp)), Trace: true})
	t.Cleanup(func() { _ = g.Close() })
	if res := serve(g, "GET", "/"); res.Code != http.StatusServiceUnavailable {
		t.Errorf("before Apply = %d", res.Code)
	}
	if err := g.Shutdown(t.Context()); err != nil {
		t.Error(err)
	}
	if err := g.Apply(decode(t, doc)); err != nil {
		t.Fatal(err)
	}
	res := serve(g, "GET", "/", "Authorization", "Bearer "+token)
	body := res.Body.String()
	for _, want := range []string{"Identity-Subject: bob", "Identity-Auth-Method: jwt", "X-Added: yes-please", "Traceparent: 00-"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %d %s", want, res.Code, body)
		}
	}
	if strings.Contains(body, "Authorization") {
		t.Errorf("credential forwarded: %s", body)
	}
	// The issuer cannot be reached, so credentials cannot be checked.
	if res := serve(g, "GET", "/oidc", "Authorization", "Bearer "+token); res.Code != http.StatusServiceUnavailable {
		t.Errorf("unreachable issuer = %d %s", res.Code, res.Body)
	}
}

// A transcoded request carries its trace to the gRPC backend.
func TestTranscodeTracing(t *testing.T) {
	backend, err := testbackend.Start("traced")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(backend.Close)
	tp := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })
	g := gateway.New(gateway.Options{Logger: quiet(), Telemetry: telemetry.New(telemetry.WithTracerProvider(tp)), Trace: true})
	t.Cleanup(func() { _ = g.Close() })
	if err := g.Apply(decode(t, `
clusters: [{name: echo, protocol: h2c, endpoints: [{address: "`+backend.Address+`"}]}]
routes:
  - name: echo
    match: {prefix: /v1}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}}
`)); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(g.Context(t.Context()), "GET", "/v1/echo/x", nil)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "traceparent=00-") {
		t.Errorf("GET = %d %s", w.Code, w.Body)
	}
}

func TestApplyKeepsPreviousOnError(t *testing.T) {
	g := gateway.New(gateway.Options{Logger: quiet(), Wait: -1})
	t.Cleanup(func() { _ = g.Close() })
	web := `clusters: [{name: web, endpoints: [{address: "` + upstream(t) + `"}]}]
routes: [{name: web, cluster: web, plugins: {auth: {public: true}}}]
`
	if err := g.Apply(decode(t, web)); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "missing")
	for _, bad := range []string{
		"clusters: []\nroutes: []\n",
		// The discoverer is configured but was not given to New.
		`discovery: {d: {dns: {}}}
clusters: [{name: other, discovery: {discoverer: d, service: s}}]
routes: [{name: r, cluster: other, transcode: null, plugins: {auth: {public: true}}}]
`,
		`discovery: {d: {dns: {}}}
clusters: [{name: other, protocol: h2c, discovery: {discoverer: d, service: s}}]
routes: [{name: r, cluster: other, transcode: {services: [a.B]}, plugins: {auth: {public: true}}}]
`,
		web + "auth: {providers: [{name: j, jwt: {issuer: i, audience: [a], public_keys: [{kid: k, file: " + ca + "}]}}]}\n",
		web + "auth: {providers: [{name: h, hmac: {keys: [{id: k, secret: short, subject: s}]}}]}\n",
		web + "auth: {providers: [{name: h, hmac: {keys: [{id: k, secret_file: " + ca + ", subject: s}]}}]}\n",
		web + "auth: {providers: [{name: j, jwt: {issuer: i, audience: [a], jwks_url: \"http://example.com/keys\"}}]}\n",
		"clusters: [{name: s, protocol: h2, server_name: x, endpoints: [{address: \"a:1\"}], upstream_tls: {cert_file: " + ca + ", key_file: " + ca + "}}]\nroutes: [{name: r, cluster: s, plugins: {auth: {public: true}}}]\n",
		strings.Replace(web, "cluster: web,", "cluster: web, transcode: {services: [a.B]},", 1),
	} {
		cfg := new(config.Config)
		if err := config.Decode(toTOML(t, "listeners: [{name: p, address: \":0\"}]\nadmin: {disabled: true}\n"+bad), cfg); err == nil {
			err = g.Apply(cfg)
			if err == nil {
				t.Errorf("accepted:\n%s", bad)
			}
		}
		if res := serve(g, "GET", "/"); res.Code != 200 {
			t.Fatalf("after a rejected config = %d", res.Code)
		}
	}
	if s := g.Status(); s.Generation != 1 || len(s.Clusters) != 1 {
		t.Errorf("status = %+v", s)
	}
	_ = g.Close()
	if err := g.Apply(decode(t, web)); err == nil {
		t.Error("Apply after Close succeeded")
	}
}

// Rejections reach gRPC clients as a status, whatever made them.
func TestGRPCRejections(t *testing.T) {
	shedder, err := resil.NewShedder(resil.ShedderConfig{Threshold: 1e-9, Interval: time.Millisecond, Decay: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(shedder.Close)
	g := gateway.New(gateway.Options{Logger: quiet(), Shedder: shedder})
	t.Cleanup(func() { _ = g.Close() })
	deadline := time.Now().Add(5 * time.Second)
	for shedder.Allow() && time.Now().Before(deadline) {
		for range 1_000_000 {
			_ = strconv.Itoa(12345)
		}
	}
	res := serve(g, "POST", "/a.B/C", "Content-Type", "application/grpc")
	if res.Code != 200 || res.Header().Get("Grpc-Status") != "14" {
		t.Errorf("shed = %d %v", res.Code, res.Header())
	}
	_, _ = io.Copy(io.Discard, res.Body)
}
