package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
	"github.com/luminyra/mint"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/problem"
	"github.com/luminyra/resil"
)

// controlWait is how long a gateway asks the control plane to hold its
// request for a new revision.
const controlWait = 30 * time.Second

// cacheHeader starts the cache file, followed by the revision's number.
const cacheHeader = "# quay control revision "

// controlClient takes auth.providers, client_policies, clusters, routes and site_sets from
// a control plane: it fetches the active revision, follows new ones by long polling,
// keeps the last one applied in a cache file and reports to the control
// plane what it applied or rejected.
type controlClient struct {
	cfg     config.Control
	node    string
	version string
	started time.Time
	lookup  func(string) (string, bool)
	client  *http.Client
	runs    []func(context.Context) error
	// offline reads the cache alone, as quay check does.
	offline bool

	mu       sync.Mutex
	logger   *slog.Logger
	early    []func(*slog.Logger) // what happened before setLogger
	document []byte               // of revision
	revision int64
	applied  int64
	rejected int64
	failure  string
	report   chan struct{}
}

func newControlClient(cfg config.Control, version string, lookup func(string) (string, bool)) (*controlClient, error) {
	c := &controlClient{cfg: cfg, node: cfg.Node, version: version, started: time.Now(), lookup: lookup,
		logger: slog.Default(), report: make(chan struct{}, 1)}
	if c.node == "" {
		host, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("control.node: %w", err)
		}
		c.node = host
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if t := cfg.TLS; t != nil {
		u, err := url.Parse(cfg.URL)
		if err != nil {
			return nil, fmt.Errorf("control.url: %w", err)
		}
		opts := mint.ClientOptions{ServerName: u.Hostname()}
		if t.CAFile != "" {
			roots, err := mint.NewBundle(mint.BundleConfig{File: t.CAFile})
			if err != nil {
				return nil, fmt.Errorf("control.tls: %w", err)
			}
			opts.RootCAs = roots
			c.runs = append(c.runs, roots.Run)
		}
		if t.CertFile != "" {
			store, err := mint.New(mint.Config{CertFile: t.CertFile, KeyFile: t.KeyFile})
			if err != nil {
				return nil, fmt.Errorf("control.tls: %w", err)
			}
			opts.Certificates = store
			c.runs = append(c.runs, store.Run)
		}
		var tlsConfig *tls.Config
		if tlsConfig, err = mint.ClientTLS(opts); err != nil {
			return nil, fmt.Errorf("control.tls: %w", err)
		}
		transport.TLSClientConfig = tlsConfig
	}
	c.client = &http.Client{Transport: transport}
	return c, nil
}

func (c *controlClient) setLogger(l *slog.Logger) {
	c.mu.Lock()
	c.logger = l
	early := c.early
	c.early = nil
	c.mu.Unlock()
	for _, fn := range early {
		fn(l)
	}
}

func (c *controlClient) log() *slog.Logger {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logger
}

func (c *controlClient) key() (string, error) {
	if c.cfg.Key != "" {
		return c.cfg.Key, nil
	}
	data, err := os.ReadFile(c.cfg.KeyFile)
	if err != nil {
		return "", fmt.Errorf("control.key_file: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

func (c *controlClient) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	key, err := c.key()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.cfg.URL, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "quay/"+c.version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.client.Do(req)
}

// errNothingPublished reports a control plane without a revision.
var errNothingPublished = errors.New("the control plane has no published revision")

// fetch asks for a revision other than have, waiting up to wait for one. It
// returns 0 when there is none newer.
func (c *controlClient) fetch(ctx context.Context, have int64, wait time.Duration) (int64, []byte, error) {
	q := url.Values{"node": {c.node}, "revision": {strconv.FormatInt(have, 10)}, "wait": {wait.String()}}
	resp, err := c.do(ctx, http.MethodGet, "/v1/node/config?"+q.Encode(), nil)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxConfigBytes+1))
	switch {
	case err != nil:
		return 0, nil, err
	case resp.StatusCode == http.StatusNotModified:
		return 0, nil, nil
	case resp.StatusCode != http.StatusOK:
		// Any other 404 is not the control plane's API.
		if p, _ := problem.Read(data); p.Reason() == problem.NothingPublished {
			return 0, nil, errNothingPublished
		}
		return 0, nil, fmt.Errorf("the control plane answered %s: %s", resp.Status, message(data))
	case len(data) > maxConfigBytes:
		return 0, nil, errors.New("the control plane sent a document larger than 1 MiB")
	}
	n, err := strconv.ParseInt(resp.Header.Get("Quay-Revision"), 10, 64)
	if err != nil || n <= 0 {
		return 0, nil, errors.New("the control plane sent no Quay-Revision")
	}
	return n, data, nil
}

func message(data []byte) string {
	if p, ok := problem.Read(data); ok {
		return p.Detail
	}
	return strings.TrimSpace(string(data))
}

// current returns the latest revision, fetching it, or reading the cache,
// the first time.
func (c *controlClient) current() (int64, []byte, error) {
	c.mu.Lock()
	n, doc := c.revision, c.document
	c.mu.Unlock()
	if doc != nil {
		return n, doc, nil
	}
	var err error
	if c.offline {
		err = errors.New("not asked: quay check reads the cache alone")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		n, doc, err = c.fetch(ctx, 0, 0)
	}
	if err != nil {
		if c.offline {
			n, doc, err = c.readCache()
			if err != nil {
				return 0, nil, nil
			}
			return n, doc, nil
		}
		cached, cachedDoc, cacheErr := c.readCache()
		if cacheErr != nil {
			// The cache's error only explains; wrapping two errors would make
			// conf report them as separate problems.
			return 0, nil, fmt.Errorf("control plane at %s: %w; and no cache: %v", c.cfg.URL, err, cacheErr)
		}
		warn := func(l *slog.Logger) {
			l.Warn("control plane unreachable; starting on the cached revision", slog.Int64("revision", cached), slog.Any("error", err))
		}
		c.mu.Lock()
		c.early = append(c.early, warn)
		c.mu.Unlock()
		n, doc = cached, cachedDoc
	}
	c.mu.Lock()
	if c.document == nil {
		c.revision, c.document = n, doc
	}
	n, doc = c.revision, c.document
	c.mu.Unlock()
	return n, doc, nil
}

// source fills auth.providers, client_policies, clusters, routes and site_sets from the
// latest revision, with ${NAME} references filled from the environment.
func (c *controlClient) source(cfg any) error {
	n, doc, err := c.current()
	if err != nil || doc == nil {
		return err
	}
	if err := conf.Expand(config.Decode, c.lookup)(doc, cfg); err != nil {
		return fmt.Errorf("control plane revision %d: %w", n, err)
	}
	if target, ok := cfg.(*config.Config); ok {
		target.ControlRevision = n
	}
	return nil
}

// follow waits for new revisions until ctx ends, and calls notify on each.
func (c *controlClient) follow(ctx context.Context, notify func()) error {
	retry := resil.Retry{Delay: time.Second, MaxDelay: 30 * time.Second}
	failures := 0
	for ctx.Err() == nil {
		c.mu.Lock()
		have := c.revision
		c.mu.Unlock()
		n, doc, err := c.fetch(ctx, have, controlWait)
		if err != nil {
			if ctx.Err() != nil {
				// Canceled: the gateway is stopping, which is not a failure.
				break
			}
			if !errors.Is(err, errNothingPublished) {
				c.log().Warn("cannot reach the control plane; the current revision stays", slog.Any("error", err),
					slog.Duration("retry_in", retry.Backoff(failures+1)))
			}
			failures++
			retry.Wait(ctx, failures)
			continue
		}
		failures = 0
		if n == 0 || n == have {
			continue
		}
		c.mu.Lock()
		c.revision, c.document = n, doc
		c.mu.Unlock()
		c.log().Info("control plane published a revision", slog.Int64("revision", n))
		notify()
	}
	return nil
}

// appliedRevision records that the gateway runs revision n.
func (c *controlClient) appliedRevision(n int64) {
	c.mu.Lock()
	changed := c.applied != n || c.failure != ""
	c.applied = n
	if c.rejected <= n {
		c.rejected, c.failure = 0, ""
	}
	doc := c.document
	same := c.revision == n
	c.mu.Unlock()
	if same && c.cfg.Cache != "" {
		if err := c.writeCache(n, doc); err != nil {
			c.log().Warn("control plane revision not cached", slog.Any("error", err))
		}
	}
	if changed {
		c.signal()
	}
}

// rejectedRevision records that the gateway could not apply revision n. Zero
// stands for the latest revision fetched, for an error that came before the
// configuration, and with it the revision, was known.
func (c *controlClient) rejectedRevision(n int64, err error) {
	c.mu.Lock()
	if n == 0 {
		n = c.revision
	}
	if n == 0 || n == c.applied {
		c.mu.Unlock()
		return
	}
	c.rejected, c.failure = n, err.Error()
	c.mu.Unlock()
	c.signal()
}

func (c *controlClient) signal() {
	select {
	case c.report <- struct{}{}:
	default:
	}
}

// reporter sends what the gateway runs whenever it changes, and every
// minute, until ctx ends.
func (c *controlClient) reporter(ctx context.Context) error {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		// send logs a failure; the next change or tick tries again.
		_ = c.send(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-c.report:
		case <-t.C:
		}
	}
}

func (c *controlClient) send(ctx context.Context) error {
	c.mu.Lock()
	body, _ := json.Marshal(map[string]any{
		"node": c.node, "quay_version": c.version, "revision": c.applied,
		"rejected_revision": c.rejected, "error": c.failure, "started_at": c.started.UTC(),
	})
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, "/v1/node/report", bytes.NewReader(body))
	if err == nil {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			err = fmt.Errorf("the control plane answered %s: %s", resp.Status, message(data))
		}
	}
	if err != nil && ctx.Err() == nil {
		c.log().Warn("cannot report to the control plane", slog.Any("error", err))
	}
	return err
}

func (c *controlClient) writeCache(n int64, doc []byte) error {
	data := append([]byte(cacheHeader+strconv.FormatInt(n, 10)+"\n"), doc...)
	return writeFile(c.cfg.Cache, data, 0o600)
}

func (c *controlClient) readCache() (int64, []byte, error) {
	if c.cfg.Cache == "" {
		return 0, nil, errors.New("control.cache is not set")
	}
	data, err := os.ReadFile(c.cfg.Cache)
	if err != nil {
		return 0, nil, err
	}
	first, rest, _ := bytes.Cut(data, []byte("\n"))
	n, err := strconv.ParseInt(strings.TrimPrefix(string(first), cacheHeader), 10, 64)
	if err != nil || !bytes.HasPrefix(first, []byte(cacheHeader)) {
		return 0, nil, fmt.Errorf("%s is not a revision that quay cached", c.cfg.Cache)
	}
	return n, rest, nil
}

// managedKeys are the keys that a control plane provides, which the file
// must leave out.
var managedKeys = [][]string{{"site_sets"}, {"routes"}, {"clusters"}, {"client_policies"}, {"auth", "providers"}}

// withoutManaged wraps the file's decoder so that it refuses the keys that
// the control plane provides.
func withoutManaged(decode func([]byte, any) error) func([]byte, any) error {
	return func(data []byte, v any) error {
		var doc map[string]any
		if err := toml.Unmarshal(data, &doc); err == nil {
			for _, path := range managedKeys {
				m := doc
				for i, k := range path {
					item, ok := m[k]
					if !ok {
						break
					}
					if i == len(path)-1 {
						return fmt.Errorf("%s comes from the control plane, not this file", strings.Join(path, "."))
					}
					if m, ok = item.(map[string]any); !ok {
						break
					}
				}
			}
		}
		return decode(data, v)
	}
}

// bootstrap reads the control section of the file that args or QUAY_CONFIG
// name, and the QUAY_CONTROL_ variables, before the configuration is loaded.
func bootstrap(args []string, lookup func(string) (string, bool)) (config.Control, error) {
	var sources []conf.Source
	if path := configPath(args, lookup); path != "" {
		sources = append(sources, conf.OptionalFile(path, conf.Expand(pick("control"), lookup)))
	}
	sources = append(sources, conf.Lookup("QUAY", lookup))
	b, err := conf.Load[struct {
		Control config.Control `toml:"control" env:"CONTROL"`
	}](sources...)
	return b.Control, err
}

// pick decodes the table key alone from a document.
func pick(key string) func([]byte, any) error {
	return func(data []byte, v any) error {
		var doc map[string]any
		if err := toml.Unmarshal(data, &doc); err != nil {
			return err
		}
		table, ok := doc[key]
		if !ok {
			return nil
		}
		out, err := toml.Marshal(map[string]any{key: table})
		if err != nil {
			return err
		}
		return toml.Unmarshal(out, v)
	}
}
