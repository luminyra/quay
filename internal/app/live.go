package app

import (
	"context"
	"crypto/tls"
	"log/slog"
	"sync"
	"sync/atomic"
)

type levelHandler struct {
	slog.Handler
	level *slog.LevelVar
}

func (h levelHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.level.Level() && h.Handler.Enabled(ctx, l)
}
func (h levelHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return levelHandler{h.Handler.WithAttrs(a), h.level}
}
func (h levelHandler) WithGroup(g string) slog.Handler {
	return levelHandler{h.Handler.WithGroup(g), h.level}
}

type tlsUpdate struct {
	cfg      *tls.Config
	watchers []func(context.Context) error
}
type liveTLS struct {
	current  atomic.Pointer[tls.Config]
	watchers []func(context.Context) error
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func newLiveTLS(cfg *tls.Config, watchers []func(context.Context) error) *liveTLS {
	c := &liveTLS{watchers: watchers}
	c.current.Store(cfg)
	return c
}

// Delegate client CA selection and ACME challenges to the chosen snapshot.
func (c *liveTLS) outer() *tls.Config {
	outer := c.current.Load().Clone()
	outer.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		cfg := c.current.Load()
		if f := cfg.GetConfigForClient; f != nil {
			if selected, err := f(hello); selected != nil || err != nil {
				return selected, err
			}
		}
		return cfg, nil
	}
	return outer
}
func (c *liveTLS) start() {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	for _, watch := range c.watchers {
		c.wg.Go(func() { _ = watch(ctx) })
	}
}
func (c *liveTLS) replace(u tlsUpdate) {
	c.current.Store(u.cfg)
	c.watchers = u.watchers
	if c.cancel != nil {
		c.cancel()
		c.start()
	}
}
func (c *liveTLS) stop() {
	c.cancel()
	c.wg.Wait()
}
