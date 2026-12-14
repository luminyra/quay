package gateway

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/luminyra/resil"
	"github.com/luminyra/trans"
)

var errUpstreamFailed = errors.New("quay: the upstream failed")

func breakerPolicy(g *Gateway, b *routeBuild) (trans.Middleware, error) {
	cfg := b.route.Plugins.CircuitBreaker
	if cfg == nil {
		return nil, nil
	}
	breaker, err := shared(b, "circuit_breaker", *cfg, func() (*resil.Breaker, error) {
		return resil.NewBreaker(g.breakerConfig(b.route.Name, cfg.Resil()))
	})
	if err != nil {
		return nil, err
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served := false
			err := breaker.Do(r.Context(), func(ctx context.Context) error {
				served = true
				sw := &statusWriter{ResponseWriter: w}
				next.ServeHTTP(sw, r)
				// A client that left says nothing about the upstream.
				if ctx.Err() != nil {
					return context.Cause(ctx)
				}
				if sw.failed() {
					return errUpstreamFailed
				}
				return nil
			})
			if err != nil && !served && r.Context().Err() == nil {
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgCircuitOpen)
			}
		})
	}, nil
}

// statusWriter notes how a request was answered.
type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 && code >= 200 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController flush and hijack.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// failed reports whether the response blames the server: a 5xx that says it
// cannot serve, or a gRPC status that does, in the headers or the trailers.
func (w *statusWriter) failed() bool {
	switch w.code {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	h := w.Header()
	status := h.Get("Grpc-Status")
	if status == "" {
		if v := h[http.TrailerPrefix+"Grpc-Status"]; len(v) > 0 {
			status = v[0]
		}
	}
	switch code, err := strconv.Atoi(status); {
	case err != nil:
		return false
	default:
		switch trans.Code(code) {
		case trans.Unknown, trans.DeadlineExceeded, trans.Internal, trans.Unavailable, trans.DataLoss:
			return true
		}
		return false
	}
}
