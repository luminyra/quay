package app

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/quay/internal/config"
)

// localProxy bridges a loopback-only console to a fixed local service.
// No browser credentials are passed through except an explicitly named cookie.
func localProxy(s config.Site) http.Handler {
	forms := regexp.MustCompile(s.FormPath)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 125 * time.Second
	return &httputil.ReverseProxy{Transport: transport, Rewrite: func(p *httputil.ProxyRequest) {
		out := p.Out
		out.Host = s.Target
		out.URL.Host = s.Target
		out.URL.Scheme = "http"
		out.URL.Path = strings.TrimPrefix(out.URL.Path, s.Strip)
		out.URL.RawPath = ""
		out.Header.Del("Cookie")
		out.Header.Del("Origin")
		out.Header.Del("Cf-Access-Jwt-Assertion")
		out.Header.Del("Cf-Access-Authenticated-User-Email")
		p.SetXForwarded()
		if s.Host != "" {
			out.Header.Set("X-Forwarded-Proto", "https")
		}
		if s.Cookie != "" {
			if c, err := p.In.Cookie(s.Cookie); err == nil {
				out.AddCookie(c)
			}
		}
		if s.Origin != "" {
			out.Header.Set("Accept-Encoding", "identity")
			origin := p.In.Header.Get("Origin")
			if origin == s.PublicOrigin && forms.MatchString(out.URL.Path) {
				origin = s.Origin
			}
			if origin != "" {
				out.Header.Set("Origin", origin)
			}
		}
	}, ModifyResponse: func(r *http.Response) error {
		h := r.Header
		h.Del("Access-Control-Allow-Origin")
		for k, v := range s.Headers {
			h.Set(k, v)
		}
		if s.Origin == "" {
			return nil
		}
		if loc := h.Get("Location"); strings.HasPrefix(loc, s.Origin+"/") {
			h.Set("Location", s.PublicOrigin+strings.TrimPrefix(loc, s.Origin))
		}
		cookies := r.Cookies()
		h.Del("Set-Cookie")
		for _, c := range cookies {
			c.Secure = true
			c.HttpOnly = true
			c.SameSite = http.SameSiteLaxMode
			h.Add("Set-Cookie", c.String())
		}
		typ := h.Get("Content-Type")
		if r.Request.Method == "HEAD" || !(strings.HasPrefix(typ, "text/html") || strings.HasPrefix(typ, "application/json")) {
			return nil
		}
		defer r.Body.Close()
		const maxSize = 4 << 20
		data, err := io.ReadAll(io.LimitReader(r.Body, maxSize+1))
		if err != nil {
			return err
		}
		if len(data) > maxSize {
			return errors.New("response too large for endpoint mapping")
		}
		data = bytes.ReplaceAll(data, []byte(s.Origin+s.EndpointPrefix), []byte(s.PublicOrigin+s.EndpointPrefix))
		r.Body = io.NopCloser(bytes.NewReader(data))
		r.ContentLength = int64(len(data))
		h.Set("Content-Length", strconv.Itoa(len(data)))
		h.Del("ETag")
		return nil
	}}
}
