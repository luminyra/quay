package app_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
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
// and records what the gateways report. Without an epoch it is one from before
// epochs, which answers with any revision other than the gateway's.
type controlPlane struct {
	t      *testing.T
	server *httptest.Server

	mu       sync.Mutex
	epoch    int64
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
		report["epoch"] = r.URL.Query().Get("epoch")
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
	epoch, _ := strconv.ParseInt(r.URL.Query().Get("epoch"), 10, 64)
	c.mu.Lock()
	n, doc, changed := c.revision, c.document, c.changed
	if c.epoch != 0 {
		w.Header().Set("Quay-Epoch", strconv.FormatInt(c.epoch, 10))
		if c.epoch != epoch {
			have = 0
		}
	}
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
	epoch, next := c.epoch, c.revision+1
	c.mu.Unlock()
	c.serve(epoch, next, doc)
}

// serve answers with a revision whatever the one before it was.
func (c *controlPlane) serve(epoch, revision int64, doc string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch, c.revision, c.document = epoch, revision, doc
	close(c.changed)
	c.changed = make(chan struct{})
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

// withKey adds a provider that needs a file, which only the gateway has.
func withKey(doc, file string) string {
	return doc + `
[[auth.providers]]
name = "partner"
jwt = {issuer = "https://issuer.example", audience = ["a"], public_keys = [{kid = "k", file = "` + file + `"}]}
`
}

func publicKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// A gateway restarts on its cached revision when it cannot apply the active
// one, says why, and takes the next one that it can.
func TestControlRestartOnRejectedRevision(t *testing.T) {
	backend := echoBackend(t)
	vars := map[string]string{"GREETING": "hello"}
	for _, tc := range []struct{ name, bad, want string }{
		{"a missing file", withKey(managedDoc(backend.URL, "/bad"), "/does/not/exist.pem"), "exist.pem"},
		{"a missing variable", strings.Replace(managedDoc(backend.URL, "/bad"), "GREETING", "MISSING", 1), "MISSING"},
		{"an invalid document", managedDoc("http://", "/bad"), "address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newControlPlane(t)
			cache := filepath.Join(t.TempDir(), "revision.toml")
			cp.publish(managedDoc(backend.URL, "/one"))
			q := startTOML(t, nodeFile(cp.server.URL, cache), vars)
			waitBody(t, q.url("/one"), "/one hello")
			if err := q.stop(); err != nil {
				t.Fatal(err)
			}

			cp.publish(tc.bad)
			q = startTOML(t, nodeFile(cp.server.URL, cache), vars)
			waitBody(t, q.url("/one"), "/one hello")
			report := cp.waitReport(func(r map[string]any) bool { return r["rejected_revision"] == float64(2) })
			if report["revision"] != float64(1) || !strings.Contains(report["error"].(string), tc.want) {
				t.Errorf("report = %v, want %q", report, tc.want)
			}
			if r := q.admin(http.MethodGet, "/status"); !strings.Contains(r.body, "revision 2 is rejected") {
				t.Errorf("status = %s", r.body)
			}
			if data, _ := os.ReadFile(cache); !strings.HasPrefix(string(data), "# quay control revision 1\n") {
				t.Errorf("cache = %q", data)
			}
			cp.publish(managedDoc(backend.URL, "/three"))
			waitBody(t, q.url("/three"), "/three hello")
			cp.waitReport(revisionIs(3))
		})
	}
}

// A rejected revision is not in the way of the gateway's own file, and is
// tried again on a reload, when what it lacked may be there.
func TestControlReloadAfterRejection(t *testing.T) {
	backend := echoBackend(t)
	cp := newControlPlane(t)
	cp.publish(managedDoc(backend.URL, "/one"))
	file := nodeFile(cp.server.URL, filepath.Join(t.TempDir(), "revision.toml"))
	q := startTOML(t, file, map[string]string{"GREETING": "hello"})
	waitBody(t, q.url("/one"), "/one hello")
	keyFile := filepath.Join(t.TempDir(), "partner.pem")
	cp.publish(withKey(managedDoc(backend.URL, "/two"), keyFile))
	cp.waitReport(func(r map[string]any) bool { return r["rejected_revision"] == float64(2) })

	applied := strings.Count(q.log.String(), "configuration applied")
	if r := q.reloadTOML("[limits]\nmax_requests = 1024\n\n" + file); r.status != http.StatusOK {
		t.Fatalf("reload = %d %s", r.status, r.body)
	}
	if strings.Count(q.log.String(), "configuration applied") == applied {
		t.Error("the file's own setting did not apply")
	}
	waitBody(t, q.url("/one"), "/one hello")

	write(t, keyFile, publicKey(t))
	if r := q.admin(http.MethodPost, "/reload"); r.status != http.StatusOK {
		t.Fatalf("reload = %d %s", r.status, r.body)
	}
	waitBody(t, q.url("/two"), "/two hello")
	cp.waitReport(revisionIs(2))
}

// A gateway never goes back, neither for a control plane from before epochs
// nor for one that lags behind, unless a new history begins.
func TestControlOlderRevisions(t *testing.T) {
	backend := echoBackend(t)
	vars := map[string]string{"GREETING": "hello"}
	for _, epoch := range []int64{0, 100} {
		t.Run(fmt.Sprintf("epoch %d", epoch), func(t *testing.T) {
			cp := newControlPlane(t)
			cache := filepath.Join(t.TempDir(), "revision.toml")
			cp.serve(epoch, 5, managedDoc(backend.URL, "/five"))
			q := startTOML(t, nodeFile(cp.server.URL, cache), vars)
			waitBody(t, q.url("/five"), "/five hello")
			cp.waitReport(revisionIs(5))

			older := func() {
				t.Helper()
				deadline := time.Now().Add(10 * time.Second)
				for !strings.Contains(q.log.String(), "older revision than this gateway") {
					if time.Now().After(deadline) {
						t.Fatalf("the older revision was not noticed\n%s", q.log)
					}
					time.Sleep(20 * time.Millisecond)
				}
				if r := q.get("/four"); r.status != http.StatusNotFound {
					t.Errorf("went back to revision 4: %+v", r)
				}
			}
			if epoch == 0 { // the other never answers with an older one
				cp.serve(epoch, 4, managedDoc(backend.URL, "/four"))
				older()
			}
			if err := q.stop(); err != nil {
				t.Fatal(err)
			}
			// Nor after a restart.
			cp.serve(epoch, 4, managedDoc(backend.URL, "/four"))
			q = startTOML(t, nodeFile(cp.server.URL, cache), vars)
			waitBody(t, q.url("/five"), "/five hello")
			older()

			// The control plane says that its numbers start anew.
			cp.serve(200, 2, managedDoc(backend.URL, "/new"))
			waitBody(t, q.url("/new"), "/new hello")
			cp.waitReport(func(r map[string]any) bool { return r["revision"] == float64(2) && r["epoch"] == "200" })
			if data, _ := os.ReadFile(cache); !strings.HasPrefix(string(data), "# quay control revision 2\n# quay control epoch 200\n") {
				t.Errorf("cache = %q", data)
			}
		})
	}
}

// A published revision cannot read quay's own settings and secrets, and
// others as control.variables says.
func TestControlVariables(t *testing.T) {
	backend := echoBackend(t)
	doc := func(name string) string {
		return strings.Replace(managedDoc(backend.URL, "/one"), "GREETING", name, 1)
	}
	vars := map[string]string{"GREETING": "hello", "NODE_KEY": nodeKey, "QUAY_CONTROL_NODE": "gw-test", "APP_NAME": "app", "OTHER": "other", "MANY": "1000", "LIMITS": "max_requests = 1000"}
	for _, tc := range []struct{ name, variables, refers, want, refusal string }{ // variables may be a section instead
		{"no list", "", "GREETING", "hello", ""},
		{"no list, an own setting", "", "QUAY_CONTROL_NODE", "", "quay's own"},
		{"no list, a secret of the file", "", "NODE_KEY", "", "quay's own"},
		{"a list", `variables = ["APP_*"]`, "APP_NAME", "app", ""},
		{"not on the list", `variables = ["APP_*"]`, "OTHER", "", "control.variables does not allow"},
		{"bare references in the file", "[limits]\nmax_requests = ${MANY}", "NODE_KEY", "", "quay's own"},
		{"an address with a password in the file", "", "ADDRESS", "", "quay's own"},
		{"an unclear file", "[limits]\n${LIMITS}", "GREETING", "", "put quotes around"},
		{"an own setting on the list", `variables = ["*"]`, "NODE_KEY", "", "quay's own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newControlPlane(t)
			cp.publish(strings.Replace(managedDoc(backend.URL, "/zero"), "${GREETING}", "", 1))
			file := nodeFile(cp.server.URL, filepath.Join(t.TempDir(), "revision.toml"))
			file = strings.Replace(file, `key = "`+nodeKey+`"`, `key = "${NODE_KEY}"`, 1) + tc.variables + "\n"
			vars["ADDRESS"] = strings.Replace(cp.server.URL, "://", "://gw:pass@", 1)
			file = strings.Replace(file, cp.server.URL, "${ADDRESS}", 1)
			q := startTOML(t, file, vars)
			cp.publish(doc(tc.refers))
			if tc.refusal != "" {
				report := cp.waitReport(func(r map[string]any) bool { return r["rejected_revision"] == float64(2) })
				if text := report["error"].(string); !strings.Contains(text, tc.refusal) || !strings.Contains(text, tc.refers) || strings.Contains(text, nodeKey) {
					t.Errorf("error = %q", text)
				}
				return
			}
			waitBody(t, q.url("/one"), "/one "+tc.want)
			if warned := strings.Contains(q.log.String(), "name what it may read in control.variables"); warned != (tc.variables == "") {
				t.Errorf("warned = %v\n%s", warned, q.log)
			}
		})
	}
}
