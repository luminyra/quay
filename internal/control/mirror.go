package control

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// mirror keeps a Consul KV entry equal to the active revision's document,
// for gateways that read their configuration from Consul. It checks the
// entry every interval and after each publication, and rewrites it when it
// differs, so that it also repairs a hand-edited entry.
type mirror struct {
	cfg    Mirroring
	store  *Store
	hub    *hub
	client *http.Client
	logger *slog.Logger
}

func newMirror(cfg Mirroring, store *Store, h *hub, logger *slog.Logger) *mirror {
	return &mirror{cfg: cfg, store: store, hub: h, client: &http.Client{Timeout: 10 * time.Second}, logger: logger}
}

func (m *mirror) run(ctx context.Context) error {
	interval := cmp.Or(m.cfg.Interval, 30*time.Second)
	for {
		_, changed, err := m.hub.current(ctx)
		if err == nil {
			m.sync(ctx)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-time.After(interval):
		}
	}
}

func (m *mirror) sync(ctx context.Context) {
	n, err := m.store.Active(ctx)
	if err != nil || n == 0 {
		return
	}
	rev, err := m.store.Revision(ctx, n)
	if err != nil {
		return
	}
	state, _ := m.store.Mirror(ctx)
	current, err := m.get(ctx)
	if err == nil && current == rev.Document {
		if state.Revision != n || state.Error != "" {
			_ = m.store.SetMirror(ctx, n, nil)
		}
		return
	}
	if err == nil {
		err = m.put(ctx, rev.Document)
	}
	if err != nil {
		m.logger.Warn("cannot copy the active revision to Consul", slog.Int64("revision", n), slog.Any("error", err))
	} else {
		m.logger.Info("active revision copied to Consul", slog.Int64("revision", n), slog.String("key", m.cfg.Key))
	}
	if ctx.Err() == nil {
		_ = m.store.SetMirror(ctx, n, err)
	}
}

func (m *mirror) url() string {
	addr := strings.TrimSuffix(cmp.Or(m.cfg.Addr, "http://127.0.0.1:8500"), "/")
	return addr + "/v1/kv/" + (&url.URL{Path: strings.TrimPrefix(m.cfg.Key, "/")}).EscapedPath()
}

func (m *mirror) do(ctx context.Context, method, target string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if m.cfg.Token != "" {
		req.Header.Set("X-Consul-Token", m.cfg.Token)
	}
	return m.client.Do(req)
}

// get returns the entry's value, "" when there is none.
func (m *mirror) get(ctx context.Context) (string, error) {
	resp, err := m.do(ctx, http.MethodGet, m.url()+"?raw", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	switch {
	case err != nil:
		return "", err
	case resp.StatusCode == http.StatusNotFound:
		return "", nil
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("consul answered %s", resp.Status)
	}
	return string(data), nil
}

func (m *mirror) put(ctx context.Context, document string) error {
	resp, err := m.do(ctx, http.MethodPut, m.url(), bytes.NewBufferString(document))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(data)) != "true" {
		return fmt.Errorf("consul answered %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return nil
}
