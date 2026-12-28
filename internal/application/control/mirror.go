package control

import (
	"cmp"
	"context"
	"log/slog"
	"time"
)

// Mirror keeps an external KV entry (such as Consul KV) equal to the active
// revision's document. It checks the entry every interval and after each
// publication, and rewrites it when it differs, repairing hand-edited entries.
type Mirror struct {
	key      string
	interval time.Duration
	store    Store
	hub      *Hub
	kv       KVStore
	logger   *slog.Logger
}

// NewMirror constructs a Mirror worker backed by kv.
func NewMirror(key string, interval time.Duration, store Store, hub *Hub, kv KVStore, logger *slog.Logger) *Mirror {
	return &Mirror{
		key:      key,
		interval: cmp.Or(interval, 30*time.Second),
		store:    store,
		hub:      hub,
		kv:       kv,
		logger:   logger,
	}
}

// Run keeps the KV entry synchronized until ctx ends.
func (m *Mirror) Run(ctx context.Context) error {
	for {
		_, changed, err := m.hub.Current(ctx)
		if err == nil {
			m.Sync(ctx)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-time.After(m.interval):
		}
	}
}

// Sync checks the active revision against the KV entry and repairs it if needed.
func (m *Mirror) Sync(ctx context.Context) {
	n, err := m.store.Active(ctx)
	if err != nil || n == 0 {
		return
	}
	rev, err := m.store.Revision(ctx, n)
	if err != nil {
		return
	}
	state, _ := m.store.Mirror(ctx)
	current, err := m.kv.Get(ctx)
	if err == nil && current == rev.Document {
		if state.Revision != n || state.Error != "" {
			_ = m.store.SetMirror(ctx, n, nil)
		}
		return
	}
	if err == nil {
		err = m.kv.Put(ctx, rev.Document)
	}
	if err != nil {
		m.logger.Warn("cannot copy the active revision to Consul", slog.Int64("revision", n), slog.Any("error", err))
	} else {
		m.logger.Info("active revision copied to Consul", slog.Int64("revision", n), slog.String("key", m.key))
	}
	if ctx.Err() == nil {
		_ = m.store.SetMirror(ctx, n, err)
	}
}
