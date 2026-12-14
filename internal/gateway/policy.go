package gateway

import (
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
// Preflight requests need no credentials, so CORS comes before authentication,
// and limits by address also bound attempts to guess credentials. Limits by
// subject need to know it, so they come after.
var policies = []policy{
	{"cors", corsPolicy},
	{"max_concurrency", concurrencyPolicy},
	{"rate_limit.global", globalLimitPolicy},
	{"rate_limit.per_ip", ipLimitPolicy},
	{"auth", authPolicy},
	{"rate_limit.per_subject", subjectLimitPolicy},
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

func globalLimitPolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	rl := b.route.Plugins.RateLimit
	if rl == nil || rl.Global == nil {
		return nil, nil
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
	v, err := keyedLimiter(b, "rate_limit.per_ip", rl.PerIP)
	if err != nil {
		return nil, err
	}
	return trans.LimitKeyed(v, g.ipKey), nil
}

func authPolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	a := b.route.Plugins.Auth
	if a.Public {
		return nil, nil
	}
	return authenticate(b.providers, a.Scopes), nil
}

func subjectLimitPolicy(_ *Gateway, b *routeBuild) (trans.Middleware, error) {
	rl := b.route.Plugins.RateLimit
	if rl == nil || rl.PerSubject == nil {
		return nil, nil
	}
	v, err := keyedLimiter(b, "rate_limit.per_subject", rl.PerSubject)
	if err != nil {
		return nil, err
	}
	return trans.LimitKeyed(v, subjectKey), nil
}
