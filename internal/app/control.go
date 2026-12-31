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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
	"github.com/luminyra/mint"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/problem"
	"github.com/luminyra/quay/internal/release"
	"github.com/luminyra/resil"
)

// controlWait is how long a gateway asks the control plane to hold its
// request for a new revision.
const controlWait = 30 * time.Second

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
	// file is the configuration file, whose secrets a published document
	// may not refer to.
	file string
	// offline reads the cache alone, as quay check does.
	offline bool

	// follower has the revisions: fetched, applied and refused.
	follower release.Follower
	begin    sync.Mutex // guards begun
	begun    bool

	mu      sync.Mutex
	logger  *slog.Logger
	logging bool                 // setLogger was called
	early   []func(*slog.Logger) // what happened before that
	warned  []string             // the variables that a warning named
	report  chan struct{}
	settled chan struct{} // a revision was refused: go back to the last good one
}

func newControlClient(cfg config.Control, version string, lookup func(string) (string, bool)) (*controlClient, error) {
	c := &controlClient{cfg: cfg, node: cfg.Node, version: version, started: time.Now(), lookup: lookup,
		logger: slog.Default(), report: make(chan struct{}, 1), settled: make(chan struct{}, 1)}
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
	c.logger, c.logging = l, true
	early := c.early
	c.early = nil
	c.mu.Unlock()
	for _, fn := range early {
		fn(l)
	}
}

// tell logs with fn, now or once setLogger is called.
func (c *controlClient) tell(fn func(*slog.Logger)) {
	c.mu.Lock()
	l, now := c.logger, c.logging
	if !now {
		c.early = append(c.early, fn)
	}
	c.mu.Unlock()
	if now {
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

// fetch asks for a revision newer than have, waiting up to wait for one. It
// returns false when there is none. What it returns may be older all the same:
// a control plane from before epochs answers with any other revision.
func (c *controlClient) fetch(ctx context.Context, have release.Position, wait time.Duration) (release.Document, bool, error) {
	q := url.Values{"node": {c.node}, "revision": {strconv.FormatInt(have.Revision, 10)},
		"epoch": {strconv.FormatInt(have.Epoch, 10)}, "wait": {wait.String()}}
	var none release.Document
	resp, err := c.do(ctx, http.MethodGet, "/v1/node/config?"+q.Encode(), nil)
	if err != nil {
		return none, false, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxConfigBytes+1))
	switch {
	case err != nil:
		return none, false, err
	case resp.StatusCode == http.StatusNotModified:
		return none, false, nil
	case resp.StatusCode != http.StatusOK:
		// Any other 404 is not the control plane's API.
		if p, _ := problem.Read(data); p.Reason() == problem.NothingPublished {
			return none, false, errNothingPublished
		}
		return none, false, fmt.Errorf("the control plane answered %s: %s", resp.Status, message(data))
	case len(data) > maxConfigBytes:
		return none, false, errors.New("the control plane sent a document larger than 1 MiB")
	}
	p, err := release.Parse(resp.Header.Get(release.RevisionHeader), resp.Header.Get(release.EpochHeader))
	if err != nil {
		return none, false, fmt.Errorf("the control plane sent %w", err)
	}
	if p.Epoch == 0 {
		p.Epoch = have.Epoch // it knows of none, so its numbers alone tell
	}
	return release.Document{Position: p, Data: data}, true, nil
}

func message(data []byte) string {
	if p, ok := problem.Read(data); ok {
		return p.Detail
	}
	return strings.TrimSpace(string(data))
}

// start fetches the active revision and reads the cache, the first time.
func (c *controlClient) start() error {
	c.begin.Lock()
	defer c.begin.Unlock()
	if c.begun {
		return nil
	}
	cached, cacheErr := c.readCache()
	if c.offline {
		if cacheErr == nil {
			c.follower.Keep(cached)
		}
		c.begun = true
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, _, err := c.fetch(ctx, release.Position{}, 0)
	switch {
	case err != nil && cacheErr != nil:
		// The cache's error only explains; wrapping two errors would make
		// conf report them as separate problems.
		return fmt.Errorf("control plane at %s: %w; and no cache: %v", c.cfg.URL, err, cacheErr)
	case err != nil:
		c.follower.Keep(cached)
		c.tell(func(l *slog.Logger) {
			l.Warn("control plane unreachable; starting on the cached revision", slog.Int64("revision", cached.Revision), slog.Any("error", err))
		})
	case cacheErr != nil:
		c.follower.Offer(got)
	default:
		if got.Epoch == 0 {
			got.Epoch = cached.Epoch
		}
		if got.Position == cached.Position {
			cached = got
		}
		c.follower.Keep(cached)
		if !c.follower.Offer(got) && got.Position != cached.Position {
			c.tell(func(l *slog.Logger) { c.refuseOlder(l, got.Position) })
		}
	}
	c.begun = true
	return nil
}

func (c *controlClient) refuseOlder(l *slog.Logger, got release.Position) {
	l.Warn("the control plane has an older revision than this gateway, which stays; if its database was restored, start a new history with quay ctl new-history",
		slog.Int64("revision", got.Revision), slog.Int64("newest_seen", c.follower.Seen().Revision))
}

// source fills auth.providers, client_policies, clusters, routes and site_sets from the
// revision to load, with ${NAME} references filled from the environment.
func (c *controlClient) source(cfg any) error { return c.fill(cfg, c.follower.Take) }

// preview is source for a load that is not going to be applied.
func (c *controlClient) preview(cfg any) error { return c.fill(cfg, c.follower.Peek) }

func (c *controlClient) fill(cfg any, pick func() (release.Document, bool)) error {
	if err := c.start(); err != nil {
		return err
	}
	doc, ok := pick()
	if !ok {
		return nil
	}
	err := c.checkVariables(doc)
	if err == nil {
		err = conf.Expand(config.Decode, c.lookup)(doc.Data, cfg)
	}
	if err != nil {
		return fmt.Errorf("control plane revision %d: %w", doc.Revision, err)
	}
	if target, ok := cfg.(*config.Config); ok {
		target.ControlRevision, target.ControlEpoch = doc.Revision, doc.Epoch
	}
	return nil
}

// checkVariables refuses a document that refers to variables which are not
// for whoever publishes: quay's own, which are never, and those that
// control.variables leaves out.
func (c *controlClient) checkVariables(doc release.Document) error {
	names := config.References(doc.Data)
	if len(names) == 0 {
		return nil
	}
	var secrets []string
	if c.file != "" {
		file, err := os.ReadFile(c.file)
		if err == nil {
			secrets, err = config.SecretReferences(file)
			for _, name := range config.References(file) {
				if value, ok := c.lookup(name); ok && config.HoldsCredentials(value) {
					secrets = append(secrets, name)
				}
			}
		}
		if err != nil {
			return fmt.Errorf("it refers to %s, and this gateway's own file: %w", strings.Join(names, ", "), err)
		}
	}
	var own, others []string
	for _, name := range names {
		switch {
		case config.OwnVariable(name) || slices.Contains(secrets, name):
			own = append(own, name)
		case !c.cfg.MayRead(name):
			others = append(others, name)
		}
	}
	switch {
	case len(own) > 0:
		return fmt.Errorf("it refers to %s: quay's own settings and secrets are not for a published revision", strings.Join(own, ", "))
	case len(others) > 0:
		return fmt.Errorf("it refers to %s, which this gateway's control.variables does not allow", strings.Join(others, ", "))
	case c.cfg.Variables == nil && !c.offline:
		slices.Sort(names)
		c.mu.Lock()
		known := slices.Equal(names, c.warned)
		c.warned = names
		c.mu.Unlock()
		if !known {
			c.tell(func(l *slog.Logger) {
				l.Warn("the published revision reads this gateway's environment, of which it may read all but quay's own settings; name what it may read in control.variables",
					slog.Any("variables", names))
			})
		}
	}
	return nil
}

// fallBack has the next load take the last good revision after err kept the
// fetched one from being applied, and reports whether there is one.
func (c *controlClient) fallBack(err error) bool {
	c.refused(release.Position{}, err)
	if !c.follower.CanFallBack() {
		return false
	}
	doc, _ := c.follower.Peek()
	r := c.follower.Report()
	c.tell(func(l *slog.Logger) {
		l.Error("the control plane's revision cannot be applied; going on with the last good one",
			slog.Int64("rejected", r.Rejected.Revision), slog.Int64("revision", doc.Revision), slog.String("error", r.Failure))
	})
	return true
}

// follow waits for new revisions until ctx ends, and calls notify on each,
// and after one was refused, so that the last good one is loaded again.
func (c *controlClient) follow(ctx context.Context, notify func()) error {
	var settling sync.WaitGroup
	defer settling.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	settling.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.settled:
				notify()
			}
		}
	})
	retry := resil.Retry{Delay: time.Second, MaxDelay: 30 * time.Second}
	failures := 0
	var older release.Position // the last that a warning named
	for ctx.Err() == nil {
		doc, ok, err := c.fetch(ctx, c.follower.Seen(), controlWait)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				// Canceled: the gateway is stopping, which is not a failure.
				return nil
			}
			if !errors.Is(err, errNothingPublished) {
				c.log().Warn("cannot reach the control plane; the current revision stays", slog.Any("error", err),
					slog.Duration("retry_in", retry.Backoff(failures+1)))
			}
		case !ok:
			failures = 0
			continue
		case c.follower.Offer(doc):
			failures = 0
			c.log().Info("control plane published a revision", slog.Int64("revision", doc.Revision))
			notify()
			continue
		case doc.Position != older:
			older = doc.Position
			c.refuseOlder(c.log(), older)
		}
		failures++
		retry.Wait(ctx, failures)
	}
	return nil
}

// fileChanged has the refused revision tried again with each change of the
// configuration file, which may bring what it lacked.
func (c *controlClient) fileChanged(ctx context.Context, notify func()) error {
	first := true // Poll notifies once as it starts
	return conf.Poll(c.file, 0)(ctx, func() {
		if !first {
			c.follower.Retry()
			notify()
		}
		first = false
	})
}

// applied records that the gateway runs the revision at p.
func (c *controlClient) applied(p release.Position) {
	doc, changed := c.follower.Applied(p)
	if doc.Data != nil && c.cfg.Cache != "" {
		if err := writeFile(c.cfg.Cache, release.Encode(doc), 0o600); err != nil {
			c.log().Warn("control plane revision not cached", slog.Any("error", err))
		}
	}
	if changed {
		nudge(c.report)
	}
}

// refused records that the gateway could not apply the revision at p. The
// zero position stands for the last one loaded, for an error that came before
// the configuration, and with it the revision, was known.
func (c *controlClient) refused(p release.Position, err error) {
	if c.follower.Refused(p, err) {
		nudge(c.report)
		nudge(c.settled)
	}
}

// nudge wakes the receiver of c, unless it was told already.
func nudge(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// rejection says which revision the gateway refused and why, or "".
func (c *controlClient) rejection() string {
	r := c.follower.Report()
	if r.Failure == "" {
		return ""
	}
	return fmt.Sprintf("control plane revision %d is rejected: %s", r.Rejected.Revision, r.Failure)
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
	r := c.follower.Report()
	body, _ := json.Marshal(map[string]any{
		"node": c.node, "quay_version": c.version, "revision": r.Applied.Revision,
		"rejected_revision": r.Rejected.Revision, "error": r.Failure, "started_at": c.started.UTC(),
	})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The epoch goes beside the body, in which a control plane from before
	// epochs takes no field that it does not know.
	resp, err := c.do(ctx, http.MethodPost, "/v1/node/report?epoch="+strconv.FormatInt(r.Applied.Epoch, 10), bytes.NewReader(body))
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

func (c *controlClient) readCache() (release.Document, error) {
	if c.cfg.Cache == "" {
		return release.Document{}, errors.New("control.cache is not set")
	}
	data, err := os.ReadFile(c.cfg.Cache)
	if err != nil {
		return release.Document{}, err
	}
	doc, err := release.Decode(data)
	if err != nil {
		return doc, fmt.Errorf("%s is %w", c.cfg.Cache, err)
	}
	return doc, nil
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
