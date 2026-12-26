package config_test

import (
	"testing"

	"github.com/luminyra/quay/internal/config"
)

func validate(t *testing.T, doc string) error {
	t.Helper()
	cfg := new(config.Config)
	if err := config.Decode(toTOML(t, doc), cfg); err != nil {
		t.Fatal(err)
	}
	return cfg.Validate()
}

func TestListenerValidation(t *testing.T) {
	doc := func(listener string) string {
		return `
listeners: [` + listener + `]
admin: {disabled: true}
clusters: [{name: db, endpoints: [{address: "127.0.0.1:1"}]}]
`
	}
	const tcp = `{name: l, address: ":1", tcp: {cluster: db}`
	acme := func(body string) string { return tcp + `, tls: {` + body + `}}` }
	const ok = `acme: {domains: [a.example.com], cache_dir: /tmp/x, accept_tos: true}`
	for name, listener := range map[string]string{
		"tcp":  tcp + "}",
		"acme": acme(ok),
	} {
		if err := validate(t, doc(listener)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, listener := range map[string]string{
		"no cluster":       `{name: l, address: ":1", tcp: {cluster: none}}`,
		"negative idle":    `{name: l, address: ":1", tcp: {cluster: db, idle_timeout: -1s}}`,
		"negative max":     `{name: l, address: ":1", tcp: {cluster: db, max_connections: -1}}`,
		"http setting":     tcp + `, max_header_bytes: 1}`,
		"http connections": tcp + `, max_connections: 1}`,
		"http needs route": `{name: l, address: ":1"}`,
		"acme and files":   acme(ok + `, cert_file: a, key_file: b`),
		"acme and mtls":    acme(ok + `, client_ca_file: a`),
		"no domains":       acme(`acme: {cache_dir: /tmp/x, accept_tos: true}`),
		"wildcard":         acme(`acme: {domains: ["*.example.com"], cache_dir: /tmp/x, accept_tos: true}`),
		"no cache":         acme(`acme: {domains: [a.example.com], accept_tos: true}`),
		"terms":            acme(`acme: {domains: [a.example.com], cache_dir: /tmp/x}`),
		"plain directory":  acme(`acme: {domains: [a.example.com], cache_dir: /tmp/x, accept_tos: true, directory_url: "http://ca"}`),
	} {
		if err := validate(t, doc(listener)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLimitsValidation(t *testing.T) {
	doc := func(limits, listener string) string {
		return `
listeners: [{name: l, address: ":1"` + listener + `}]
admin: {disabled: true}
limits: {` + limits + `}
clusters: [{name: web, endpoints: [{address: "127.0.0.1:1"}]}]
routes: [{name: r, cluster: web, plugins: {auth: {public: true}}}]
`
	}
	if err := validate(t, doc("max_requests: 4000, max_requests_per_ip: 200, per_ip: {rate: 100, burst: 400}", ", max_connections: 4000, max_connections_per_ip: 100")); err != nil {
		t.Error(err)
	}
	for _, limits := range []string{"max_requests: -1", "max_requests_per_ip: -1", "per_ip: {burst: 1}", "per_ip: {rate: 1, burst: 1, max_keys: -1}", "per_ip: {rate: 1, shared: true}"} {
		if err := validate(t, doc(limits, "")); err == nil {
			t.Errorf("%s: accepted", limits)
		}
	}
	for _, listener := range []string{", max_connections: -1", ", max_connections_per_ip: -1"} {
		if err := validate(t, doc("", listener)); err == nil {
			t.Errorf("%s: accepted", listener)
		}
	}
}

func TestPluginValidation(t *testing.T) {
	doc := func(plugin string) string {
		return `
listeners: [{name: l, address: ":1"}]
admin: {address: ":2", write_token: "0123456789abcdef"}
clusters: [{name: web, endpoints: [{address: "127.0.0.1:1"}]}]
routes: [{name: r, cluster: web, plugins: {auth: {public: true}, ` + plugin + `}}]
`
	}
	if err := validate(t, doc(`external_auth: {url: "http://a/b", upstream_headers: [X-Role]}`)); err != nil {
		t.Error(err)
	}
	for name, plugin := range map[string]string{
		"relative url": `external_auth: {url: "/check"}`,
		"scheme":       `external_auth: {url: "ftp://a"}`,
		"timeout":      `external_auth: {url: "http://a", timeout: -1s}`,
		"header":       `external_auth: {url: "http://a", headers: ["a b"]}`,
		"identity":     `external_auth: {url: "http://a", upstream_headers: [Identity-Subject]}`,
		"legacy":       `external_auth: {url: "http://a", upstream_headers: [X-Quay-Subject]}`,
		"host":         `external_auth: {url: "http://a", upstream_headers: [host]}`,
		"cache ttl":    `cache: {}`,
		"cache size":   `cache: {ttl: 1s, max_bytes: -1}`,
		"cache vary":   `cache: {ttl: 1s, vary: ["a b"]}`,
		"breaker":      `circuit_breaker: {failure_rate: 2}`,
		"per subject":  `max_concurrency_per_subject: 1`, // on a public route
		"negative":     `max_concurrency_per_subject: -1`,
	} {
		if err := validate(t, doc(plugin)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	short := new(config.Config)
	if err := config.Decode([]byte(`admin = {address = ":2", write_token = "short"}`), short); err != nil {
		t.Fatal(err)
	}
	if err := short.Validate(); err == nil {
		t.Error("a short write token was accepted")
	}
}
