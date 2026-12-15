package gateway_test

import (
	"bufio"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/seal"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// named serves its name and the path it was asked for; /events streams
// three events.
func named(t *testing.T, name string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			w.Header().Set("Content-Type", "text/event-stream")
			for i := range 3 {
				_, _ = fmt.Fprintf(w, "data: %s %d\n\n", name, i)
				w.(http.Flusher).Flush()
			}
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=60")
		_, _ = io.WriteString(w, name+" "+r.URL.Path)
	}))
	t.Cleanup(s.Close)
	return s.Listener.Addr().String()
}

// tokens signs ward-like tokens that a jwt provider with the returned
// settings accepts.
func tokens(t *testing.T) (provider string, sign func(subject string, extra map[string]any) string) {
	t.Helper()
	key, err := seal.GenerateKey("EdDSA")
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(key.Signer.Public())
	file := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	ring, _ := seal.NewKeyRing(key)
	signer, _ := seal.NewSigner(seal.SignerConfig{Issuer: "https://i.test", Keys: ring})
	provider = `{name: users, jwt: {issuer: "https://i.test", audience: [app], public_keys: [{kid: "` + key.ID + `", file: ` + file + `}]}}`
	return provider, func(subject string, extra map[string]any) string {
		token, err := signer.Sign(t.Context(), seal.Token{Subject: subject, Audience: []string{"app"}, Extra: extra})
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
}

func rolloutConfig(users, agentKey, weights, canary string, addrs map[string]string) string {
	return `
auth: {providers: [` + users + `, {name: agents, api_key: {prefix: k, keys: [` + agentKey + `]}}]}
clusters:
  - {name: stable, endpoints: [{address: "` + addrs["stable"] + `"}]}
  - {name: next, endpoints: [{address: "` + addrs["next"] + `"}]}
  - {name: beta, endpoints: [{address: "` + addrs["beta"] + `"}]}
routes:
  - name: app
    match: {prefix: /app}
    rewrite: {prefix: /v1}
    split: ` + weights + `
    split_by: {identity: subject}
    canary: ` + canary + `
    plugins: {auth: {providers: [users, agents]}}
  - name: open
    match: {prefix: /open}
    split: [{cluster: stable, weight: 50}, {cluster: next, weight: 50}]
    split_by: {identity: subject}
    canary: [{cluster: beta, when: {headers: [{name: X-Canary, value: "1"}, {name: X-Tier, prefix: beta-}]}}]
    plugins: {auth: {public: true}, cache: {ttl: 1m}}
`
}

const canaryRules = `
      - {cluster: beta, when: {roles: [beta, alpha]}}
      - {cluster: beta, when: {auth_methods: [api_key]}}
      - {cluster: next, when: {orgs: [acme], platforms: [ios]}}
      - {cluster: next, when: {subjects: [vip], headers: [{name: X-Try}]}}`

func TestRollout(t *testing.T) {
	addrs := map[string]string{}
	for _, name := range []string{"stable", "next", "beta"} {
		addrs[name] = named(t, name)
	}
	users, sign := tokens(t)
	agent, record, err := seal.GenerateAPIKey("k")
	if err != nil {
		t.Fatal(err)
	}
	agentKey := `{id: "` + record.ID + `", sha256: "` + hex.EncodeToString(record.Hash[:]) + `", subject: bot, tenant: acme}`
	reader := sdkmetric.NewManualReader()
	ins := telemetry.New(telemetry.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))))
	weights := `[{cluster: stable, weight: 90}, {cluster: next, weight: 10}]`
	g := apply(t, gateway.Options{Telemetry: ins}, rolloutConfig(users, agentKey, weights, canaryRules, addrs))

	backend := func(path string, header ...string) string {
		t.Helper()
		w := serve(g, "GET", path, header...)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %v = %d %s", path, header, w.Code, w.Body)
		}
		name, rest, _ := strings.Cut(w.Body.String(), " ")
		if !strings.HasPrefix(path, "/open") && rest != "/v1/x" {
			t.Errorf("the route's rewrite was not applied: %q", rest)
		}
		return name
	}

	// Canary rules, in order, before the split.
	for name, c := range map[string]struct {
		header []string
		want   string
	}{
		"role":               {[]string{"Authorization", sign("u1", map[string]any{"roles": []string{"user", "alpha"}})}, "beta"},
		"api key":            {[]string{"X-API-Key", agent}, "beta"},
		"org and platform":   {[]string{"Authorization", sign("u2", map[string]any{"org_id": "acme", "platform": "ios"})}, "next"},
		"first rule wins":    {[]string{"Authorization", sign("u3", map[string]any{"roles": "beta", "org_id": "acme", "platform": "ios"})}, "beta"},
		"subject and header": {[]string{"Authorization", sign("vip", nil), "X-Try", "yes"}, "next"},
	} {
		for range 3 {
			if got := backend("/app/x", c.header...); got != c.want {
				t.Errorf("%s: served by %s, want %s", name, got, c.want)
			}
		}
	}
	// Every condition must hold: one of two is not enough.
	for name, header := range map[string][]string{
		"org without platform":   {"Authorization", sign("u2", map[string]any{"org_id": "acme", "platform": "web"})},
		"subject without header": {"Authorization", sign("vip", nil)},
		"other roles":            {"Authorization", sign("u4", map[string]any{"roles": []string{"user"}})},
		"spoofed identity":       {"Authorization", sign("u5", nil), "Identity-Roles", "beta", "Identity-Auth-Method", "api_key"},
	} {
		if got := backend("/app/x", header...); got == "beta" {
			t.Errorf("%s: served by the canary", name)
		}
	}

	// split_by.identity: each subject stays on its share, and about 10% of
	// them get next.
	assign := map[string]string{}
	auth := map[string]string{}
	shares := map[string]int{}
	const subjects = 600
	for i := range subjects {
		subject := "user-" + strconv.Itoa(i)
		auth[subject] = sign(subject, nil)
		got := backend("/app/x", "Authorization", auth[subject])
		assign[subject] = got
		shares[got]++
		if again := backend("/app/x", "Authorization", auth[subject]); again != got {
			t.Fatalf("%s moved from %s to %s", subject, got, again)
		}
	}
	if n := shares["next"]; n < subjects*5/100 || n > subjects*16/100 || shares["beta"] != 0 {
		t.Errorf("shares = %v", shares)
	}
	if w := serve(g, "GET", "/app/x"); w.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated = %d", w.Code)
	}

	// A reload that keeps the weights keeps every subject where it was;
	// raising next's weight only moves subjects to next.
	if err := g.Apply(decode(t, rolloutConfig(users, agentKey, weights, `[{cluster: beta, when: {roles: [other]}}]`, addrs))); err != nil {
		t.Fatal(err)
	}
	for subject, was := range assign {
		if got := backend("/app/x", "Authorization", auth[subject]); got != was {
			t.Fatalf("after a reload %s moved from %s to %s", subject, was, got)
		}
	}
	if got := backend("/app/x", "X-API-Key", agent); got == "beta" {
		t.Error("a removed canary rule still applies")
	}
	half := `[{cluster: stable, weight: 50}, {cluster: next, weight: 50}]`
	if err := g.Apply(decode(t, rolloutConfig(users, agentKey, half, `[{cluster: beta, when: {roles: [other]}}]`, addrs))); err != nil {
		t.Fatal(err)
	}
	moved := 0
	for subject, was := range assign {
		got := backend("/app/x", "Authorization", auth[subject])
		if was == "next" && got != "next" {
			t.Fatalf("%s left next when its weight rose", subject)
		}
		if got != was {
			moved++
		}
	}
	if moved < subjects/4 {
		t.Errorf("only %d of %d subjects moved to next at 50%%", moved, subjects)
	}

	// A public route has no identity: its requests are drawn at random, and
	// header rules still apply.
	seen := map[string]int{}
	for i := range 40 {
		seen[backend("/open/"+strconv.Itoa(i))]++
	}
	if seen["stable"] == 0 || seen["next"] == 0 || seen["beta"] != 0 {
		t.Errorf("public split = %v", seen)
	}
	if got := backend("/open/h", "X-Canary", "1"); got != "beta" {
		t.Errorf("header canary served by %s", got)
	}
	if got := backend("/open/h", "X-Tier", "beta-2"); got != "beta" {
		t.Errorf("header prefix canary served by %s", got)
	}
	// The cache keeps the canary's answers apart.
	stable := backend("/open/cached")
	if got := backend("/open/cached", "X-Canary", "1"); got != "beta" {
		t.Errorf("the canary was answered from the cache of %s", got)
	}
	if w := serve(g, "GET", "/open/cached"); !strings.HasPrefix(w.Body.String(), stable) || w.Header().Get("X-Quay-Cache") != "hit" {
		t.Errorf("not a hit of the first answer: %v %s", w.Header(), w.Body)
	}
	if w := serve(g, "GET", "/open/cached", "X-Canary", "1"); !strings.HasPrefix(w.Body.String(), "beta") || w.Header().Get("X-Quay-Cache") != "hit" {
		t.Errorf("the canary's answer was not cached apart: %v %s", w.Header(), w.Body)
	}

	// Requests are counted by route, cluster and how it was chosen.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "quay.route.requests" {
				continue
			}
			for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
				counts[p.Attributes.Encoded(attribute.DefaultEncoder())] += p.Value
			}
		}
	}
	for _, want := range []string{
		"http.response.status_code=200,http.route=app,proxy.upstream.cluster=beta,quay.rollout=canary",
		"http.response.status_code=200,http.route=app,proxy.upstream.cluster=next,quay.rollout=split",
		"http.response.status_code=200,http.route=open,proxy.upstream.cluster=stable,quay.rollout=route",
	} {
		if counts[want] == 0 {
			t.Errorf("no count for %s in %v", want, counts)
		}
	}
}

// An event stream from a canary flows to the client as it is written.
func TestRolloutStream(t *testing.T) {
	addrs := map[string]string{}
	for _, name := range []string{"stable", "next", "beta"} {
		addrs[name] = named(t, name)
	}
	users, sign := tokens(t)
	_, record, _ := seal.GenerateAPIKey("k")
	agentKey := `{id: "` + record.ID + `", sha256: "` + hex.EncodeToString(record.Hash[:]) + `", subject: bot}`
	g := apply(t, gateway.Options{}, rolloutConfig(users, agentKey, `[{cluster: stable, weight: 1}]`, canaryRules, addrs))
	s := httptest.NewServer(g)
	defer s.Close()
	req, _ := http.NewRequestWithContext(t.Context(), "GET", s.URL+"/app/events", nil)
	req.Header.Set("Authorization", sign("u", map[string]any{"roles": []string{"beta"}}))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	lines := bufio.NewScanner(res.Body)
	var events []string
	for lines.Scan() {
		if line := lines.Text(); line != "" {
			events = append(events, line)
		}
	}
	if strings.Join(events, "|") != "data: beta 0|data: beta 1|data: beta 2" {
		t.Errorf("events = %q", events)
	}
}
