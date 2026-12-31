package gateway

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/seal"
	"github.com/luminyra/trans"
)

// maxRecordBytes bounds the answer of an API key store.
const maxRecordBytes = 64 << 10

// remoteAPIKeys is a seal.APIKeyStore that asks the service that issues the
// keys for their records. seal's verifier checks the key's prefix and
// checksum before it asks, compares the hash itself and caches the answers,
// so the service sees only key IDs, and at most once per cache period each.
type remoteAPIKeys struct {
	provider string
	url      string
	token    string
	timeout  time.Duration
	client   *http.Client
	logger   *slog.Logger
}

func newRemoteAPIKeys(provider string, cfg config.APIKeyStore, client *http.Client, logger *slog.Logger) (*remoteAPIKeys, error) {
	token := cfg.Token
	if cfg.TokenFile != "" {
		data, err := os.ReadFile(cfg.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("store token: %w", err)
		}
		if token = strings.TrimSpace(string(data)); token == "" {
			return nil, errors.New("store token: the file is empty")
		}
	}
	return &remoteAPIKeys{
		provider: provider, url: cfg.URL, token: token,
		timeout: cmp.Or(cfg.Timeout, defaultAuthTimeout), client: client, logger: logger,
	}, nil
}

// storedKey is the JSON form of a record, with the field names of the
// api_key provider's keys.
type storedKey struct {
	ID        string    `json:"id"`
	SHA256    string    `json:"sha256"`
	Subject   string    `json:"subject"`
	Tenant    string    `json:"tenant"`
	Scopes    []string  `json:"scopes"`
	ExpiresAt time.Time `json:"expires_at"`
}

// APIKey asks the store for the record of id. 404 and 410 mean there is
// none, which seal caches like a record; anything else that is not a usable
// record means the key could not be checked.
func (s *remoteAPIKeys) APIKey(ctx context.Context, id string) (*seal.APIKey, error) {
	record, err := s.lookup(ctx, id)
	if err != nil && !errors.Is(err, seal.ErrUnauthenticated) {
		s.logger.WarnContext(ctx, "quay: API key store", slog.String("provider", s.provider),
			slog.String("key.id", id), slog.Any("error", withoutAddress(err)))
	}
	return record, err
}

func (s *remoteAPIKeys) lookup(ctx context.Context, id string) (*seal.APIKey, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.ReplaceAll(s.url, config.StoreIDPlaceholder, url.PathEscape(id)), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxRecordBytes))
		if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone {
			return nil, seal.ErrUnauthenticated
		}
		return nil, fmt.Errorf("status %d", res.StatusCode)
	}
	var k storedKey
	body := trans.JSONBody{MaxBytes: maxRecordBytes}
	if err := body.Decode(res.Body, &k); err != nil {
		return nil, fmt.Errorf("decoding the record: %w", err)
	}
	record := &seal.APIKey{ID: k.ID, Subject: k.Subject, Tenant: k.Tenant, Scopes: k.Scopes, ExpiresAt: k.ExpiresAt}
	if len(k.SHA256) != 2*sha256.Size {
		return nil, errors.New("the record's sha256 is not 64 hex digits")
	}
	if _, err := hex.Decode(record.Hash[:], []byte(k.SHA256)); err != nil {
		return nil, errors.New("the record's sha256 is not 64 hex digits")
	}
	if k.ID != id || k.Subject == "" {
		return nil, errors.New("the record has another id or no subject")
	}
	return record, nil
}
