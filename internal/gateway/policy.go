package gateway

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"time"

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
// subject need to know it, so they come after.
var policies = []policy{
	{"cors", corsPolicy},
	{"client_policy", clientVersionPolicy},
	{"max_concurrency", concurrencyPolicy},
	{"rate_limit.per_ip", ipLimitPolicy},
	{"rate_limit.global", globalLimitPolicy},
	{"auth", authPolicy},
	{"rate_limit.per_subject", subjectLimitPolicy},
	{"external_auth", externalAuthPolicy},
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
	if rl.PerIP.Shared {
		return g.sharedLimit(b, "rate_limit.per_ip", rl.PerIP, g.ipKey)
	}
	v, err := keyedLimiter(b, "rate_limit.per_ip", rl.PerIP)
	if err != nil {
		return nil, err
	}
	return trans.LimitKeyed(v, g.ipKey), nil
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
