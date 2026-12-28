package control

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Hub tells waiting gateways about a new active revision. Publishing here
// tells it at once; it also reads the store every interval, so that replicas
// of the control plane learn of each other's publications.
type Hub struct {
	store    Store
	interval time.Duration
	logger   *slog.Logger

	mu      sync.Mutex
	active  int64
	changed chan struct{} // closed when active changes
	loaded  bool
}

// NewHub builds a Hub polling store every 2 seconds.
func NewHub(store Store, logger *slog.Logger) *Hub {
	return &Hub{store: store, interval: 2 * time.Second, logger: logger, changed: make(chan struct{})}
}

// SetInterval overrides the store polling interval (used by tests).
func (h *Hub) SetInterval(d time.Duration) { h.interval = d }

// Set records the active revision n. Revision numbers only grow, rollbacks
// included, so a smaller n is a stale read that lost a race with a
// publication, and Set ignores it.
func (h *Hub) Set(n int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.loaded = true
	if n <= h.active {
		return
	}
	h.active = n
	close(h.changed)
	h.changed = make(chan struct{})
}

// Current returns the known active revision and a channel closed when it changes.
func (h *Hub) Current(ctx context.Context) (int64, <-chan struct{}, error) {
	h.mu.Lock()
	n, ch, loaded := h.active, h.changed, h.loaded
	h.mu.Unlock()
	if loaded {
		return n, ch, nil
	}
	n, err := h.store.Active(ctx)
	if err != nil {
		return 0, nil, err
	}
	h.Set(n)
	return h.Current(ctx)
}

// Wait returns the active revision once it is not have, or when ctx ends.
func (h *Hub) Wait(ctx context.Context, have int64) (int64, error) {
	for {
		n, changed, err := h.Current(ctx)
		if err != nil || n != have {
			return n, err
		}
		select {
		case <-ctx.Done():
			return n, nil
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
		n, err := h.store.Active(ctx)
		if err != nil {
			if ctx.Err() == nil {
				h.logger.Warn("cannot read the active revision", slog.Any("error", err))
			}
			continue
		}
		h.Set(n)
	}
}
