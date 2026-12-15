package app_test

import (
	"bytes"
	"context"
	"encoding/base64"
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
	// The secrets are base64, as ward's SDK, pier and lark take them: the
	// first standard and padded, the second URL-safe and unpadded.
	keys := [][]byte{[]byte(strings.Repeat("a", 32)), bytes.Repeat([]byte{0xfb, 0xff}, 24)}
	secrets := []string{base64.StdEncoding.EncodeToString(keys[0]), base64.RawURLEncoding.EncodeToString(keys[1])}
	secretFile := filepath.Join(t.TempDir(), "identity")
	write(t, secretFile, secrets[0]+"\n")
	asked := make(chan http.Header, 2)
	authz := httptestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked <- r.Header.Clone() }))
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
		route("signed", "{providers: [ward]}, external_auth: {url: "+authz+", forward_signature: true}")+route("check", "{providers: [ward]}, external_auth: {url: "+authz+"}")+route("open", "{public: true}")+"\n")

	// Backends verify with the decoded bytes, as ward's SDK does.
	verify := func(key []byte, body string) (pass.Identity, error) {
		v, err := pass.NewVerifier(pass.VerifierConfig{Secrets: [][]byte{key}})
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
	id, err := verify(keys[0], res.body)
	want := pass.Identity{
		Issuer: w.url, Subject: "alice", App: "chat", Session: "s-1", Device: "s-1", Platform: "web",
		Roles: []string{"member"}, Org: "org-3", OrgRoles: []string{"owner", "billing"}, AuthMethod: "jwt", ClientIP: "127.0.0.1",
	}
	if err != nil || !reflect.DeepEqual(id, want) {
		t.Fatalf("identity = %+v, %v\nwant %+v", id, err, want)
	}
	if _, err := verify(keys[1], res.body); err == nil {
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

	// Lark must be able to verify the bearer token on a public route.
	res = q.get("/v1/echo/open", "Identity-Subject", "mallory", "Authorization", "Bearer "+member)
	if strings.Contains(res.body, "identity-signature") || strings.Contains(res.body, "mallory") || !strings.Contains(res.body, "identity-client-ip=127.0.0.1") {
		t.Errorf("public headers %s", res.body)
	}
	if res = q.get("/v1/echo/check", "Authorization", "Bearer "+member); res.status != 200 {
		t.Fatal(res.body)
	}
	if h := <-asked; h.Get(pass.HeaderSignature) != "" || h.Get(pass.HeaderSubject) != "alice" {
		t.Errorf("authorization headers %v", h)
	}
	if !strings.Contains(q.admin("GET", "/status").body, `"identity_signing":true`) {
		t.Error("missing signing status")
	}

	if res = q.get("/v1/echo/signed", "Authorization", "Bearer "+member); res.status != 200 {
		t.Fatal(res.body)
	}
	if h := <-asked; h.Get(pass.HeaderSignature) == "" {
		t.Error("signature opt-in ignored")
	}
	// A new secret takes effect at a reload.
	write(t, secretFile, secrets[1])
	if res := q.admin("POST", "/reload"); res.status != 200 {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	res = q.get("/v1/echo/admin", "Authorization", "Bearer "+admin)
	if _, err := verify(keys[1], res.body); err != nil {
		t.Errorf("after rotation: %v %s", err, res.body)
	}
	// A secret that is too short or not base64 is refused, and the
	// previous one stays. 32 characters of hex were enough before quay
	// decoded the secret; they decode to 24 bytes.
	for _, bad := range []string{"short", "0123456789abcdef0123456789abcdef", strings.Repeat("!", 44), ""} {
		write(t, secretFile, bad)
		if res := q.admin("POST", "/reload"); res.status != http.StatusUnprocessableEntity || !strings.Contains(res.body, "auth.identity.secret_file") {
			t.Errorf("secret %q = %d %s", bad, res.status, res.body)
		}
	}
	res = q.get("/v1/echo/admin", "Authorization", "Bearer "+admin)
	if _, err := verify(keys[1], res.body); err != nil {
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
	if !strings.Contains(q.admin("GET", "/status").body, `"identity_signing":false`) || !strings.Contains(q.log.String(), "identity signing disabled") {
		t.Error("silent unsigned mode")
	}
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
