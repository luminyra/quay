package gateway_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/luminyra/quay/internal/gateway"
)

func TestExternalAuth(t *testing.T) {
	var asked http.Header
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Header.Clone()
		switch r.Header.Get("X-Token") {
		case "good":
			w.Header().Set("X-Role", "admin")
		case "login":
			w.Header().Set("Location", "https://id.test/login")
			w.WriteHeader(http.StatusFound)
		case "broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "not you")
		}
	}))
	defer service.Close()
	g := apply(t, gateway.Options{}, `
clusters: [{name: web, endpoints: [{address: "`+upstream(t)+`"}]}]
routes:
  - name: web
    match: {prefix: /web}
    cluster: web
    plugins:
      auth: {public: true}
      external_auth: {url: "`+service.URL+`/check", headers: [x-token], upstream_headers: [x-role]}
      cache: {ttl: 1m}
  - name: down
    match: {prefix: /down}
    cluster: web
    plugins: {auth: {public: true}, external_auth: {url: "http://127.0.0.1:1"}}
`)
	w := serve(g, "GET", "/web/a?q=1", "X-Token", "good", "X-Role", "forged", "X-Secret", "s")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "X-Role: admin") || strings.Contains(w.Body.String(), "forged") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if asked.Get("X-Forwarded-Method") != "GET" || asked.Get("X-Forwarded-Uri") != "/web/a?q=1" || asked.Get("X-Secret") != "" || asked.Get("X-Role") != "" {
		t.Errorf("the service got %v", asked)
	}
	// A cached response is still authorized request by request.
	if w := serve(g, "GET", "/web/a?q=1", "X-Token", "other"); w.Code != 403 || w.Body.String() != "not you" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := serve(g, "GET", "/web/a", "X-Token", "login"); w.Code != 302 || w.Header().Get("Location") != "https://id.test/login" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	for _, target := range []string{"/web/a", "/down"} {
		if w := serve(g, "GET", target, "X-Token", "broken", "X-Role", "forged"); w.Code != 503 {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
}
