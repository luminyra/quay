package gateway_test

import (
	"io"
	"log/slog"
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

// The address of the service may hold credentials, so it is not logged.
func TestExternalAuthLogsNoAddress(t *testing.T) {
	var log strings.Builder
	g := apply(t, gateway.Options{Logger: slog.New(slog.NewTextHandler(&log, nil))}, `
clusters: [{name: web, endpoints: [{address: "`+upstream(t)+`"}]}]
routes:
  - name: web
    cluster: web
    plugins: {auth: {public: true}, external_auth: {url: "http://hidden@127.0.0.1:1/?token=hidden"}}
`)
	if w := serve(g, "GET", "/"); w.Code != 503 {
		t.Error(w.Code)
	}
	if got := log.String(); !strings.Contains(got, "external authorization") || strings.Contains(got, "hidden") {
		t.Error(got)
	}
}

// What the service grants reaches the backend whatever the client names in
// Connection, and only what it grants, in any spelling and also not in a
// trailer.
func TestExternalAuthGrantIsTheServices(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("X-User-Role", "restricted") }))
	defer service.Close()
	address, _ := backend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Header.Write(w)
		_ = r.Trailer.Write(w)
	})
	host := front(t, `
clusters: [{name: web, endpoints: [{address: "`+address+`"}]}]
routes: [{name: web, cluster: web, plugins: {auth: {public: true}, external_auth: {url: "`+service.URL+`", upstream_headers: [x-user-role]}}}]
`)
	for name, request := range map[string]string{
		"connection":          "GET / HTTP/1.1\r\nHost: a\r\nConnection: keep-alive, X-User-Role\r\n\r\n",
		"underscores":         "GET / HTTP/1.1\r\nHost: a\r\nX_User_Role: admin\r\nX-User_Role: admin\r\n\r\n",
		"trailer":             "POST / HTTP/1.1\r\nHost: a\r\nTrailer: X-User-Role, X_user_role\r\nTransfer-Encoding: chunked\r\n\r\n0\r\nX-User-Role: admin\r\nX_user_role: admin\r\n\r\n",
		"unannounced trailer": "POST / HTTP/1.1\r\nHost: a\r\nTrailer: X-Sum\r\nTransfer-Encoding: chunked\r\n\r\n0\r\nX-Sum: 1\r\nX-User-Role: admin\r\nIdentity-Subject: admin\r\n\r\n",
	} {
		c := dial(t, host)
		c.send("%s", request)
		body, err := io.ReadAll(c.answer().Body)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(body); !strings.Contains(got, "X-User-Role: restricted") || strings.Contains(got, "admin") {
			t.Errorf("%s: the backend got\n%s", name, got)
		}
		if name == "unannounced trailer" && !strings.Contains(string(body), "X-Sum: 1") {
			t.Errorf("an announced trailer is lost:\n%s", body)
		}
	}
}
