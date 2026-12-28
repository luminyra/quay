// Package consul implements the application KVStore outbound port against
// Consul's HTTP KV API.
package consul

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	appcontrol "github.com/luminyra/quay/internal/application/control"
)

var _ appcontrol.KVStore = (*KV)(nil)

// KV reads and writes a single Consul KV entry over HTTP.
type KV struct {
	addr   string
	key    string
	token  string
	client *http.Client
}

// NewKV constructs a Consul KV client for key at addr.
func NewKV(addr, key, token string) *KV {
	return &KV{
		addr:   addr,
		key:    key,
		token:  token,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (k *KV) url() string {
	addr := strings.TrimSuffix(cmp.Or(k.addr, "http://127.0.0.1:8500"), "/")
	return addr + "/v1/kv/" + (&url.URL{Path: strings.TrimPrefix(k.key, "/")}).EscapedPath()
}

func (k *KV) do(ctx context.Context, method, target string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if k.token != "" {
		req.Header.Set("X-Consul-Token", k.token)
	}
	return k.client.Do(req)
}

// Get returns the entry's value, or "" when there is none.
func (k *KV) Get(ctx context.Context) (string, error) {
	resp, err := k.do(ctx, http.MethodGet, k.url()+"?raw", nil)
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

// Put writes document to the Consul KV entry.
func (k *KV) Put(ctx context.Context, document string) error {
	resp, err := k.do(ctx, http.MethodPut, k.url(), bytes.NewBufferString(document))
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
