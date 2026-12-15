package config_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/veto"
)

// secret32 is the base64 of 32 bytes, as auth.identity.secret takes it.
const secret32 = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

func identityDoc(auth, routeAuth string) string {
	return `
listeners: [{name: l, address: ":1"}]
admin: {disabled: true}
auth:
` + auth + `
clusters: [{name: web, endpoints: [{address: "127.0.0.1:1"}]}]
routes: [{name: r, cluster: web, plugins: {auth: ` + routeAuth + `}}]
`
}

func violations(t *testing.T, err error) map[string]bool {
	t.Helper()
	fields := map[string]bool{}
	if v, ok := errors.AsType[*veto.Error](err); ok {
		for _, violation := range v.Violations {
			fields[violation.Field] = true
		}
	} else if err != nil {
		t.Fatalf("error = %v", err)
	}
	return fields
}

func TestIdentityValidation(t *testing.T) {
	const ward = `  providers:
    - name: users
      ward: {issuer: "https://auth.example.com", apps: [chat]}
`
	for name, doc := range map[string]string{
		"ward":        identityDoc(ward, `{providers: [users], roles: [admin], org_roles: [owner], scopes: [a]}`),
		"secret":      identityDoc(ward+"  identity: {secret: "+secret32+"}", `{providers: [users]}`),
		"secret file": identityDoc(ward+"  identity: {secret_file: /run/secrets/identity}", `{providers: [users]}`),
		"jwks url": identityDoc(`  providers:
    - name: users
      ward: {issuer: "https://auth.example.com/", apps: [a, b], jwks_url: "http://ward:8080/.well-known/jwks.json", jwks: {allow_http: true}, algorithms: [ES256], leeway: 5s}
`, `{providers: [users]}`),
		"types": identityDoc(`  providers:
    - name: users
      jwt: {issuer: "https://i.example", audience: [a], oidc: true, types: [at+jwt]}
`, `{providers: [users]}`),
	} {
		if err := validate(t, doc); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	for name, c := range map[string]struct{ doc, field string }{
		"both secrets":   {identityDoc(ward+"  identity: {secret: "+secret32+", secret_file: /x}", `{providers: [users]}`), "auth.identity"},
		"short secret":   {identityDoc(ward+"  identity: {secret: short}", `{providers: [users]}`), "auth.identity.secret"},
		"raw secret":     {identityDoc(ward+"  identity: {secret: 0123456789abcdef0123456789abcdef}", `{providers: [users]}`), "auth.identity.secret"},
		"not base64":     {identityDoc(ward+"  identity: {secret: \"%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%%\"}", `{providers: [users]}`), "auth.identity.secret"},
		"issuer":         {identityDoc("  providers: [{name: users, ward: {issuer: auth.example.com, apps: [a]}}]", `{providers: [users]}`), "auth.providers[0].ward.issuer"},
		"apps":           {identityDoc("  providers: [{name: users, ward: {issuer: \"https://a.example\"}}]", `{providers: [users]}`), "auth.providers[0].ward.apps"},
		"empty app":      {identityDoc("  providers: [{name: users, ward: {issuer: \"https://a.example\", apps: [\"\"]}}]", `{providers: [users]}`), "auth.providers[0].ward.apps[0]"},
		"jwks url":       {identityDoc("  providers: [{name: users, ward: {issuer: \"https://a.example\", apps: [a], jwks_url: /keys}}]", `{providers: [users]}`), "auth.providers[0].ward.jwks_url"},
		"algorithm":      {identityDoc("  providers: [{name: users, ward: {issuer: \"https://a.example\", apps: [a], algorithms: [HS256]}}]", `{providers: [users]}`), "auth.providers[0].ward.algorithms[0]"},
		"leeway":         {identityDoc("  providers: [{name: users, ward: {issuer: \"https://a.example\", apps: [a], leeway: -1s}}]", `{providers: [users]}`), "auth.providers[0].ward.leeway"},
		"two kinds":      {identityDoc("  providers: [{name: users, ward: {issuer: \"https://a.example\", apps: [a]}, jwt: {issuer: i, audience: [a], oidc: true}}]", `{providers: [users]}`), "auth.providers[0]"},
		"empty type":     {identityDoc("  providers: [{name: users, jwt: {issuer: i, audience: [a], oidc: true, types: [\" \"]}}]", `{providers: [users]}`), "auth.providers[0].jwt.types[0]"},
		"role spaces":    {identityDoc(ward, `{providers: [users], roles: ["two words"]}`), "routes[0].plugins.auth.roles[0]"},
		"org role empty": {identityDoc(ward, `{providers: [users], org_roles: [""]}`), "routes[0].plugins.auth.org_roles[0]"},
		"scope ascii":    {identityDoc(ward, `{providers: [users], scopes: ["é"]}`), "routes[0].plugins.auth.scopes[0]"},
		"public roles":   {identityDoc(ward, `{public: true, roles: [admin]}`), "routes[0].plugins.auth.public"},
		"key subject": {identityDoc(`  providers:
    - name: keys
      api_key: {prefix: k, keys: [{id: a, sha256: "`+strings.Repeat("0", 64)+`", subject: "ü", tenant: " t", scopes: ["a b"]}]}
`, `{providers: [keys]}`), "auth.providers[0].api_key.keys[0].subject"},
		"hmac tenant": {identityDoc(`  providers:
    - name: signed
      hmac: {keys: [{id: a, secret: s, subject: s, tenant: "x\ty"}]}
`, `{providers: [signed]}`), "auth.providers[0].hmac.keys[0].tenant"},
	} {
		fields := violations(t, validate(t, c.doc))
		if !fields[c.field] {
			t.Errorf("%s: no violation of %s in %v", name, c.field, fields)
		}
	}
}

func TestReservedHeaders(t *testing.T) {
	for name, want := range map[string]bool{
		"Identity-Subject": true, "identity-anything": true, "X-Quay-Subject": true, "x-quay-cache": true,
		"Identity": false, "X-Identity-Subject": false, "Authorization": false,
	} {
		if got := config.Reserved(name); got != want {
			t.Errorf("Reserved(%q) = %v", name, got)
		}
	}
	doc := `
listeners: [{name: l, address: ":1"}]
admin: {disabled: true}
auth: {providers: [{name: keys, api_key: {prefix: k, header: Identity-Key, keys: [{id: a, sha256: "` + strings.Repeat("0", 64) + `", subject: s}]}}]}
clusters: [{name: web, protocol: h2c, endpoints: [{address: "127.0.0.1:1"}]}]
routes:
  - name: r
    cluster: web
    request_headers: {set: {Identity-Subject: root}}
    transcode: {services: [a.B], forward_headers: [identity-org]}
    plugins: {auth: {providers: [keys]}}
`
	fields := violations(t, validate(t, doc))
	for _, want := range []string{"auth.providers[0].api_key.header", "routes[0].request_headers", "routes[0].transcode.forward_headers[0]"} {
		if !fields[want] {
			t.Errorf("no violation of %s in %v", want, fields)
		}
	}
}

func TestWardKeysURL(t *testing.T) {
	for _, c := range []struct {
		ward config.Ward
		want string
	}{
		{config.Ward{Issuer: "https://auth.example.com"}, "https://auth.example.com/.well-known/jwks.json"},
		{config.Ward{Issuer: "https://auth.example.com/"}, "https://auth.example.com/.well-known/jwks.json"},
		{config.Ward{Issuer: "https://auth.example.com", JWKSURL: "http://ward:8080/keys"}, "http://ward:8080/keys"},
	} {
		if got := c.ward.KeysURL(); got != c.want {
			t.Errorf("%+v: %s", c.ward, got)
		}
	}
	p := config.Provider{Ward: &config.Ward{}}
	if p.Kind() != "ward" || !p.Forwards() {
		t.Errorf("kind %q, forwards %v", p.Kind(), p.Forwards())
	}
	a := config.RouteAuth{Roles: []string{"admin"}}
	if !a.Requires() || (&config.RouteAuth{}).Requires() {
		t.Error("Requires")
	}
}

func TestRedactedIdentity(t *testing.T) {
	cfg := new(config.Config)
	if err := config.Decode(toTOML(t, identityDoc("  identity: {secret: "+secret32+"}", "{public: true}")), cfg); err != nil {
		t.Fatal(err)
	}
	data, err := cfg.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret32) || !strings.Contains(string(data), "***") {
		t.Errorf("redacted:\n%s", data)
	}
	if cfg.Auth.Identity.Secret != secret32 {
		t.Error("Redacted changed the configuration")
	}
}

func TestDecodeSecret(t *testing.T) {
	key := []byte("\xfb\xff0123456789abcdef0123456789abcdef\xfe")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		s := enc.EncodeToString(key)
		got, err := config.DecodeSecret(" " + s + "\n")
		if err != nil || !bytes.Equal(got, key) {
			t.Errorf("%s: %x, %v", s, got, err)
		}
	}
	for s, want := range map[string]string{
		"0123456789abcdef0123456789abcdef": "decodes to 24",
		"!!!!":                             "openssl rand -base64 32",
		"":                                 "decodes to 0",
	} {
		if _, err := config.DecodeSecret(s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", s, err, want)
		}
	}
}

func TestLoadIdentity(t *testing.T) {
	if key, err := (config.Identity{}).Load(); key != nil || err != nil {
		t.Errorf("none = %x, %v", key, err)
	}
	if key, err := (config.Identity{Secret: secret32}).Load(); string(key) != "0123456789abcdef0123456789abcdef" || err != nil {
		t.Errorf("secret = %q, %v", key, err)
	}
	dir := t.TempDir()
	file := func(content string) string {
		path := filepath.Join(dir, "identity")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if key, err := (config.Identity{SecretFile: file(secret32 + "\n")}).Load(); string(key) != "0123456789abcdef0123456789abcdef" || err != nil {
		t.Errorf("file = %q, %v", key, err)
	}
	for content, want := range map[string]string{
		"\n":                               "auth.identity.secret_file: the file is empty",
		"0123456789abcdef0123456789abcdef": "auth.identity.secret_file: must be base64",
	} {
		if _, err := (config.Identity{SecretFile: file(content)}).Load(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", content, err, want)
		}
	}
	if _, err := (config.Identity{SecretFile: filepath.Join(dir, "missing")}).Load(); err == nil || !strings.HasPrefix(err.Error(), "auth.identity.secret_file: ") {
		t.Errorf("missing file: %v", err)
	}
	if _, err := (config.Identity{Secret: "short"}).Load(); err == nil || !strings.HasPrefix(err.Error(), "auth.identity.secret: ") {
		t.Errorf("short: %v", err)
	}
}

func TestAPIKeyStoreValidation(t *testing.T) {
	record := `[{id: a, sha256: "` + strings.Repeat("0", 64) + `", subject: s}]`
	doc := `
listeners: [{name: l, address: ":1"}]
admin: {disabled: true}
auth:
  providers:
    - {name: both, api_key: {prefix: k, keys: ` + record + `, store: {url: "http://agents/keys/{id}"}}}
    - {name: bad, api_key: {prefix: k, store: {url: "http://agents/keys", token: t, token_file: f, timeout: -1s}}}
    - {name: scheme, api_key: {prefix: k, store: {url: "ftp://agents/{id}"}}}
    - {name: good, api_key: {prefix: k, cache_ttl: -1s, store: {url: "https://agents/internal/api-keys/{id}", token: t}}}
clusters: [{name: web, endpoints: [{address: "127.0.0.1:1"}]}]
routes: [{name: r, cluster: web, plugins: {auth: {providers: [good]}}}]
`
	fields := violations(t, validate(t, doc))
	for _, want := range []string{
		"auth.providers[0].api_key.store", "auth.providers[1].api_key.store.url", "auth.providers[1].api_key.store.token",
		"auth.providers[1].api_key.store.timeout", "auth.providers[2].api_key.store.url",
	} {
		if !fields[want] {
			t.Errorf("no violation of %s in %v", want, fields)
		}
	}
	for field := range fields {
		if strings.HasPrefix(field, "auth.providers[3]") || strings.HasSuffix(field, ".keys") {
			t.Errorf("unexpected violation of %s", field)
		}
	}

	cfg := new(config.Config)
	if err := config.Decode(toTOML(t, doc), cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Auth.Providers[3].APIKey.Store.Token = "store-secret"
	data, err := cfg.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "store-secret") || cfg.Auth.Providers[3].APIKey.Store.Token != "store-secret" {
		t.Errorf("redacted:\n%s", data)
	}
}
