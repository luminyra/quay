package gateway

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"log/slog"
	"net/http"
	"strings"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/sl"
	"github.com/luminyra/trans"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// The client policy turns away clients that are too old for the services
// behind a route, by the platform and version that they name, and tells those
// that are getting old that there is an update.

// errorDomain is the domain of the reasons of quay's own errors.
const errorDomain = "quay.luminyra.dev"

// Response headers of a request that passes with a version below the
// recommended one.
const (
	headerUpdate     = "X-Client-Update-Available" // the recommended version
	headerUpgradeURL = "X-Client-Upgrade-Url"
)

// clientRefusal is why a client policy refuses a request.
type clientRefusal struct {
	label   string // in metrics and the log
	reason  string // in the error
	message message
}

var (
	refusedOutdated    = &clientRefusal{"outdated", "CLIENT_OUTDATED", msgClientOutdated}
	refusedUnversioned = &clientRefusal{"unversioned", "CLIENT_VERSION_REQUIRED", msgClientUnversioned}
	refusedPlatform    = &clientRefusal{"unknown_platform", "CLIENT_PLATFORM_UNSUPPORTED", msgClientUnsupported}
)

// clientPolicy is a built entry of client_policies.
type clientPolicy struct {
	platformHeader, versionHeader string // canonical
	platformQuery, versionQuery   string
	refuseUnversioned             bool
	refuseUnknown                 bool
	platforms                     map[string]*clientPlatform
	// unnamed and unknown stand for the platform of a request that names
	// none, or one that platforms lacks.
	unnamed, unknown *clientPlatform
	// vary names the headers, as a value that responses share: its capacity
	// is its length, so that a handler that appends copies it.
	vary []string
}

type clientPlatform struct {
	label                string // in metrics and the log
	minimum, recommended config.Version
	// details are the metadata of an error's ErrorInfo.
	details map[string]string
	// update and upgradeURL are the values of the headers that tell of an
	// update, nil without one, and shared like clientPolicy.vary.
	update, upgradeURL []string
}

// newClientPolicy builds cfg, which must be valid.
func newClientPolicy(cfg config.ClientPolicy) *clientPolicy {
	cfg = cfg.WithDefaults()
	p := &clientPolicy{
		platformHeader:    http.CanonicalHeaderKey(cfg.PlatformHeader),
		versionHeader:     http.CanonicalHeaderKey(cfg.VersionHeader),
		platformQuery:     cfg.PlatformQuery,
		versionQuery:      cfg.VersionQuery,
		refuseUnversioned: cfg.Unversioned == config.ClientRefuse,
		refuseUnknown:     cfg.UnknownPlatform == config.ClientRefuse,
		platforms:         make(map[string]*clientPlatform, len(cfg.Platforms)),
		unnamed:           &clientPlatform{label: "none", details: upgradeDetails("", config.ClientPlatform{UpgradeURL: cfg.UpgradeURL})},
		unknown:           &clientPlatform{label: "unknown", details: upgradeDetails("", config.ClientPlatform{UpgradeURL: cfg.UpgradeURL})},
	}
	p.vary = []string{p.platformHeader + ", " + p.versionHeader}
	for name, c := range cfg.Platforms {
		c.UpgradeURL = cmp.Or(c.UpgradeURL, cfg.UpgradeURL)
		built := &clientPlatform{label: name, details: upgradeDetails(name, c)}
		built.minimum, _ = config.ParseVersion(c.Minimum)
		if c.Recommended != "" {
			built.recommended, _ = config.ParseVersion(c.Recommended)
			built.update = []string{c.Recommended}
			if c.UpgradeURL != "" {
				built.upgradeURL = []string{c.UpgradeURL}
			}
		}
		p.platforms[name] = built
	}
	return p
}

func upgradeDetails(platform string, c config.ClientPlatform) map[string]string {
	details := map[string]string{}
	for _, d := range [][2]string{
		{"platform", platform}, {"minimumVersion", c.Minimum}, {"recommendedVersion", c.Recommended}, {"upgradeUrl", c.UpgradeURL},
	} {
		if d[1] != "" {
			details[d[0]] = d[1]
		}
	}
	return details
}

func clientVersionPolicy(g *Gateway, b *routeBuild) (trans.Middleware, error) {
	name := b.route.Plugins.ClientPolicy
	if name == "" {
		return nil, nil
	}
	p, route := b.s.clients[name], b.route.Name
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isPreflight(r) {
				// Of a route without CORS, whose upstream answers it: a browser
				// names no version in a preflight.
				next.ServeHTTP(w, r)
				return
			}
			h := w.Header()
			if vary := h["Vary"]; len(vary) > 0 {
				h["Vary"] = append(vary, p.vary...)
			} else {
				h["Vary"] = p.vary
			}
			platform, refusal := p.judge(r)
			if refusal != nil {
				g.metrics.clientRefused(r.Context(), route, platform.label, refusal.label)
				sl.AddRequestAttrs(r.Context(), slog.String("client.platform", platform.label), slog.String("client.refused", refusal.label))
				refuseClient(w, r, platform, refusal)
				return
			}
			if platform != nil {
				h[headerUpdate] = platform.update
				if platform.upgradeURL != nil {
					h[headerUpgradeURL] = platform.upgradeURL
				}
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}

// judge returns why the client of r is refused, and its platform. Without a
// refusal the platform is nil, unless the client is to hear of an update.
func (p *clientPolicy) judge(r *http.Request) (*clientPlatform, *clientRefusal) {
	name, version := p.client(r)
	if name == "" {
		if p.refuseUnversioned {
			return p.unnamed, refusedUnversioned
		}
		return nil, nil
	}
	platform := p.platforms[strings.ToLower(name)]
	if platform == nil {
		if p.refuseUnknown {
			return p.unknown, refusedPlatform
		}
		return nil, nil
	}
	v, ok := config.ParseVersion(version)
	switch {
	case !ok && p.refuseUnversioned:
		return platform, refusedUnversioned
	case !ok:
		return nil, nil
	case v.Less(platform.minimum):
		return platform, refusedOutdated
	case platform.update != nil && v.Less(platform.recommended):
		return platform, nil
	}
	return nil, nil
}

// client returns the platform and version that r names.
func (p *clientPolicy) client(r *http.Request) (platform, version string) {
	platform, version = first(r.Header[p.platformHeader]), first(r.Header[p.versionHeader])
	if (platform == "" || version == "") && r.URL.RawQuery != "" && headerless(r) {
		q := r.URL.Query()
		platform = cmp.Or(platform, q.Get(p.platformQuery))
		version = cmp.Or(version, q.Get(p.versionQuery))
	}
	return strings.TrimSpace(platform), version
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// headerless reports whether r may come from a browser's WebSocket or
// EventSource, for which a page cannot set headers.
func headerless(r *http.Request) bool {
	return r.Method == http.MethodGet &&
		(strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || strings.Contains(r.Header.Get("Accept"), "text/event-stream"))
}

func isPreflight(r *http.Request) bool {
	return r.Method == http.MethodOptions && r.Header.Get("Origin") != "" && r.Header.Get("Access-Control-Request-Method") != ""
}

// clientError is the refusal of a client, already in its language.
type clientError struct{ rejection }

func (*clientError) Localized() bool { return true }

// refuseClient answers 426 Upgrade Required as problem details, and a gRPC
// call with FAILED_PRECONDITION, the code that tells a caller not to retry
// until something else has changed. UNAVAILABLE would be retried, and
// UNIMPLEMENTED would blame the method.
func refuseClient(w http.ResponseWriter, r *http.Request, platform *clientPlatform, refusal *clientRefusal) {
	text := translate(r, refusal.message.key, refusal.message.text)
	if g := findGRPCWriter(w); g != nil {
		g.message, g.code = text, trans.FailedPrecondition
		g.details = grpcDetails(trans.FailedPrecondition, text, &errdetails.ErrorInfo{
			Reason: refusal.reason, Domain: errorDomain, Metadata: platform.details,
		})
	} else if r.ProtoMajor == 1 {
		// RFC 9110 requires an Upgrade header in a 426, which names protocols
		// of the connection. The client's is not at fault, so it names the one
		// in use, and nobody switches. HTTP/2 forbids the header.
		w.Header().Set("Upgrade", "HTTP/1.1")
		connection := "Upgrade"
		if r.Close {
			connection = "close, Upgrade" // or net/http replaces it with close
		}
		w.Header().Set("Connection", connection)
	}
	trans.WriteError(w, r, &clientError{rejection{trans.Problem{
		Status: http.StatusUpgradeRequired, Code: trans.FailedPrecondition, Message: text,
		Domain: errorDomain, Reason: refusal.reason,
		Details: []jsontext.Value{errorInfoJSON(refusal.reason, platform.details)},
	}}})
}

// errorInfoJSON encodes the google.rpc.ErrorInfo of a problem.
func errorInfoJSON(reason string, metadata map[string]string) jsontext.Value {
	// A struct of strings always encodes.
	data, _ := json.Marshal(struct {
		Type     string            `json:"@type"`
		Reason   string            `json:"reason"`
		Domain   string            `json:"domain"`
		Metadata map[string]string `json:"metadata,omitempty"`
	}{"type.googleapis.com/google.rpc.ErrorInfo", reason, errorDomain, metadata}, json.Deterministic(true))
	return data
}

// grpcDetails returns the grpc-status-details-bin of a status, or "" when it
// cannot be encoded.
func grpcDetails(code trans.Code, message string, detail proto.Message) string {
	packed, err := anypb.New(detail)
	if err != nil {
		return ""
	}
	data, err := proto.Marshal(&statuspb.Status{Code: int32(code), Message: message, Details: []*anypb.Any{packed}})
	if err != nil {
		return ""
	}
	return base64.RawStdEncoding.EncodeToString(data)
}

func newRefusedCounter(mp metric.MeterProvider) metric.Int64Counter {
	c, err := mp.Meter("github.com/luminyra/quay").Int64Counter("quay.client.refusals", metric.WithUnit("{request}"),
		metric.WithDescription("Requests that a client policy refused, by route, platform and why."))
	if err != nil {
		return nil
	}
	return c
}

// clientRefused counts a refusal. The platform is one of the configuration,
// "unknown" or "none", never what the client sent.
func (m *metrics) clientRefused(ctx context.Context, route, platform, why string) {
	if m == nil || m.refused == nil {
		return
	}
	m.refused.Add(ctx, 1, metric.WithAttributes(
		attribute.String("http.route", route),
		attribute.String("quay.client.platform", platform),
		attribute.String("quay.client.refusal", why),
	))
}
