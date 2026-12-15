package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/luminyra/seal"
	"github.com/luminyra/seal/pass"
)

// wardIssuer stands in for ward: it publishes the keys of its access tokens
// at /.well-known/jwks.json and signs at+jwt tokens for app "chat".
type wardIssuer struct {
	url           string
	access, other *seal.Signer
}

func newWardIssuer(t *testing.T) *wardIssuer {
	t.Helper()
	key, err := seal.GenerateKey("ES256")
	if err != nil {
		t.Fatal(err)
	}
	ring, err := seal.NewKeyRing(key)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /.well-known/jwks.json", ring.Handler(0))
	w := &wardIssuer{url: httptestServer(t, mux)}
	if w.access, err = seal.NewSigner(seal.SignerConfig{Issuer: w.url, Keys: ring, Type: seal.AccessTokenType}); err != nil {
		t.Fatal(err)
	}
	// Another kind of token from the same keys, as an ID token would be.
	if w.other, err = seal.NewSigner(seal.SignerConfig{Issuer: w.url, Keys: ring}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *wardIssuer) token(t *testing.T, signer *seal.Signer, subject, app string, extra map[string]any) string {
	t.Helper()
	raw, err := signer.Sign(context.Background(), seal.Token{Subject: subject, Audience: []string{app}, Extra: extra})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// echoed returns the headers that the test backend reports, as a carrier.
func echoed(t *testing.T, body string) pass.MapCarrier {
	t.Helper()
	var reply struct{ Headers string }
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	m := pass.MapCarrier{}
	for line := range strings.SplitSeq(reply.Headers, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestWardIdentity(t *testing.T) {
	a := backend(t, "a")
	w := newWardIssuer(t)
	secrets := []string{strings.Repeat("a", 32), strings.Repeat("b", 32)}
	secretFile := filepath.Join(t.TempDir(), "identity")
	write(t, secretFile, secrets[0]+"\n")
	route := func(path, auth string) string {
		return fmt.Sprintf(`
  - name: %s
    match: {path: /v1/echo/%s}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: %s}`, path, path, auth)
	}
	q := start(t, base+clusters(a)+fmt.Sprintf(`
auth:
  identity: {secret_file: %q}
  providers:
    - name: ward
      ward: {issuer: %q, apps: [chat]}
routes:`, secretFile, w.url)+
		route("member", "{providers: [ward], roles: [member], org_roles: [owner]}")+
		route("admin", "{providers: [ward], roles: [admin]}")+
		route("open", "{public: true}")+"\n")

	verify := func(secret string, body string) (pass.Identity, error) {
		v, err := pass.NewVerifier(pass.VerifierConfig{Secrets: [][]byte{[]byte(secret)}})
		if err != nil {
			t.Fatal(err)
		}
		return v.Read(echoed(t, body))
	}

	member := w.token(t, w.access, "alice", "chat", map[string]any{
		"sid": "s-1", "platform": "web", "roles": []string{"member"}, "org_id": "org-3", "org_roles": "owner billing",
	})
	res := q.get("/v1/echo/member", "Authorization", "Bearer "+member, "Identity-Roles", "admin")
	if res.status != 200 {
		t.Fatalf("member = %d %s", res.status, res.body)
	}
	id, err := verify(secrets[0], res.body)
	want := pass.Identity{
		Issuer: w.url, Subject: "alice", App: "chat", Session: "s-1", Device: "s-1", Platform: "web",
		Roles: []string{"member"}, Org: "org-3", OrgRoles: []string{"owner", "billing"}, AuthMethod: "jwt", ClientIP: "127.0.0.1",
	}
	if err != nil || !reflect.DeepEqual(id, want) {
		t.Fatalf("identity = %+v, %v\nwant %+v", id, err, want)
	}
	if _, err := verify(secrets[1], res.body); err == nil {
		t.Error("another secret verified the identity")
	}

	expect := func(status int, path, token, message string) {
		t.Helper()
		res := q.get(path, "Authorization", "Bearer "+token)
		if res.status != status || !strings.Contains(res.body, message) {
			t.Errorf("%s = %d %s, want %d %q", path, res.status, res.body, status, message)
		}
	}
	expect(http.StatusForbidden, "/v1/echo/admin", member, "missing role")
	admin := w.token(t, w.access, "bob", "chat", map[string]any{"roles": "admin member"})
	expect(http.StatusOK, "/v1/echo/admin", admin, "identity-subject=bob")
	expect(http.StatusForbidden, "/v1/echo/member", admin, "missing organization role")
	noOrg := w.token(t, w.access, "carol", "chat", map[string]any{"roles": []string{"member"}, "org_roles": []string{"owner"}})
	expect(http.StatusForbidden, "/v1/echo/member", noOrg, "missing organization role")
	// An ID token from the same keys, a token of another app and a claim
	// of the wrong type are not accepted.
	expect(http.StatusUnauthorized, "/v1/echo/admin", w.token(t, w.other, "bob", "chat", map[string]any{"roles": "admin"}), "authentication required")
	expect(http.StatusUnauthorized, "/v1/echo/admin", w.token(t, w.access, "bob", "other", map[string]any{"roles": "admin"}), "authentication required")
	expect(http.StatusUnauthorized, "/v1/echo/admin", w.token(t, w.access, "bob", "chat", map[string]any{"roles": 7}), "authentication required")
	// An identity that gRPC metadata cannot carry.
	expect(http.StatusUnauthorized, "/v1/echo/admin", w.token(t, w.access, "用户", "chat", map[string]any{"roles": "admin"}), "authentication required")
	if !strings.Contains(q.log.String(), "identity not passed on") {
		t.Error("the rejected identity was not logged")
	}

	// A public route passes on the client's address alone, signed.
	res = q.get("/v1/echo/open", "Identity-Subject", "mallory")
	if id, err := verify(secrets[0], res.body); err != nil || !reflect.DeepEqual(id, pass.Identity{ClientIP: "127.0.0.1"}) {
		t.Errorf("public = %+v %v: %s", id, err, res.body)
	}

	// A new secret takes effect at a reload.
	write(t, secretFile, secrets[1])
	if res := q.admin("POST", "/reload"); res.status != 200 {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	res = q.get("/v1/echo/admin", "Authorization", "Bearer "+admin)
	if _, err := verify(secrets[1], res.body); err != nil {
		t.Errorf("after rotation: %v %s", err, res.body)
	}
	// A secret that is too short is refused, and the previous one stays.
	write(t, secretFile, "short")
	if res := q.admin("POST", "/reload"); res.status != http.StatusUnprocessableEntity {
		t.Errorf("short secret = %d %s", res.status, res.body)
	}
	res = q.get("/v1/echo/admin", "Authorization", "Bearer "+admin)
	if _, err := verify(secrets[1], res.body); err != nil {
		t.Errorf("after a refused reload: %v %s", err, res.body)
	}
}

// ward answers browsers itself: its cross-origin policy is per app, and
// its refresh token travels in a cookie. A public route passes all of it.
func TestFrontingWard(t *testing.T) {
	var seen http.Header
	ward := httptestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Ward-App")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		http.SetCookie(w, &http.Cookie{Name: "__Host-ward_refresh", Value: "r2", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		_, _ = w.Write([]byte(`{"accessToken":"t"}`))
	}))
	q := start(t, base+`
clusters: [{name: ward, endpoints: [{address: "`+strings.TrimPrefix(ward, "http://")+`"}]}]
routes:
  - name: ward
    match: {hosts: [auth.example.com]}
    cluster: ward
    plugins: {auth: {public: true}}
`)
	const origin = "https://app.example.com"
	res := do(t, client, http.MethodOptions, q.url("/v1/sessions:refresh"), "", "Host", "auth.example.com",
		"Origin", origin, "Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "content-type,x-ward-app")
	if res.status != http.StatusNoContent || res.header.Get("Access-Control-Allow-Origin") != origin ||
		!strings.Contains(res.header.Get("Access-Control-Allow-Headers"), "X-Ward-App") {
		t.Fatalf("preflight = %d %v", res.status, res.header)
	}
	res = do(t, client, http.MethodPost, q.url("/v1/sessions:refresh"), "{}", "Host", "auth.example.com", "Origin", origin,
		"X-Ward-App", "chat", "Cookie", "__Host-ward_refresh=r1", "Content-Type", "application/json")
	if res.status != 200 || res.header.Get("Access-Control-Allow-Credentials") != "true" ||
		!strings.Contains(res.header.Get("Set-Cookie"), "__Host-ward_refresh=r2") {
		t.Fatalf("refresh = %d %v %s", res.status, res.header, res.body)
	}
	if seen.Get("X-Ward-App") != "chat" || seen.Get("Cookie") != "__Host-ward_refresh=r1" || seen.Get("Origin") != origin ||
		seen.Get("X-Forwarded-Host") != "auth.example.com" || seen.Get("Identity-Client-Ip") != "127.0.0.1" {
		t.Errorf("ward saw %v", seen)
	}
}
