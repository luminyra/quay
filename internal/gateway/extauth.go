package gateway

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/luminyra/seal/pass"
	"github.com/luminyra/trans"
)

const (
	defaultAuthTimeout = 2 * time.Second
	// maxDenialBytes bounds the answer of a rejection that is passed on.
	maxDenialBytes = 64 << 10
)

// denialHeaders are what a rejecting answer may tell the client.
var denialHeaders = []string{"Content-Type", "Location", "Www-Authenticate", "Set-Cookie", "Retry-After", "Cache-Control"}

func externalAuthPolicy(g *Gateway, b *routeBuild) (trans.Middleware, error) {
	cfg := b.route.Plugins.ExternalAuth
	if cfg == nil {
		return nil, nil
	}
	timeout := cmp.Or(cfg.Timeout, defaultAuthTimeout)
	send := []string{"Accept-Language", "X-Request-Id"}
	for _, h := range slices.Concat(identityHeaders, cfg.Headers) {
		if !cfg.ForwardSignature && http.CanonicalHeaderKey(h) == http.CanonicalHeaderKey(pass.HeaderSignature) {
			continue
		}
		send = append(send, http.CanonicalHeaderKey(h))
	}
	var grant, decided []string
	for _, h := range cfg.UpstreamHeaders {
		grant = append(grant, http.CanonicalHeaderKey(h))
		decided = append(decided, dashed(h))
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			ask, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL, nil)
			if err != nil {
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgAuthUnavailable)
				return
			}
			for _, h := range send {
				if v := r.Header[h]; len(v) > 0 {
					ask.Header[h] = slices.Clone(v)
				}
			}
			// The client does not get to say what the service decides.
			for _, h := range []http.Header{r.Header, r.Trailer} {
				for name := range h {
					if slices.Contains(decided, dashed(name)) {
						delete(h, name)
					}
				}
			}
			proto := "http"
			if r.TLS != nil {
				proto = "https"
			}
			ask.Header.Set("X-Forwarded-Method", r.Method)
			ask.Header.Set("X-Forwarded-Uri", r.URL.RequestURI())
			ask.Header.Set("X-Forwarded-Host", r.Host)
			ask.Header.Set("X-Forwarded-Proto", proto)

			res, err := g.authClient.Do(ask)
			if err != nil {
				if r.Context().Err() == nil {
					g.logger.Warn("quay: external authorization", slog.String("route", b.route.Name), slog.Any("error", withoutAddress(err)))
				}
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgAuthUnavailable)
				return
			}
			defer res.Body.Close()
			switch {
			case res.StatusCode/100 == 2:
				_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxDenialBytes))
				for _, h := range grant {
					if v := res.Header[h]; len(v) > 0 {
						r.Header[h] = v
					}
				}
				next.ServeHTTP(w, r)
			case res.StatusCode >= 300 && res.StatusCode < 500:
				for _, h := range denialHeaders {
					if v := res.Header[h]; len(v) > 0 {
						w.Header()[h] = append(w.Header()[h], v...)
					}
				}
				abandon(r)
				w.WriteHeader(res.StatusCode)
				_, _ = io.Copy(w, io.LimitReader(res.Body, maxDenialBytes))
			default:
				g.logger.Warn("quay: external authorization", slog.String("route", b.route.Name), slog.Int("status", res.StatusCode))
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgAuthUnavailable)
			}
		})
	}, nil
}

// withoutAddress returns why a request failed without its address, which may
// hold credentials.
func withoutAddress(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err
	}
	return err
}

// newAuthClient returns the client of external authorization. It does not
// follow redirects: they are answers for the client.
func newAuthClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 256
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
