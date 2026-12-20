package control

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// hub tells waiting gateways about a new active revision. Publishing here
// tells it at once; it also reads the database every interval, so that the
// replicas of the control plane learn of each other's publications.
type hub struct {
	store    *Store
	interval time.Duration
	logger   *slog.Logger

	mu      sync.Mutex
	active  int64
	changed chan struct{} // closed when active changes
	loaded  bool
}

func newHub(store *Store, logger *slog.Logger) *hub {
	return &hub{store: store, interval: 2 * time.Second, logger: logger, changed: make(chan struct{})}
}

// set records the active revision n. Revision numbers only grow, rollbacks
// included, so a smaller n is a stale read that lost a race with a
// publication, and set ignores it.
func (h *hub) set(n int64) {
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

func (h *hub) current(ctx context.Context) (int64, <-chan struct{}, error) {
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
	h.set(n)
	return h.current(ctx)
}

// wait returns the active revision once it is not have, or when ctx ends.
func (h *hub) wait(ctx context.Context, have int64) (int64, error) {
	for {
		n, changed, err := h.current(ctx)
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

// run reads the active revision every interval until ctx ends.
func (h *hub) run(ctx context.Context) error {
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
		h.set(n)
	}
}
