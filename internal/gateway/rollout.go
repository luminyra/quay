package gateway

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"

	"github.com/luminyra/lane"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/seal/pass"
	"github.com/luminyra/sl"
	"github.com/luminyra/trans"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Gradual rollout: a route's canary rules and split_by.identity choose the
// cluster from who the caller is. They run after authentication, which lane's
// own matching and split_by come before, and hand the choice to lane with
// lane.WithCluster, which also reaches the internal route of a transcode
// route.

// Reasons for the cluster of a request, as the quay.rollout attribute and
// the rollout log field name them.
const (
	rolloutRoute  = "route"  // lane chose: the route's cluster or split
	rolloutCanary = "canary" // a canary rule matched
	rolloutSplit  = "split"  // split_by.identity chose a share
)

// rollout records how the request's cluster was chosen, for the metrics and
// the cache key. ServeHTTP attaches one while some route is steered.
type rollout struct {
	reason  string
	cluster string // as configured
}

type rolloutKey struct{}

func rolloutOf(ctx context.Context) *rollout {
	ro, _ := ctx.Value(rolloutKey{}).(*rollout)
	return ro
}

// steering chooses the cluster of a route's requests.
type steering struct {
	route  string
	canary []canaryRule
	by     string // split_by.identity, or ""
	shares []share
	total  uint64
}

type canaryRule struct {
	cluster, lane string // as configured, and lane's name
	when          config.When
	headers       []lane.HeaderMatch // canonical names
}

type share struct {
	cluster, lane string
	upto          uint64 // cumulative weight
}

func rolloutPolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	r := b.route
	if !r.Steered() {
		return nil, nil
	}
	laneName := func(name string) string { return cmp.Or(b.s.renamed[name], name) }
	s := &steering{route: r.Name}
	for _, c := range r.Canary {
		rule := canaryRule{cluster: c.Cluster, lane: laneName(c.Cluster), when: c.When}
		for _, h := range c.When.Headers {
			h.Name = http.CanonicalHeaderKey(h.Name)
			rule.headers = append(rule.headers, h)
		}
		s.canary = append(s.canary, rule)
	}
	if by := r.SplitBy; by != nil && by.Identity != "" {
		s.by = by.Identity
		for _, w := range r.Split {
			if w.Weight > 0 {
				s.total += uint64(w.Weight)
				s.shares = append(s.shares, share{w.Cluster, laneName(w.Cluster), s.total})
			}
		}
	}
	return s.middleware, nil
}

func (s *steering) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		id, authenticated := pass.FromContext(ctx)
		reason, cluster, laneCluster := s.choose(r, id, authenticated)
		if reason == "" {
			next.ServeHTTP(w, r)
			return
		}
		ro := rolloutOf(ctx)
		if ro == nil {
			// A configuration applied while the request arrived; the cache
			// key still needs the choice.
			ro = &rollout{}
			ctx = context.WithValue(ctx, rolloutKey{}, ro)
		}
		ro.reason, ro.cluster = reason, cluster
		sl.AddRequestAttrs(ctx, slog.String("rollout", reason))
		next.ServeHTTP(w, r.WithContext(lane.WithCluster(ctx, laneCluster)))
	})
}

// choose returns why and to which cluster the request goes, or "" when lane
// is to choose.
func (s *steering) choose(r *http.Request, id pass.Identity, authenticated bool) (reason, cluster, laneCluster string) {
	for i := range s.canary {
		if c := &s.canary[i]; c.matches(r, id, authenticated) {
			return rolloutCanary, c.cluster, c.lane
		}
	}
	if s.by == "" || !authenticated {
		return "", "", ""
	}
	key := identityValue(id, s.by)
	if key == "" {
		return "", "", ""
	}
	n := stableHash(s.route, key) % s.total
	i, _ := slices.BinarySearchFunc(s.shares, n+1, func(sh share, n uint64) int { return cmp.Compare(sh.upto, n) })
	return rolloutSplit, s.shares[i].cluster, s.shares[i].lane
}

func identityValue(id pass.Identity, by string) string {
	switch by {
	case "subject":
		return id.Subject
	case "org":
		return id.Org
	case "app":
		return id.App
	case "session":
		return id.Session
	}
	return ""
}

// matches reports whether every condition of the rule that is set holds.
func (c *canaryRule) matches(r *http.Request, id pass.Identity, authenticated bool) bool {
	w := &c.when
	if w.Identities() {
		if !authenticated ||
			!anyOf(w.Subjects, id.Subject) || !anyOf(w.Orgs, id.Org) || !anyOf(w.Apps, id.App) ||
			!anyOf(w.AuthMethods, id.AuthMethod) || !anyOf(w.Platforms, id.Platform) ||
			!overlaps(w.Roles, id.Roles) || !overlaps(w.OrgRoles, id.OrgRoles) {
			return false
		}
	}
	if len(c.headers) == 0 {
		return true
	}
	return slices.ContainsFunc(c.headers, func(h lane.HeaderMatch) bool {
		return slices.ContainsFunc(r.Header[h.Name], func(v string) bool {
			switch {
			case h.Value != "":
				return v == h.Value
			case h.Prefix != "":
				return len(v) >= len(h.Prefix) && v[:len(h.Prefix)] == h.Prefix
			}
			return true
		})
	})
}

// anyOf holds for an unset condition, and otherwise when v is listed.
func anyOf(want []string, v string) bool {
	return len(want) == 0 || v != "" && slices.Contains(want, v)
}

// overlaps holds for an unset condition, and otherwise when have holds any
// value of want.
func overlaps(want, have []string) bool {
	return len(want) == 0 || slices.ContainsFunc(have, func(v string) bool { return slices.Contains(want, v) })
}

// stableHash hashes a route and a key the same in every process and release,
// so that replicas agree and a reload that keeps the weights keeps every
// caller on its share: FNV-1a, then a finalizer that spreads its low bits.
func stableHash(route, key string) uint64 {
	const prime = 1099511628211
	h := uint64(14695981039346656037)
	for _, s := range []string{route, "\x00", key} {
		for i := range len(s) {
			h ^= uint64(s[i])
			h *= prime
		}
	}
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

// served counts the requests that reached a cluster, by route, cluster and
// how the cluster was chosen, so that a canary's errors and latency compare
// with the rest of its route.
type servedCounter struct {
	counter metric.Int64Counter
	opts    sync.Map // servedKey -> metric.AddOption
}

type servedKey struct {
	route, cluster, reason string
	grpc                   bool
	code                   int // the HTTP status, or the gRPC status code
	errType                string
}

func newServedCounter(mp metric.MeterProvider) *servedCounter {
	c, err := mp.Meter("github.com/luminyra/quay").Int64Counter("quay.route.requests", metric.WithUnit("{request}"),
		metric.WithDescription("Requests that reached an upstream cluster, by route, cluster and how the cluster was chosen."))
	if err != nil {
		return nil
	}
	return &servedCounter{counter: c}
}

func (c *servedCounter) add(ctx context.Context, k servedKey) {
	opt, ok := c.opts.Load(k)
	if !ok {
		attrs := []attribute.KeyValue{
			attribute.String("http.route", k.route),
			attribute.String("proxy.upstream.cluster", k.cluster),
			attribute.String("quay.rollout", k.reason),
		}
		switch {
		case !k.grpc:
			attrs = append(attrs, attribute.Int("http.response.status_code", k.code))
		case k.code >= 0:
			attrs = append(attrs, attribute.Int("rpc.grpc.status_code", k.code))
		}
		if k.errType != "" {
			attrs = append(attrs, attribute.String("error.type", k.errType))
		}
		opt, _ = c.opts.LoadOrStore(k, metric.WithAttributeSet(attribute.NewSet(attrs...)))
	}
	c.counter.Add(ctx, 1, opt.(metric.AddOption))
}
