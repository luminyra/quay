package app

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/mint"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/problem"
	"github.com/luminyra/quay/internal/release"
)

func writeFiles(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestControlClientTLS reaches a control plane that asks for a client
// certificate, under a private authority.
func TestControlClientTLS(t *testing.T) {
	ca, err := mint.NewCA("control")
	if err != nil {
		t.Fatal(err)
	}
	server, err := ca.Issue(mint.Leaf{Hosts: []string{"127.0.0.1"}, TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	client, err := ca.Issue(mint.Leaf{Hosts: []string{"gw-1"}, TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	dir := writeFiles(t, map[string][]byte{"ca.pem": ca.PEM(), "cert.pem": client.Cert, "key.pem": client.Key})
	pair, err := tls.X509KeyPair(server.Cert, server.Key)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.PEM())
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) == 0 {
			http.Error(w, "no certificate", http.StatusForbidden)
			return
		}
		w.Header().Set("Quay-Revision", "4")
		_, _ = io.WriteString(w, "# revision 4\n")
	}))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	s.StartTLS()
	defer s.Close()

	c, err := newControlClient(config.Control{
		URL: s.URL, Node: "gw-1", Key: "k",
		TLS: &config.UpstreamTLS{CAFile: filepath.Join(dir, "ca.pem"), CertFile: filepath.Join(dir, "cert.pem"), KeyFile: filepath.Join(dir, "key.pem")},
	}, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.runs) != 2 {
		t.Errorf("%d certificate watchers", len(c.runs))
	}
	doc, _, err := c.fetch(t.Context(), release.Position{}, 0)
	if err != nil || doc.Revision != 4 || string(doc.Data) != "# revision 4\n" {
		t.Fatalf("fetch = %+v %v", doc, err)
	}

	for _, tc := range []config.UpstreamTLS{
		{CAFile: filepath.Join(dir, "missing.pem")},
		{CertFile: filepath.Join(dir, "missing.pem"), KeyFile: filepath.Join(dir, "key.pem")},
	} {
		if _, err := newControlClient(config.Control{URL: s.URL, Node: "gw-1", Key: "k", TLS: &tc}, "test", nil); err == nil {
			t.Errorf("TLS %+v passed", tc)
		}
	}
	if _, err := newControlClient(config.Control{URL: "http://[::1", Node: "gw-1", Key: "k", TLS: &config.UpstreamTLS{}}, "test", nil); err == nil {
		t.Error("a bad URL passed")
	}
}

func TestControlClientFetchErrors(t *testing.T) {
	var status int
	var header, body string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if header != "" {
			w.Header().Set("Quay-Revision", header)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer s.Close()
	c, err := newControlClient(config.Control{URL: s.URL, Key: "k"}, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.node == "" {
		t.Error("the node has no default name")
	}
	for _, tc := range []struct {
		status       int
		header, body string
		want         string
	}{
		{http.StatusUnauthorized, "", `{"title":"Unauthorized","status":401,"detail":"sign in","code":"UNAUTHENTICATED"}`, "sign in"},
		{http.StatusBadGateway, "", "upstream down\n", "upstream down"},
		{http.StatusOK, "", "doc", "no Quay-Revision"},
		{http.StatusOK, "x", "doc", "no Quay-Revision"},
		{http.StatusOK, "1", strings.Repeat("x", maxConfigBytes+1), "larger than 1 MiB"},
		{http.StatusNotFound, "", "404 page not found", "404 Not Found"},
		{http.StatusNotFound, "", `{"status":404,"detail":"no revision is published yet","details":[` + string(problem.ErrorInfo("NOTHING_PUBLISHED", nil)) + `]}`, "no published revision"},
	} {
		status, header, body = tc.status, tc.header, tc.body
		_, _, err := c.fetch(t.Context(), release.Position{}, 0)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("fetch with %d %q = %v, want %q", tc.status, tc.body, err, tc.want)
		}
	}
	// A report that fails is retried and logged.
	status = http.StatusInternalServerError
	if err := c.send(t.Context()); err == nil {
		t.Error("a failed report passed")
	}
}

func TestControlClientCache(t *testing.T) {
	dir := t.TempDir()
	c := &controlClient{cfg: config.Control{Cache: filepath.Join(dir, "cache.toml")}, logger: slog.New(slog.DiscardHandler), report: make(chan struct{}, 1), settled: make(chan struct{}, 1)}
	if _, err := c.readCache(); err == nil {
		t.Error("a missing cache was read")
	}
	if err := os.WriteFile(c.cfg.Cache, []byte("[[routes]]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.readCache(); err == nil || !strings.Contains(err.Error(), "not a revision") {
		t.Errorf("readCache = %v", err)
	}
	c.cfg.Cache = ""
	if _, err := c.readCache(); err == nil {
		t.Error("read a cache without a path")
	}
	// Offline without a cache, the routes are left to the file.
	c.offline = true
	var cfg config.Config
	if err := c.source(&cfg); err != nil || cfg.ControlRevision != 0 || len(cfg.Routes) != 0 {
		t.Errorf("source = %+v %v", cfg, err)
	}
	take := func(n int64) release.Position {
		p := release.Position{Revision: n}
		c.follower.Offer(release.Document{Position: p, Data: []byte("doc")})
		c.follower.Take()
		return p
	}
	c.applied(take(3))
	// A rejection of the revision that runs is no rejection.
	c.refused(release.Position{}, errors.New("x"))
	if r := c.follower.Report(); r.Rejected.Revision != 0 {
		t.Error("the running revision counted as rejected")
	}
	// A failed apply names the revision it tried, not one fetched since.
	tried := take(4)
	c.follower.Offer(release.Document{Revision: 5})
	c.refused(tried, errors.New("bad"))
	if r := c.follower.Report(); r.Rejected.Revision != 4 || r.Failure != "bad" {
		t.Errorf("report = %+v, want 4 rejected", r)
	}
	// An unwritable cache is logged, not fatal.
	c.cfg.Cache = filepath.Join(dir, "missing", "cache.toml")
	c.applied(take(6))
}

func TestPick(t *testing.T) {
	var v struct {
		Control config.Control `toml:"control"`
	}
	if err := pick("control")([]byte("x = "), &v); err == nil {
		t.Error("a broken document passed")
	}
	if err := pick("control")([]byte("[other]\na = 1\n"), &v); err != nil || v.Control.URL != "" {
		t.Errorf("pick without the table = %v %+v", err, v)
	}
	if err := pick("control")([]byte("control = 1\n"), &v); err == nil {
		t.Error("a control that is not a table passed")
	}
}

// examples/control/quay.toml loads, offline, without the control plane.
func TestControlExample(t *testing.T) {
	args := []string{"-config", "../../examples/control/quay.toml"}
	sources, err := Load(args, func(string) (string, bool) { return "", false }, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := sources.Program.Load[config.Config](args)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Control.Enabled() || cfg.Control.Node != "gateway-1" {
		t.Errorf("control = %+v", cfg.Control)
	}
}
