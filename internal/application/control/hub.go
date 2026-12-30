package control

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/luminyra/quay/internal/release"
)

// Hub tells waiting gateways about a new active revision. Publishing here
// tells it at once; it also reads the store every interval, so that replicas
// of the control plane learn of each other's publications.
type Hub struct {
	store    Store
	interval time.Duration
	logger   *slog.Logger

	mu      sync.Mutex
	active  release.Position
	changed chan struct{} // closed when active changes
	loaded  bool
}

// NewHub builds a Hub polling store every 2 seconds.
func NewHub(store Store, logger *slog.Logger) *Hub {
	return &Hub{store: store, interval: 2 * time.Second, logger: logger, changed: make(chan struct{})}
}

// SetInterval overrides the store polling interval (used by tests).
func (h *Hub) SetInterval(d time.Duration) { h.interval = d }

// Set records the active revision, at p. Positions only grow, rollbacks and
// restored databases included, so an older p is a stale read that lost a race
// with a publication, and Set ignores it.
func (h *Hub) Set(p release.Position) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.loaded = true
	if !p.After(h.active) {
		return
	}
	h.active = p
	close(h.changed)
	h.changed = make(chan struct{})
}

// Current returns the known active revision and a channel closed when it changes.
func (h *Hub) Current(ctx context.Context) (release.Position, <-chan struct{}, error) {
	h.mu.Lock()
	p, ch, loaded := h.active, h.changed, h.loaded
	h.mu.Unlock()
	if loaded {
		return p, ch, nil
	}
	if err := h.refresh(ctx); err != nil {
		return release.Position{}, nil, err
	}
	return h.Current(ctx)
}

// refresh reads the active revision from the store.
func (h *Hub) refresh(ctx context.Context) error {
	p, err := h.store.Position(ctx)
	if err == nil {
		h.Set(p)
	}
	return err
}

// CatchUp reads the store when a gateway has a newer revision than the hub,
// which another replica published. When the store has none either, its database
// was restored to an earlier state, which an operator has to say.
func (h *Hub) CatchUp(ctx context.Context, node string, have release.Position) error {
	p, _, err := h.Current(ctx)
	if err != nil || !have.After(p) {
		return err
	}
	if err := h.refresh(ctx); err != nil {
		return err
	}
	if p, _, err = h.Current(ctx); err == nil && have.After(p) {
		h.logger.Warn("a gateway has a newer revision than the database, and keeps it; if the database was restored, start a new history with quay ctl new-history",
			slog.String("node", node), slog.Int64("revision", have.Revision), slog.Int64("active", p.Revision))
	}
	return err
}

// Wait returns the active revision once there is one newer than have, or when
// ctx ends.
func (h *Hub) Wait(ctx context.Context, have release.Position) (release.Position, error) {
	for {
		p, changed, err := h.Current(ctx)
		if err != nil || p.Revision != 0 && p.After(have) {
			return p, err
		}
		select {
		case <-ctx.Done():
			return p, nil
		case <-changed:
		}
	}
}

// Run reads the active revision every interval until ctx ends.
func (h *Hub) Run(ctx context.Context) error {
	t := time.NewTicker(h.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if err := h.refresh(ctx); err != nil && ctx.Err() == nil {
			h.logger.Warn("cannot read the active revision", slog.Any("error", err))
		}
	}
}
