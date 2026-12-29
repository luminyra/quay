package app

import (
	"github.com/luminyra/quay/internal/config"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestListenerSites(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(root+"/index.html", []byte("spa"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", root+"/escape"); err != nil {
		t.Fatal(err)
	}
	h := siteHandler(config.Listener{MaxBodyBytes: 3, Sites: []config.Site{
		{Host: "app", Action: "static", Root: root, SPA: true},
		{Host: "api", Path: "^/admin", Action: "deny"},
		{Host: "api", Action: "gateway", Prefix: "/v1", Target: "internal"},
	}}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "internal" || r.RequestURI != "/v1/x" {
			t.Error(r.RequestURI)
		}
		w.WriteHeader(204)
	}))
	for _, tt := range []struct {
		url, body string
		unknown   bool
		code      int
	}{
		{"app/login", "", false, 200}, {"app/assets/no", "", false, 404}, {"app/escape", "", false, 200}, {"app/%2e%2e/x", "", false, 404}, {"bad/x", "", false, 404}, {"api/%61dmin", "", false, 404}, {"api/x", "abc", true, 204}, {"api/x", "abcd", true, 413}, {"api/x", "abcd", false, 413},
	} {
		r := httptest.NewRequest("GET", "http://"+tt.url, strings.NewReader(tt.body))
		if tt.unknown {
			r.ContentLength = -1
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tt.code || w.Code == 200 && w.Body.String() != "spa" {
			t.Errorf("%s: %d", tt.url, w.Code)
		}
	}
}

func TestEdgeSites(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(root+"/docs", 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"docs/index.html": "docs", "index.html": "app", "404.html": "missing", "fallback.html": "check"} {
		if err := os.WriteFile(root+"/"+name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := siteHandler(config.Listener{Sites: []config.Site{
		{Path: "^/en/", Action: "redirect", Strip: "/en", AppendPath: true, Status: 308},
		{Host: "old", Action: "redirect", Target: "https://new", AppendPath: true, Status: 308},
		{Path: "^/v1/payments$", Method: "POST", Action: "deny", Status: 403},
		{Path: "^/v1/", Action: "gateway", MaxBodyBytes: 2},
		{Path: "^/app/", Action: "static", Root: root, Strip: "/app", SPA: true},
		{Path: "^/check/", Action: "static", Root: root, Fallback: "fallback.html"},
		{Path: "^/.+/$", Action: "redirect", AppendPath: true, TrimSlash: true, Status: 301},
		{Action: "static", Root: root, DirectoryIndex: true, NotFound: "404.html"},
	}}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		method, url    string
		code           int
		location, body string
	}{
		{"GET", "new/en/x?y=2", 308, "/x?y=2", ""},
		{"GET", "old/a%20b?q=a%2Bb", 308, "https://new/a%20b?q=a%2Bb", ""},
		{"GET", "new/docs/?x=1", 301, "/docs?x=1", ""},
		{"GET", "new/docs", 200, "", "docs"},
		{"GET", "new/no", 404, "", "missing"},
		{"GET", "new/app/deep", 200, "", "app"},
		{"GET", "new/app/assets/no", 404, "", ""},
		{"GET", "new/check/id", 200, "", "check"},
		{"POST", "new/v1/payments", 403, "", ""},
		{"GET", "new/v1/payments", 204, "", ""},
		{"POST", "new/v1/upload", 413, "", ""},
	} {
		r := httptest.NewRequest(tc.method, "https://"+tc.url, nil)
		if tc.method == "POST" {
			r.ContentLength = 3
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || w.Header().Get("Location") != tc.location || tc.body != "" && w.Body.String() != tc.body {
			t.Errorf("%s %s: %d %s %s", tc.method, tc.url, w.Code, w.Header().Get("Location"), w.Body.String())
		}
	}
}
