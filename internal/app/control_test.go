package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/control"
	"github.com/luminyra/trans"
)

// controlPlane is a fake control plane that serves one revision at a time
// and records what the gateways report.
type controlPlane struct {
	t      *testing.T
	server *httptest.Server

	mu       sync.Mutex
	revision int64
	document string
	changed  chan struct{}
	reports  []map[string]any
	reported chan struct{}
}

const nodeKey = "qcp_node_secret"

func newControlPlane(t *testing.T) *controlPlane {
	c := &controlPlane{t: t, changed: make(chan struct{}), reported: make(chan struct{}, 100)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/node/config", c.config)
	mux.HandleFunc("POST /v1/node/report", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+nodeKey {
			trans.WriteError(w, r, control.ErrUnauthenticated)
			return
		}
		var report map[string]any
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		c.reports = append(c.reports, report)
		c.mu.Unlock()
		c.reported <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	})
	c.server = httptest.NewServer(mux)
	t.Cleanup(c.server.Close)
	return c
}

func (c *controlPlane) config(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+nodeKey {
		trans.WriteError(w, r, control.ErrUnauthenticated)
		return
	}
	if r.URL.Query().Get("node") != "gw-test" {
		trans.WriteError(w, r, control.ErrInvalidParameter)
		return
	}
	have, _ := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	wait, _ := time.ParseDuration(r.URL.Query().Get("wait"))
	c.mu.Lock()
	n, doc, changed := c.revision, c.document, c.changed
	c.mu.Unlock()
	if n == have && n != 0 {
		select {
		case <-changed:
		case <-time.After(min(wait, 200*time.Millisecond)):
		case <-r.Context().Done():
			return
		}
		c.mu.Lock()
		n, doc = c.revision, c.document
		c.mu.Unlock()
	}
	switch {
	case n == 0:
		trans.WriteError(w, r, control.ErrNothingPublished)
	case n == have:
		w.Header().Set("Quay-Revision", strconv.FormatInt(n, 10))
		w.WriteHeader(http.StatusNotModified)
	default:
		w.Header().Set("Quay-Revision", strconv.FormatInt(n, 10))
		_, _ = io.WriteString(w, doc)
	}
}

func (c *controlPlane) publish(doc string) {
	c.mu.Lock()
	c.revision++
	c.document = doc
	close(c.changed)
	c.changed = make(chan struct{})
	c.mu.Unlock()
}

// waitReport returns the first report that ok accepts.
func (c *controlPlane) waitReport(ok func(map[string]any) bool) map[string]any {
	c.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		c.mu.Lock()
		for _, r := range c.reports {
			if ok(r) {
				c.mu.Unlock()
				return r
			}
		}
		c.mu.Unlock()
		select {
		case <-c.reported:
		case <-deadline:
			c.t.Fatalf("no such report among %v", c.reports)
		}
	}
}

func revisionIs(n float64) func(map[string]any) bool {
	return func(r map[string]any) bool { return r["revision"] == n }
}

func echoBackend(t *testing.T) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path+" "+r.Header.Get("X-Greeting"))
	}))
	t.Cleanup(s.Close)
	return s
}

func managedDoc(backend, path string) string {
	return `[[clusters]]
name = "echo"
endpoints = [{address = "` + strings.TrimPrefix(backend, "http://") + `"}]

[[routes]]
name = "echo"
cluster = "echo"
match = {prefix = "` + path + `"}
plugins = {auth = {public = true}}
request_headers = {set = {X-Greeting = "${GREETING}"}}
`
}

func nodeFile(controlURL, cache string) string {
	return `[[listeners]]
name = "public"
address = "127.0.0.1:0"

[admin]
address = "127.0.0.1:0"

[control]
url = "` + controlURL + `"
node = "gw-test"
key = "` + nodeKey + `"
cache = "` + cache + `"
`
}

func waitBody(t *testing.T, url, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if got = string(data); resp.StatusCode == http.StatusOK && got == want {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("GET %s = %q, want %q", url, got, want)
}

func TestControlPlane(t *testing.T) {
	backend := echoBackend(t)
	cp := newControlPlane(t)
	cache := filepath.Join(t.TempDir(), "revision.toml")
	vars := map[string]string{"GREETING": "hello"}
	cp.publish(managedDoc(backend.URL, "/one"))

	q := startTOML(t, nodeFile(cp.server.URL, cache), vars)
	waitBody(t, q.url("/one"), "/one hello")
	cp.waitReport(revisionIs(1))
	if data, err := os.ReadFile(cache); err != nil || !strings.HasPrefix(string(data), "# quay control revision 1\n") {
		t.Fatalf("cache = %q, %v", data, err)
	}

	// A new revision applies without a restart.
	cp.publish(managedDoc(backend.URL, "/two"))
	waitBody(t, q.url("/two"), "/two hello")
	cp.waitReport(revisionIs(2))

	// A revision the gateway cannot apply is reported, and the last one stays.
	cp.publish(managedDoc(backend.URL, "/two") + `
[[auth.providers]]
name = "broken"
jwt = {issuer = "https://issuer.example", audience = ["a"], public_keys = [{kid = "k", file = "/does/not/exist.pem"}]}
`)
	report := cp.waitReport(func(r map[string]any) bool { return r["rejected_revision"] == float64(3) })
	if report["revision"] != float64(2) || !strings.Contains(report["error"].(string), "exist") {
		t.Errorf("report = %v", report)
	}
	waitBody(t, q.url("/two"), "/two hello")
	if err := q.stop(); err != nil {
		t.Fatal(err)
	}

	// Without the control plane, the gateway starts on the cached revision.
	cp.server.Close()
	q = startTOML(t, nodeFile(cp.server.URL, cache), vars)
	waitBody(t, q.url("/two"), "/two hello")
	if !strings.Contains(q.log.String(), "starting on the cached revision") {
		t.Errorf("log does not say it started on the cache:\n%s", q.log)
	}
}

func TestControlPlaneStartup(t *testing.T) {
	cp := newControlPlane(t)
	dir := t.TempDir()
	run := func(config string, vars map[string]string) error {
		path := filepath.Join(dir, "quay.toml")
		write(t, path, config)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		return app.Run(ctx, []string{"-config", path}, app.Options{Log: io.Discard, Lookup: env(vars)})
	}
	base := nodeFile(cp.server.URL, filepath.Join(dir, "missing.toml"))
	for _, c := range []struct {
		name, config string
		vars         map[string]string
		want         string
	}{
		{"nothing published, no cache", base, nil, "no published revision"},
		{"routes in the file", base + "\n[[routes]]\nname = \"x\"\n", nil, "routes comes from the control plane"},
		{"providers in the file", base + "\n[[auth.providers]]\nname = \"x\"\n", nil, "auth.providers comes from the control plane"},
		{"consul too", base, map[string]string{"QUAY_CONSUL_KEY": "quay"}, "choose one"},
		{"no key", strings.Replace(base, `key = "`+nodeKey+`"`, "", 1), nil, "control.key"},
		{"bad url", strings.Replace(base, cp.server.URL, "ftp://x", 1), nil, "control.url"},
		{"unreachable", strings.Replace(base, cp.server.URL, "http://127.0.0.1:1", 1), nil, "no cache"},
		{"missing key file", strings.Replace(base, `key = "`+nodeKey+`"`, `key_file = "/does/not/exist"`, 1), nil, "control.key_file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := run(c.config, c.vars)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Run = %v, want an error with %q", err, c.want)
			}
		})
	}
}

func TestControlPlaneKeyFileAndBootstrapEnv(t *testing.T) {
	backend := echoBackend(t)
	cp := newControlPlane(t)
	cp.publish(managedDoc(backend.URL, "/env"))
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key")
	write(t, keyFile, nodeKey+"\n")
	// The control section comes from the environment alone.
	q := startTOML(t, `[[listeners]]
name = "public"
address = "127.0.0.1:0"

[admin]
disabled = true
`, map[string]string{
		"QUAY_CONTROL_URL": cp.server.URL, "QUAY_CONTROL_NODE": "gw-test", "QUAY_CONTROL_KEY_FILE": keyFile, "GREETING": "hi",
	})
	waitBody(t, q.url("/env"), "/env hi")
}

func TestControlPlaneConsulKey(t *testing.T) {
	vars := map[string]string{
		"QUAY_CONTROL_URL": "https://control.example", "QUAY_CONTROL_KEY": nodeKey, "QUAY_CONTROL_NODE": "gw-test",
		"QUAY_CONSUL_KEY": "", "QUAY_CONSUL_KEY_FILE": "unused",
	}
	lookup := func(key string) (string, bool) {
		if key == "QUAY_CONSUL_ADDR" || key == "QUAY_CONSUL_TOKEN" {
			t.Fatalf("control mode read %s", key)
		}
		v, ok := vars[key]
		return v, ok
	}
	if _, err := app.Load(nil, lookup, "test", true); err != nil {
		t.Fatalf("empty Consul key: %v", err)
	}
	vars["QUAY_CONSUL_KEY"] = "quay/config"
	if _, err := app.Load(nil, lookup, "test", true); err == nil || !strings.Contains(err.Error(), "choose one") {
		t.Fatalf("control and Consul together: %v", err)
	}
}

func TestControlSites(t *testing.T) {
	cp := newControlPlane(t)
	doc := managedDoc(echoBackend(t).URL, "/one")
	cp.publish(doc)
	file := strings.Replace(nodeFile(cp.server.URL, filepath.Join(t.TempDir(), "cache")), "[[listeners]]", "[[listeners]]\nsite_set='edge'", 1)
	q := startTOML(t, file, map[string]string{"GREETING": "hello"})
	if r := q.get("/one"); r.status != 404 {
		t.Fatal(r)
	}
	cp.publish(doc + "\n[[site_sets]]\nname='edge'\nsites=[{action='gateway'}]\n")
	waitBody(t, q.url("/one"), "/one hello")
	cp.publish(doc)
	cp.waitReport(revisionIs(3))
	if r := q.get("/one"); r.status != 404 {
		t.Fatal(r)
	}
}
