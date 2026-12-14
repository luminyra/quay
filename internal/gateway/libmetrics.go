package gateway

import (
	"iter"
	"strings"

	"github.com/luminyra/obs/otelmemo"
	"github.com/luminyra/obs/otelresil"
	"github.com/luminyra/resil"
)

// observeLibraries records the response caches and circuit breakers of the current
// configuration, by route, as otelmemo and otelresil name them. Both are
// rebuilt when their route changes, so the metrics read the current state on
// each collection instead of registering each one.
func (g *Gateway) observeLibraries() {
	ins := g.opts.Telemetry
	g.resil = otelresil.New(ins)
	g.resil.ObserveBreakers(func() iter.Seq2[string, *resil.Breaker] { return sharedOf[*resil.Breaker](g) })
	if _, err := otelmemo.ObserveAll(ins, func() iter.Seq2[string, otelmemo.Cache] {
		return func(yield func(string, otelmemo.Cache) bool) {
			for route, c := range sharedOf[*responseCache](g) {
				if !yield(route, c) {
					return
				}
			}
		}
	}); err != nil {
		g.logger.Warn("quay: cache metrics", "error", err)
	}
}

// sharedOf yields what the current state's policies keep of type T, by
// route name.
func sharedOf[T any](g *Gateway) iter.Seq2[string, T] {
	return func(yield func(string, T) bool) {
		s := g.current.Load()
		if s == nil {
			return
		}
		for key, v := range s.shared {
			t, ok := v.(T)
			if !ok {
				continue
			}
			// The key is route/policy/fingerprint; neither of the last two
			// contains a slash.
			route := key[:strings.LastIndexByte(key[:strings.LastIndexByte(key, '/')], '/')]
			if !yield(route, t) {
				return
			}
		}
	}
}

// breakerConfig counts the transitions of a route's breaker when metrics are
// recorded.
func (g *Gateway) breakerConfig(route string, cfg resil.BreakerConfig) resil.BreakerConfig {
	if g.resil == nil {
		return cfg
	}
	return g.resil.BreakerConfig(route, cfg)
}
