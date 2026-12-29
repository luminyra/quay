package config_test

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/codec/yaml"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/veto"
)

const valid = `
listeners: [{name: public, address: ":8080"}]
admin: {address: "127.0.0.1:9901"}
clusters:
  - name: a
    protocol: h2c
    endpoints: [{address: "127.0.0.1:9090"}]
routes:
  - name: a
    cluster: a
    plugins: {auth: {public: true}}
`

// toTOML converts a configuration that a test writes, and edits, as YAML
// into the TOML that quay reads.
func toTOML(t *testing.T, doc string) []byte {
	t.Helper()
	if strings.TrimSpace(doc) == "" {
		return nil
	}
	var v map[string]any
	if err := yaml.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("test configuration: %v\n%s", err, doc)
	}
	data, err := toml.Marshal(v)
	if err != nil {
		t.Fatalf("test configuration: %v", err)
	}
	return data
}

func decode(t *testing.T, doc string) (*config.Config, error) {
	t.Helper()
	cfg := new(config.Config)
	if err := config.Decode(toTOML(t, doc), cfg); err != nil {
		return nil, err
	}
	return cfg, cfg.Validate()
}

func TestDecodeTOML(t *testing.T) {
	const doc = `
listeners = [{name = "public", address = ":8080"}]
admin.address = "127.0.0.1:9901"

[[clusters]]
name = "a"
protocol = "h2c"
endpoints = [{address = "127.0.0.1:9090"}]

[[routes]]
name = "a"
cluster = "a"
plugins.auth.public = true
`
	cfg := new(config.Config)
	if err := config.Decode([]byte(doc), cfg); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil || cfg.Routes[0].Cluster != "a" {
		t.Fatalf("decoded %+v, %v", cfg.Routes, err)
	}
	for name, c := range map[string]struct{ doc, want string }{
		"syntax":      {"routes = [", "toml"},
		"unknown key": {doc + "atuh = 1\n", "atuh"},
		"empty":       {" \n", "empty"},
	} {
		if err := config.Decode([]byte(c.doc), new(config.Config)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error = %v, want %q", name, err, c.want)
		}
	}
}

func TestDecodeFailsClosed(t *testing.T) {
	if _, err := decode(t, valid); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"misspelled auth":    {"auth:", "atuh:", "atuh"},
		"misspelled plugins": {"plugins:", "plugin:", "plugin"},
		"unknown plugin":     {"{auth: {public: true}}", "{auth: {public: true}, ratelimit: {}}", "ratelimit"},
		"no auth":            {"{auth: {public: true}}", "{max_concurrency: 1}", "routes[0].plugins.auth"},
		"no plugins":         {"    plugins: {auth: {public: true}}\n", "", "routes[0].plugins.auth"},
		"unknown provider":   {"{public: true}", "{providers: [nope]}", `names no provider "nope"`},
		"public and scopes":  {"{public: true}", "{public: true, scopes: [a]}", "excludes"},
		"empty document":     {valid, "", "empty"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decode(t, strings.Replace(valid, c.old, c.new, 1))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want %q", err, c.want)
			}
		})
	}
}

// Every problem is reported at once, named by its field.
func TestValidate(t *testing.T) {
	_, err := decode(t, `
listeners:
  - {name: A, address: nope, idle_timeout: -1s, max_header_bytes: -1, tls: {client_auth: require, min_version: "1.0", reload_interval: -1s}}
  - {name: b, address: ":1", tls: {cert_file: c, key_file: k, client_auth: sometimes}}
  - {name: b, address: ":1"}
admin: {address: nope}
trusted_proxies: [nope]
upgrade: {ready_timeout: -1s}
load_shedding: {cpu_threshold: 2}
discovery:
  none: {dns: {}, consul: {addr: "::"}}
  bad: {k8s: {namespace: "NO"}}
auth:
  providers:
    - {name: none}
    - {name: j, jwt: {jwks_url: x, oidc: true, algorithms: [HS256], leeway: -1s, public_keys: [{kid: a}], jwks: {ttl: -1s}}}
    - {name: k, api_key: {header: Authorization, keys: [{id: "", sha256: zz}]}}
    - {name: e, api_key: {prefix: p, keys: []}}
    - {name: h, hmac: {skew: -1s, max_body: -1, keys: [{id: "", secret: a, secret_file: b}]}}
    - {name: g, hmac: {keys: []}}
    - {name: m, forward_credential: true, mtls: {allow: []}}
clusters:
  - name: a
    protocol: h2c
    discovery: {discoverer: missing, service: s}
    upstream_tls: {cert_file: c}
  - name: "UP"
    endpoints: [{address: "x:1"}]
    upstream_tls: {ca_file: ca}
  - name: c
    endpoints: [{address: "x:1"}]
    upstream_tls: {}
routes:
  - name: "~x"
    cluster: c
    request_headers: {set: {X-Quay-Subject: root}}
    rewrite: {prefix: /x}
    transcode: {services: ["a/b"], refresh: -1s, descriptor_set: /nonexistent, max_request_bytes: -1, forward_headers: [x-quay-subject]}
    plugins:
      auth: {providers: [k], scopes: [""]}
      max_concurrency: -1
      rate_limit: {global: {rate: -1, max_keys: -1}}
      cors: {allowed_origins: [nope]}
  - name: empty
    cluster: nowhere
    transcode: {services: []}
    plugins:
      auth: {public: true}
      rate_limit: {}
      cors: {}
  - name: third
    cluster: c
    plugins: {auth: {public: true}, rate_limit: {per_subject: {rate: 1}}}
  - name: fourth
    cluster: c
    plugins: {auth: {}}
`)
	v, ok := errors.AsType[*veto.Error](err)
	if !ok {
		t.Fatalf("error = %v", err)
	}
	fields := map[string]bool{}
	for _, violation := range v.Violations {
		fields[violation.Field] = true
	}
	for _, want := range []string{
		"listeners[0].name", "listeners[0].address", "listeners[0].tls", "listeners[0].tls.client_auth",
		"listeners[0].tls.min_version", "listeners[0].idle_timeout", "listeners[0].max_header_bytes",
		"listeners[1].tls.client_auth", "listeners[2].name", "admin.address", "trusted_proxies[0]",
		"upgrade.ready_timeout", "load_shedding.cpu_threshold", "discovery.none", "discovery.bad.k8s.namespace",
		"auth.providers[0]", "auth.providers[1].jwt.issuer", "auth.providers[1].jwt.audience", "auth.providers[1].jwt",
		"auth.providers[1].jwt.algorithms[0]", "auth.providers[1].jwt.public_keys[0]", "auth.providers[1].jwt.jwks.ttl",
		"auth.providers[2].api_key.prefix", "auth.providers[2].api_key.header", "auth.providers[2].api_key.keys[0].sha256",
		"auth.providers[3].api_key.keys", "auth.providers[4].hmac.keys[0]", "auth.providers[4].hmac.max_body",
		"auth.providers[5].hmac.keys", "auth.providers[6].mtls.allow", "auth.providers[6].forward_credential",
		"auth.providers[6].mtls", "clusters[0].discovery.discoverer", "clusters[0].upstream_tls",
		"clusters[1].name", "clusters[1].server_name", "clusters[2].upstream_tls",
		"routes[0].name", "routes[0].request_headers", "routes[0].rewrite.prefix",
		"routes[0].transcode.services[0]", "routes[0].transcode.refresh", "routes[0].transcode.descriptor_set",
		"routes[0].transcode.forward_headers[0]", "routes[0].transcode", "routes[0].plugins.auth.scopes[0]",
		"routes[0].plugins.max_concurrency", "routes[0].plugins.rate_limit.global.max_keys",
		"routes[0].plugins.cors", "routes[1].cluster", "routes[1].transcode.services", "routes[1].plugins.rate_limit",
		"routes[1].plugins.cors.allowed_origins", "routes[2].plugins.rate_limit.per_subject", "routes[3].plugins.auth.providers",
	} {
		if !fields[want] {
			t.Errorf("no violation for %s", want)
		}
	}
	if t.Failed() {
		t.Log(err)
	}
}

func TestExample(t *testing.T) {
	for _, file := range []string{"../../examples/quay.toml"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Skip(err)
		}
		cfg := new(config.Config)
		if err := config.Decode(data, cfg); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRedacted(t *testing.T) {
	cfg, err := decode(t, valid)
	if err != nil {
		t.Fatal(err)
	}
	data, err := cfg.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	// The result is a configuration again, apart from what was masked.
	if err := config.Decode(data, new(config.Config)); err != nil {
		t.Errorf("redacted output does not decode: %v\n%s", err, data)
	}
}

func TestRolloutValidation(t *testing.T) {
	doc := `
listeners: [{name: public, address: ":8080"}]
admin: {address: "127.0.0.1:9901"}
auth: {providers: [{name: k, api_key: {prefix: p, keys: [{id: a, sha256: "` + strings.Repeat("a", 64) + `", subject: s}]}}]}
clusters:
  - {name: a, endpoints: [{address: "127.0.0.1:1"}]}
  - {name: b, endpoints: [{address: "127.0.0.1:2"}]}
  - {name: g, protocol: h2c, endpoints: [{address: "127.0.0.1:3"}]}
routes:
  - name: r
    split: [{cluster: a, weight: 95}, {cluster: b, weight: 5}]
    split_by: {identity: subject}
    canary:
      - {cluster: b, when: {roles: [beta], auth_methods: [api_key], headers: [{name: X-Canary, value: "1"}]}}
    plugins: {auth: {providers: [k]}}
`
	cfg, err := decode(t, doc)
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Routes[0]
	if !r.Steered() || r.SplitBy.Identity != "subject" || len(r.Canary) != 1 || r.Canary[0].When.Headers[0].Value != "1" {
		t.Fatalf("decoded %+v", r)
	}
	if lr := cfg.Lane().Routes[0]; lr.SplitBy != nil {
		t.Errorf("lane got split_by %+v", lr.SplitBy)
	}
	header, err := decode(t, strings.Replace(doc, "{identity: subject}", "{header: X-User}", 1))
	if err != nil {
		t.Fatal(err)
	}
	if by := header.Lane().Routes[0].SplitBy; by == nil || by.Header != "X-User" {
		t.Errorf("lane's split_by = %+v", by)
	}
	if out, err := cfg.Redacted(); err != nil || !strings.Contains(string(out), `identity = "subject"`) {
		t.Errorf("redacted: %v\n%s", err, out)
	}

	for name, c := range map[string]struct{ old, new, want string }{
		"unknown identity": {"{identity: subject}", "{identity: email}", "routes[0].split_by.identity"},
		"two keys":         {"{identity: subject}", "{identity: subject, header: X}", "routes[0].split_by needs exactly one"},
		"no split": {"split: [{cluster: a, weight: 95}, {cluster: b, weight: 5}]", "cluster: a",
			"routes[0].split_by needs split"},
		"unknown cluster":  {"{cluster: b, when", "{cluster: nope, when", "routes[0].canary[0].cluster"},
		"no condition":     {"when: {roles: [beta], auth_methods: [api_key], headers: [{name: X-Canary, value: \"1\"}]}", "when: {}", "routes[0].canary[0].when needs a condition"},
		"ward method":      {"auth_methods: [api_key]", "auth_methods: [ward]", "routes[0].canary[0].when.auth_methods[0]"},
		"empty role":       {"roles: [beta]", `roles: [""]`, "routes[0].canary[0].when.roles[0]"},
		"identity header":  {"name: X-Canary", "name: Identity-Roles", "routes[0].canary[0].when.headers[0].name"},
		"bad header":       {"name: X-Canary", "name: \"a b\"", "routes[0].canary[0].when.headers[0].name"},
		"value and prefix": {`value: "1"`, `value: "1", prefix: "2"`, "routes[0].canary[0].when.headers[0].prefix"},
		"public identity":  {"{auth: {providers: [k]}}", "{auth: {public: true}}", "routes[0].canary[0].when has identity conditions"},
		"unknown key":      {"when: {roles", "when: {groups: [x], roles", "groups"},
		"transcode h2": {"    plugins: {auth: {providers: [k]}}\n", "    plugins: {auth: {providers: [k]}}\n    transcode: {services: [a.B]}\n",
			`cluster "b" must have protocol h2 or h2c`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decode(t, strings.Replace(doc, c.old, c.new, 1))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want %q", err, c.want)
			}
		})
	}
	// On a public route, split_by.identity falls back to a random draw, and
	// header conditions are fine.
	public := strings.Replace(doc, "{auth: {providers: [k]}}", "{auth: {public: true}}", 1)
	public = strings.Replace(public, "roles: [beta], auth_methods: [api_key], ", "", 1)
	if _, err := decode(t, public); err != nil {
		t.Errorf("public route: %v", err)
	}
}

// lane checks the clusters and routes and lists at most 100 problems of its
// own; those it leaves out are counted along with quay's.
func TestValidateCountsWhatItOmits(t *testing.T) {
	cfg, err := decode(t, valid)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 150 {
		r := cfg.Routes[0]
		r.Name, r.Cluster = fmt.Sprintf("r%d", i), "missing" // one problem of lane's
		cfg.Routes = append(cfg.Routes, r)
	}
	var lanes, all *veto.Error
	if !errors.As(cfg.Lane().Validate(), &lanes) || lanes.Omitted == 0 {
		t.Fatalf("lane omits nothing: %v", lanes)
	}
	cfg.Routes[0].Plugins.Auth = nil // one of quay's
	if !errors.As(cfg.Validate(), &all) {
		t.Fatal("accepted")
	}
	if got, want := len(all.Violations)+all.Omitted, len(lanes.Violations)+lanes.Omitted+1; got != want || len(all.Violations) != 100 {
		t.Errorf("%d problems with %d listed, want %d", got, len(all.Violations), want)
	}
}

func TestRegistration(t *testing.T) {
	cfg, err := decode(t, valid+"\nregistration: {enabled: true, address: \"gateway-1:8080\", consul: {token: agent-secret}}\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.WithdrawTimeout(); got != 5*time.Second {
		t.Errorf("withdraw timeout %v", got)
	}
	cfg.Lifecycle.WithdrawTimeout = 3 * time.Second
	if got := cfg.WithdrawTimeout(); got != 3*time.Second {
		t.Errorf("lifecycle's withdraw timeout became %v", got)
	}
	// A registration under way and the withdrawal after it fit in it.
	if got := cfg.ServiceConfig().Announce.Timeout; got != time.Second {
		t.Errorf("announce timeout %v within lifecycle's", got)
	}
	if data, err := cfg.Redacted(); err != nil || strings.Contains(string(data), "agent-secret") {
		t.Errorf("redacted: %v\n%s", err, data)
	}
	for name, c := range map[string]struct{ section, want string }{
		"no address":  {`{enabled: true}`, "registration.address"},
		"wildcard":    {`{enabled: true, address: "0.0.0.0:8080"}`, "registration.address"},
		"no host":     {`{enabled: true, address: ":8080"}`, "registration.address"},
		"named port":  {`{enabled: true, address: "gateway:http"}`, "registration.address"},
		"slow":        {`{enabled: true, address: "gateway:8080", announce: {timeout: 15s}}`, "registration.announce.timeout"},
		"agent":       {`{enabled: true, address: "gateway:8080", consul: {addr: "consul:8500"}}`, "registration.consul.addr"},
		"negative":    {`{enabled: true, address: "gateway:8080", announce: {timeout: -1s}}`, "registration.announce.timeout"},
		"disabled":    {`{enabled: false, address: "nonsense", consul: {addr: "consul:8500", ttl: -1s}, announce: {timeout: -1s}}`, ""},
		"unknown key": {`{enabled: true, addres: x}`, "addres"},
	} {
		_, err := decode(t, valid+"\nregistration: "+c.section+"\n")
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func TestTLSPassthroughValidation(t *testing.T) {
	const doc = `
listeners:
  - name: public
    address: ":443"
    tls: {cert_file: a.crt, key_file: a.key}
    tls_passthrough: {"turn.example.test": relay}
    sites: [{action: deny}]
admin: {address: "127.0.0.1:9901"}
clusters: [{name: relay, endpoints: [{address: "127.0.0.1:5349"}]}]
`
	if _, err := decode(t, doc); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"turn.example.test", "*.example.test"}, {"turn.example.test", "TURN.example.test"}, {"turn.example.test", "127.0.0.1"},
		{"tls: {cert_file: a.crt, key_file: a.key}", ""}, {"name: relay", "name: other"}, {"name: relay", "name: relay, tls: true"},
	} {
		if _, err := decode(t, strings.Replace(doc, change[0], change[1], 1)); err == nil || !strings.Contains(err.Error(), "tls_passthrough") {
			t.Errorf("%v: %v", change, err)
		}
	}
}
