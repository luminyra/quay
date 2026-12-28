package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/luminyra/quay/internal/config"
)

func TestLocalProxyMapsConsoleResponse(t *testing.T) {
	const internal = "http://console.local"
	const public = "https://console.example"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/form?tab=1" || r.Header.Get("Origin") != internal || r.Header.Get("X-Forwarded-Proto") != "https" || r.Header.Get("Cookie") != "session=one" {
			t.Errorf("unexpected upstream request: path=%s origin=%q proto=%q cookie=%q", r.URL.RequestURI(), r.Header.Get("Origin"), r.Header.Get("X-Forwarded-Proto"), r.Header.Get("Cookie"))
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Location", internal+"/home")
		w.Header().Set("ETag", "old")
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "two"})
		io.WriteString(w, internal+"/api/home")
	}))
	defer upstream.Close()
	h := siteHandler(config.Listener{Sites: []config.Site{{Host: "console.example", Path: "^/console/", Action: "local_proxy", Target: strings.TrimPrefix(upstream.URL, "http://"), Origin: internal, PublicOrigin: public, Strip: "/console", Cookie: "session", FormPath: "^/form$", EndpointPrefix: "/api/", Headers: map[string]string{"X-Console": "active"}}}}, http.NotFoundHandler())
	req := httptest.NewRequest(http.MethodPost, public+"/console/form?tab=1", nil)
	req.Header.Set("Origin", public)
	req.AddCookie(&http.Cookie{Name: "session", Value: "one"})
	req.AddCookie(&http.Cookie{Name: "other", Value: "unrelated"})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	res := rr.Result()
	defer res.Body.Close()
	body := rr.Body.String()
	cookies := res.Cookies()
	if res.StatusCode != http.StatusOK || body != public+"/api/home" || res.Header.Get("Location") != public+"/home" || res.Header.Get("Content-Length") != strconv.Itoa(len(body)) || res.Header.Get("ETag") != "" || res.Header.Get("X-Console") != "active" {
		t.Errorf("unexpected console response: %d %v %q", res.StatusCode, res.Header, body)
	}
	if len(cookies) != 1 || cookies[0].Value != "two" || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Errorf("unexpected response cookies: %v", cookies)
	}
}
