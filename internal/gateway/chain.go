package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/luminyra/lane"
	"github.com/luminyra/seal"
	"github.com/luminyra/trans"
)

// wrap is lane's Options.Wrap. It runs during Apply for every route.
func (g *Gateway) wrap(route lane.Route, next http.Handler) (http.Handler, error) {
	if name, ok := strings.CutPrefix(route.Name, internalRoutePrefix); ok {
		// Only the gateway's own connections reach an internal route; any
		// client can name its host.
		host := internalHost(name)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !isInternal(r.Context()) || r.Header.Get(headerRoute) != host {
				reject(w, r, http.StatusNotFound, trans.NotFound, "no route matches the request")
				return
			}
			next.ServeHTTP(w, r)
		}), nil
	}
	plan := g.building.routes[route.Name]
	if plan == nil {
		return nil, fmt.Errorf("no plan for route %q", route.Name)
	}
	p := plan.route.Plugins

	h := next
	if plan.transcoder != nil {
		h = plan.transcoder.handler(next)
	}
	if plan.perSubject != nil {
		h = trans.LimitKeyed(plan.perSubject, subjectKey)(h)
	}
	if !p.Auth.Public {
		h = authenticate(plan, h)
	}
	if plan.perIP != nil {
		h = trans.LimitKeyed(plan.perIP, g.ipKey)(h)
	}
	if plan.global != nil {
		h = trans.Limit(plan.global)(h)
	}
	if plan.bulkhead != nil {
		h = trans.Bulkhead(plan.bulkhead)(h)
	}
	if p.CORS != nil {
		h = trans.CORS(p.CORS.Trans())(h)
	}
	chain := h
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isInternal(r.Context()) {
			// An internal call whose route a reload removed must not fall
			// through to a route for clients.
			reject(w, r, http.StatusNotFound, trans.NotFound, "no route matches the request")
			return
		}
		r.Header[HeaderClientIP] = []string{g.clientIP(r)}
		grpcErrors(w, r, func(w http.ResponseWriter) { chain.ServeHTTP(w, r) })
	}), nil
}

// clientIP returns the client's address, behind trusted proxies the one they
// report.
func (g *Gateway) clientIP(r *http.Request) string {
	if len(g.opts.TrustedProxies) == 0 {
		return trans.RemoteIP(r)
	}
	var ip string
	g.trusted(http.HandlerFunc(func(_ http.ResponseWriter, inner *http.Request) {
		ip = trans.RemoteIP(inner)
	})).ServeHTTP(nil, r)
	return ip
}

// ipKey limits IPv4 clients by address and IPv6 clients by their /64, which
// one client commonly controls.
func (g *Gateway) ipKey(r *http.Request) string {
	ip := r.Header.Get(HeaderClientIP)
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		prefix, _ := a.Prefix(64)
		return prefix.String()
	}
	return ip
}

func subjectKey(r *http.Request) string {
	if c, ok := seal.FromContext(r.Context()); ok {
		return c.Issuer + "\x00" + c.Tenant + "\x00" + c.Subject
	}
	return ""
}

func userAttr(subject string) slog.Attr { return slog.String("user.id", subject) }

type internalKey struct{}

func isInternal(ctx context.Context) bool { return ctx.Value(internalKey{}) != nil }

func isNativeGRPC(h http.Header) bool {
	rest, ok := strings.CutPrefix(h.Get("Content-Type"), "application/grpc")
	return ok && (rest == "" || rest[0] == '+' || rest[0] == ';')
}

// rejection is an error response that the gateway makes.
type rejection struct{ problem trans.Problem }

func (e *rejection) Error() string           { return "quay: " + e.problem.Message }
func (e *rejection) Problem() *trans.Problem { p := e.problem; return &p }

func reject(w http.ResponseWriter, r *http.Request, status int, code trans.Code, message string) {
	trans.WriteError(w, r, &rejection{trans.Problem{Status: status, Code: code, Message: message}})
}

// grpcErrors runs serve so that the error responses that middleware writes
// reach gRPC and gRPC-Web clients as a gRPC status.
func grpcErrors(w http.ResponseWriter, r *http.Request, serve func(http.ResponseWriter)) {
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "application/grpc") {
		serve(w)
		return
	}
	serve(&grpcWriter{ResponseWriter: w, contentType: ct})
}

type grpcWriter struct {
	http.ResponseWriter
	contentType string
	replaced    bool
}

func (w *grpcWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *grpcWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }

func (w *grpcWriter) WriteHeader(status int) {
	h := w.Header()
	if status < 400 || strings.HasPrefix(h.Get("Content-Type"), "application/grpc") {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.replaced = true
	code := trans.Unknown
	switch status {
	case http.StatusUnauthorized:
		code = trans.Unauthenticated
	case http.StatusForbidden:
		code = trans.PermissionDenied
	case http.StatusTooManyRequests, http.StatusRequestEntityTooLarge:
		code = trans.ResourceExhausted
	case http.StatusServiceUnavailable, http.StatusBadGateway:
		code = trans.Unavailable
	case http.StatusGatewayTimeout:
		code = trans.DeadlineExceeded
	case http.StatusNotFound:
		code = trans.Unimplemented
	}
	h.Del("Content-Length")
	h.Set("Content-Type", w.contentType)
	h.Set("Grpc-Status", strconv.Itoa(int(code)))
	h.Set("Grpc-Message", http.StatusText(status))
	w.ResponseWriter.WriteHeader(http.StatusOK)
}

func (w *grpcWriter) Write(b []byte) (int, error) {
	if w.replaced {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

// ClientIP returns the client address of r, behind trusted proxies the one
// they report.
func (g *Gateway) ClientIP(r *http.Request) string { return g.clientIP(r) }
