package gateway

import (
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/luminyra/lane"
	"github.com/luminyra/resil"
	"github.com/luminyra/trans"
)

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
	transcodes, timeout := b.route.Transcode != nil, b.route.Timeout
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			permit, err := breaker.Allow()
			if err != nil {
				if open, ok := errors.AsType[*resil.OpenError](err); ok {
					w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(open.RetryAfter.Seconds())))))
				}
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgCircuitOpen)
				return
			}
			ctx, outcome := lane.WithOutcome(r.Context())
			r = r.WithContext(ctx)
			sw := &statusWriter{ResponseWriter: w}
			var body *timedBody
			if transcodes && !isNativeGRPC(r.Header) && r.Body != nil {
				body = &timedBody{ReadCloser: r.Body, start: time.Now()}
				r.Body = body
			}
			failed := true // unless next returns: it panics to abort a response
			defer func() {
				switch {
				case r.Context().Err() != nil:
					permit.Ignore() // A client that left says nothing about the upstream.
				case outcome.Inconclusive(), body != nil && sw.expired() && body.late(r.Header, timeout):
					permit.Ignore() // Nor does one that was slow, or did not want to wait.
				case failed:
					permit.Failure()
				default:
					permit.Success()
				}
			}()
			next.ServeHTTP(sw, r)
			failed = sw.failed()
		})
	}, nil
}

// timedBody is the body of a request that quay turns into a gRPC call, whose
// deadline is quay's own to lane, and includes the time that the body takes.
type timedBody struct {
	io.ReadCloser
	start  time.Time
	waited atomic.Int64
}

func (b *timedBody) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := b.ReadCloser.Read(p)
	b.waited.Add(int64(time.Since(start)))
	return n, err
}

// late reports whether the client is why a call passed its deadline: it set
// one shorter than the route's, which may have passed by now, or spent most of
// the time on sending the body.
func (b *timedBody) late(h http.Header, timeout time.Duration) bool {
	limit, ok := lane.ClientDeadline(h)
	return ok && (timeout == 0 || limit < timeout) && time.Since(b.start) >= limit/2 || timeout > 0 && b.waited.Load() > int64(timeout/2)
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
	switch w.status() {
	case trans.Unknown, trans.DeadlineExceeded, trans.Internal, trans.Unavailable, trans.DataLoss:
		return true
	}
	return false
}

// expired reports whether the response says that a deadline passed.
func (w *statusWriter) expired() bool {
	return w.code == http.StatusGatewayTimeout || w.code == http.StatusRequestTimeout || w.status() == trans.DeadlineExceeded
}

// status returns the gRPC status of the response, or OK without one.
func (w *statusWriter) status() trans.Code {
	h := w.Header()
	status := h.Get("Grpc-Status")
	if status == "" {
		if v := h[http.TrailerPrefix+"Grpc-Status"]; len(v) > 0 {
			status = v[0]
		}
	}
	code, err := strconv.ParseUint(status, 10, 8)
	if err != nil {
		return trans.OK
	}
	return trans.Code(code)
}
