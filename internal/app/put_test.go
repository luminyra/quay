package app_test

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestPutConfig(t *testing.T) {
	const token = "0123456789abcdef-token"
	doc := func(path string) string {
		return `
listeners: [{name: public, address: "127.0.0.1:0"}]
admin: {address: "127.0.0.1:0", write_token: "` + token + `"}
clusters: [{name: web, endpoints: [{address: "127.0.0.1:1"}]}]
routes:
  - name: web
    match: {prefix: ` + path + `}
    cluster: web
    plugins: {auth: {public: true}}
`
	}
	q := start(t, doc("/one"))
	put := func(body, bearer string) response {
		t.Helper()
		return do(t, client, http.MethodPut, "http://"+q.addrs["admin"].String()+"/config", body, "Authorization", "Bearer "+bearer)
	}
	served := func(path string) bool {
		return do(t, client, "GET", "http://"+q.addrs["public"].String()+path, "").status != http.StatusNotFound
	}
	file := func() string {
		data, err := os.ReadFile(q.config)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	if res := put(doc("/two"), "wrong"); res.status != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", res.status)
	}
	for name, body := range map[string]string{
		"not yaml":    "{",
		"invalid":     "listeners: []",
		"unbuildable": strings.Replace(doc("/two"), "public: true}}", "public: true}, cors: {}}", 1),
	} {
		if res := put(body, token); res.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, res.status, res.body)
		}
		if file() != doc("/one") || !served("/one") {
			t.Fatalf("%s: the previous configuration was not kept", name)
		}
	}
	if res := put(strings.Repeat("#", 2<<20), token); res.status != http.StatusBadRequest {
		t.Errorf("too large: %d", res.status)
	}
	if res := put(doc("/two"), token); res.status != 200 {
		t.Fatalf("%d %s", res.status, res.body)
	}
	if file() != doc("/two") || !served("/two") || served("/one") {
		t.Error("the new configuration is not in effect")
	}
	if cfg := q.admin("GET", "/config").body; strings.Contains(cfg, token) {
		t.Error("GET /config shows the write token")
	}
}
