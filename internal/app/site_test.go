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
