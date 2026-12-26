package gateway

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/luminyra/quay/internal/admission"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/resil"
	"github.com/luminyra/trans"
)

// A policy is one step that requests of a route pass before they reach the
// upstream. build returns the middleware of a route, or nil when the route does
// not use the policy. What it keeps between reloads goes through shared.
type policy struct {
	name  string
	build func(*Gateway, *routeBuild) (trans.Middleware, error)
}

// policies are applied in this order: a request meets the first one first.
//
// The cache and the breaker come last, next to the upstream: every request
// that they see is admitted, and what the cache answers says nothing about the
// upstream. The rollout, which chooses the cluster by the caller, comes after
// every check of the caller and before the cache, whose key holds its choice.
//
// Preflight requests need no credentials, so CORS comes before authentication,
// and before the client policy, whose refusals pages must be able to read. A
// client that is refused for its version costs the least right after, takes
// nothing from the limits and learns to upgrade before it is asked to sign in.
// The limit by address comes before the limit of the whole route: what one
// address is refused does not count for the others, whom it would otherwise
// keep out. Limits by address also bound attempts to guess credentials. Limits by
// subject need to know it, so they come after. The body of a request that may
// pass is waited for after all of them.
var policies = []policy{
	{"cors", corsPolicy},
	{"client_policy", clientVersionPolicy},
	{"max_concurrency", concurrencyPolicy},
	{"rate_limit.per_ip", ipLimitPolicy},
	{"rate_limit.global", globalLimitPolicy},
	{"auth", authPolicy},
	{"rate_limit.per_subject", subjectLimitPolicy},
	{"max_concurrency_per_subject", subjectConcurrencyPolicy},
	{"external_auth", externalAuthPolicy},
	{"body", smallBodyPolicy},
	{"rollout", rolloutPolicy},
	{"cache", cachePolicy},
	{"circuit_breaker", breakerPolicy},
}

// routeBuild is a route that is being built into the state s.
type routeBuild struct {
	route     config.Route
	providers []*provider
	old, s    *state
}

// shared returns what the previous state kept for this route, policy and
// settings, or creates it, so that a reload does not reset what it does not
// change.
func shared[T any](b *routeBuild, policy string, settings any, create func() (T, error)) (T, error) {
	key := b.route.Name + "/" + policy + "/" + fingerprint(settings)
	v, ok := b.old.shared[key].(T)
	if !ok {
		var err error
		if v, err = create(); err != nil {
			return v, err
		}
	}
	b.s.shared[key] = v
	return v, nil
}

func corsPolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	c := b.route.Plugins.CORS
	if c == nil {
		return nil, nil
	}
	return trans.CORS(c.Trans()), nil
}

func concurrencyPolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	n := b.route.Plugins.MaxConcurrency
	if n <= 0 {
		return nil, nil
	}
	v, err := shared(b, "max_concurrency", n, func() (*resil.Bulkhead, error) {
		return resil.NewBulkhead(resil.BulkheadConfig{MaxConcurrent: n})
	})
	if err != nil {
		return nil, err
	}
	return trans.Bulkhead(v), nil
}

func globalLimitPolicy(g *Gateway, b *routeBuild) (trans.Middleware, error) {
	rl := b.route.Plugins.RateLimit
	if rl == nil || rl.Global == nil {
		return nil, nil
	}
	if rl.Global.Shared {
		return g.sharedLimit(b, "rate_limit.global", rl.Global, func(*http.Request) string { return "*" })
	}
	v, err := shared(b, "rate_limit.global", *rl.Global, func() (*resil.Limiter, error) {
		return resil.NewLimiter(rl.Global.Resil())
	})
	if err != nil {
		return nil, err
	}
	return trans.Limit(v), nil
}

const defaultMaxKeys = 100_000

func keyedLimiter(b *routeBuild, policy string, l *config.Limit) (*resil.KeyedLimiter, error) {
	return shared(b, policy, *l, func() (*resil.KeyedLimiter, error) {
		maxKeys := l.MaxKeys
		if maxKeys == 0 {
			maxKeys = defaultMaxKeys
		}
		return resil.NewKeyedLimiter(l.Resil(), maxKeys)
	})
}

func ipLimitPolicy(g *Gateway, b *routeBuild) (trans.Middleware, error) {
	rl := b.route.Plugins.RateLimit
	if rl == nil || rl.PerIP == nil {
		return nil, nil
	}
	return g.ipLimit(b, "rate_limit.per_ip", *rl.PerIP)
}

// ipLimit limits each client by l, and each network by several times as much.
// The client comes first, so that one alone does not use up what its network
// has.
func (g *Gateway) ipLimit(b *routeBuild, policy string, l config.Limit) (trans.Middleware, error) {
	wider := l
	wider.Rate *= admission.NetworkFactor
	wider.Burst *= admission.NetworkFactor
	var by [2]trans.Middleware
	for i, of := range []struct {
		policy string
		limit  config.Limit
		key    func(*http.Request) string
	}{{policy, l, addressKey}, {policy + "/network", wider, networkKey}} {
		if l.Shared {
			var err error
			if by[i], err = g.sharedLimit(b, of.policy, &of.limit, of.key); err != nil {
				return nil, err
			}
			continue
		}
		v, err := keyedLimiter(b, of.policy, &of.limit)
		if err != nil {
			return nil, err
		}
		by[i] = trans.LimitKeyed(v, of.key)
	}
	return func(next http.Handler) http.Handler { return by[0](by[1](next)) }, nil
}

func addressKey(r *http.Request) string {
	address, _ := admission.Keys(clientIPOf(r.Context()))
	return address
}

func networkKey(r *http.Request) string {
	_, network := admission.Keys(clientIPOf(r.Context()))
	return network
}

func authPolicy(g *Gateway, b *routeBuild) (trans.Middleware, error) {
	a := b.route.Plugins.Auth
	if a.Public {
		return nil, nil
	}
	return authenticate(b.providers, *a, b.s.identity, g.logger), nil
}

func subjectLimitPolicy(g *Gateway, b *routeBuild) (trans.Middleware, error) {
	rl := b.route.Plugins.RateLimit
	if rl == nil || rl.PerSubject == nil {
		return nil, nil
	}
	if rl.PerSubject.Shared {
		return g.sharedLimit(b, "rate_limit.per_subject", rl.PerSubject, subjectKey)
	}
	v, err := keyedLimiter(b, "rate_limit.per_subject", rl.PerSubject)
	if err != nil {
		return nil, err
	}
	return trans.LimitKeyed(v, subjectKey), nil
}

// buildEntry returns what every request passes before a route is looked for,
// or nil without limits. The rate comes first: what it refuses takes no place.
func (g *Gateway) buildEntry(l config.Limits, old, s *state) (trans.Middleware, error) {
	var rate trans.Middleware
	if l.PerIP != nil {
		var err error
		if rate, err = g.ipLimit(&routeBuild{old: old, s: s}, "limits.per_ip", *l.PerIP); err != nil {
			return nil, fmt.Errorf("per_ip: %w", err)
		}
	}
	most := admission.Limits{Total: l.MaxRequests, PerClient: l.MaxRequestsPerIP}
	if rate == nil && most == (admission.Limits{}) {
		return nil, nil
	}
	return func(next http.Handler) http.Handler {
		h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			address, network := admission.Keys(clientIPOf(r.Context()))
			leave, why := g.inProgress.Enter(most, address, network)
			switch why {
			case admission.Client:
				reject(w, r, http.StatusTooManyRequests, trans.ResourceExhausted, msgTooManyAtOnce)
				return
			case admission.Full:
				reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgOverloaded)
				return
			}
			defer leave()
			next.ServeHTTP(w, r)
		}))
		if rate != nil {
			h = rate(h)
		}
		return h
	}, nil
}

func subjectConcurrencyPolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	n := b.route.Plugins.MaxConcurrencyPerSubject
	if n <= 0 {
		return nil, nil
	}
	v, err := shared(b, "max_concurrency_per_subject", n, func() (*admission.Counter, error) { return new(admission.Counter), nil })
	if err != nil {
		return nil, err
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			leave, _ := v.Enter(admission.Limits{PerClient: n}, subjectKey(r), "")
			if leave == nil {
				reject(w, r, http.StatusTooManyRequests, trans.ResourceExhausted, msgTooManyAtOnce)
				return
			}
			defer leave()
			next.ServeHTTP(w, r)
		})
	}, nil
}

// sharedLimit limits across replicas. While the store is unreachable, each
// replica enforces the whole limit for itself.
func (g *Gateway) sharedLimit(b *routeBuild, policy string, l *config.Limit, key func(*http.Request) string) (trans.Middleware, error) {
	if g.opts.Counters == nil {
		return nil, errors.New("no shared store: shared_store takes effect at the next start")
	}
	v, err := shared(b, policy, *l, func() (*resil.SharedLimiter, error) {
		// The name keys the counters: replicas with the same rule share
		// them, and a changed rule starts afresh.
		name := b.route.Name + "/" + policy + "/" + fingerprint(*l)
		return resil.NewSharedLimiter(g.opts.Counters, name, resil.SharedLimiterConfig{
			Limit: int(l.Rate), Window: cmp.Or(l.Per, time.Second),
			OnStoreError: func(err error) {
				g.logger.Warn("quay: shared store", slog.String("route", b.route.Name), slog.Any("error", err))
			},
		})
	})
	if err != nil {
		return nil, err
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if k := key(r); k != "" && !v.Allow(r.Context(), k) {
				reject(w, r, http.StatusTooManyRequests, trans.ResourceExhausted, msgRateLimited)
				return
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}
