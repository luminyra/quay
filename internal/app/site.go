package app

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/luminyra/quay/internal/config"
)

func siteHandler(l config.Listener, next http.Handler) http.Handler {
	if len(l.Sites) == 0 && l.MaxBodyBytes == 0 {
		return next
	}
	type rule struct {
		host    string
		pattern *regexp.Regexp
		handler http.Handler
	}
	var rules []rule
	for _, s := range l.Sites {
		var h http.Handler = http.NotFoundHandler()
		switch s.Action {
		case "gateway":
			h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s.Target != "" {
					r.Host = s.Target
				}
				r.URL.Path = s.Prefix + r.URL.Path
				r.URL.RawPath = ""
				r.RequestURI = r.URL.RequestURI()
				next.ServeHTTP(w, r)
			})
		case "static":
			h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveStatic(w, r, s) })
		case "redirect":
			h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				dest := s.Target
				if strings.HasPrefix(dest, "/") && r.URL.RawQuery != "" {
					dest += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, dest, http.StatusFound)
			})
		case "local_proxy":
			h = localProxy(s)
		}
		rules = append(rules, rule{s.Host, regexp.MustCompile(s.Path), h})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(rules) == 0 {
			if checkBody(w, r, l.MaxBodyBytes) {
				next.ServeHTTP(w, r)
			}
			return
		}
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		r.Host = strings.ToLower(host)
		u := r.URL.Path
		if !strings.HasPrefix(u, "/") || u != "/" && path.Clean(u) != strings.TrimSuffix(u, "/") || strings.ContainsAny(u, "%\\\x00") {
			http.NotFound(w, r)
			return
		}
		for _, rule := range rules {
			if (rule.host == "" || strings.EqualFold(rule.host, r.Host)) && rule.pattern.MatchString(u) {
				if checkBody(w, r, l.MaxBodyBytes) {
					rule.handler.ServeHTTP(w, r)
				}
				return
			}
		}
		http.NotFound(w, r)
	})
}

// Validate unknown lengths before any upstream can process a partial upload.
func checkBody(w http.ResponseWriter, r *http.Request, limit int64) bool {
	if limit == 0 {
		return true
	}
	if r.ContentLength > limit {
		w.WriteHeader(413)
		return false
	}
	if r.ContentLength >= 0 {
		return true
	}
	ctrl := http.NewResponseController(w)
	if ctrl.SetReadDeadline(time.Now().Add(2*time.Minute)) == nil {
		defer ctrl.SetReadDeadline(time.Time{})
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			w.WriteHeader(413)
		} else {
			w.WriteHeader(400)
		}
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	r.ContentLength = int64(len(data))
	r.TransferEncoding = nil
	return true
}

func serveStatic(w http.ResponseWriter, r *http.Request, s config.Site) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	// Resolve a release symlink per request. Never follow links outside the root.
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	defer root.Close()
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	asset := strings.HasPrefix(name, "assets/")
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		if asset || !s.SPA {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	cache := "no-cache"
	if asset {
		cache = "public, max-age=31536000, immutable"
	}
	w.Header().Set("Cache-Control", cache)
	for k, v := range s.Headers {
		w.Header().Set(k, v)
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}
