package app_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/codec/yaml"
	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/testbackend"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type quay struct {
	t      testing.TB
	config string
	addrs  map[string]net.Addr
	log    *logBuffer
	stop   func() error
}

func write(t testing.TB, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func env(vars map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
}

// toTOML converts a configuration that a test composes from YAML fragments,
// which concatenate where TOML tables cannot, into the TOML that quay reads.
func toTOML(t testing.TB, doc string) string {
	t.Helper()
	var v map[string]any
	if err := yaml.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("test configuration: %v\n%s", err, doc)
	}
	data, err := toml.Marshal(v)
	if err != nil {
		t.Fatalf("test configuration: %v", err)
	}
	return string(data)
}

// start runs quay with the configuration, composed of YAML fragments, until
// the test ends.
func start(t testing.TB, config string, vars ...map[string]string) *quay {
	t.Helper()
	return startTOML(t, toTOML(t, config), vars...)
}

// startTOML runs quay with the TOML configuration until the test ends.
func startTOML(t testing.TB, config string, vars ...map[string]string) *quay {
	t.Helper()
	q := &quay{t: t, config: filepath.Join(t.TempDir(), "quay.toml"), log: &logBuffer{}}
	write(t, q.config, config)
	lookup := env(nil)
	if len(vars) > 0 {
		lookup = env(vars[0])
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan map[string]net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- app.Run(ctx, []string{"-config", q.config}, app.Options{
			Log: q.log, Lookup: lookup, Started: func(a map[string]net.Addr) { started <- a },
		})
	}()
	select {
	case q.addrs = <-started:
	case err := <-done:
		t.Fatalf("quay did not start: %v\n%s", err, q.log)
	case <-time.After(10 * time.Second):
		t.Fatalf("quay did not start in time\n%s", q.log)
	}
	var once sync.Once
	var result error
	q.stop = func() error {
		once.Do(func() {
			cancel()
			select {
			case result = <-done:
			case <-time.After(20 * time.Second):
				result = fmt.Errorf("quay did not stop")
			}
		})
		return result
	}
	t.Cleanup(func() {
		if err := q.stop(); err != nil {
			t.Errorf("stop: %v", err)
		}
		if t.Failed() {
			t.Log(q.log)
		}
	})
	return q
}

func (q *quay) url(path string) string {
	return "http://" + q.addrs["public"].String() + path
}

var client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

type response struct {
	status int
	header http.Header
	body   string
}

func do(t testing.TB, c *http.Client, method, url, body string, header ...string) response {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		if header[i] == "Host" {
			req.Host = header[i+1]
			continue
		}
		req.Header.Add(header[i], header[i+1])
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response{res.StatusCode, res.Header, string(data)}
}

func (q *quay) get(path string, header ...string) response {
	q.t.Helper()
	return do(q.t, client, http.MethodGet, q.url(path), "", header...)
}

func (q *quay) admin(method, path string, header ...string) response {
	q.t.Helper()
	return do(q.t, client, method, "http://"+q.addrs["admin"].String()+path, "", header...)
}

// reload writes a new configuration, composed of YAML fragments, and asks
// quay to load it.
func (q *quay) reload(config string) response {
	q.t.Helper()
	return q.reloadTOML(toTOML(q.t, config))
}

// reloadTOML writes a new TOML configuration and asks quay to load it.
func (q *quay) reloadTOML(config string) response {
	q.t.Helper()
	write(q.t, q.config, config)
	return q.admin(http.MethodPost, "/reload")
}

func dial(t testing.TB, address string, tlsConfig *tls.Config) *grpc.ClientConn {
	t.Helper()
	creds := insecure.NewCredentials()
	if tlsConfig != nil {
		creds = credentials.NewTLS(tlsConfig)
	}
	conn, err := grpc.NewClient("passthrough:///"+address, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// say calls test.v1.Echo/Say with metadata given as key, value pairs.
func say(t testing.TB, conn *grpc.ClientConn, text string, md ...string) (backend, headers string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if len(md) > 0 {
		ctx = metadata.AppendToOutgoingContext(ctx, md...)
	}
	out := testbackend.Message("Reply")
	err = conn.Invoke(ctx, "/"+testbackend.Service+"/Say", testbackend.Request(text), out)
	return testbackend.Field(out, "backend"), testbackend.Field(out, "headers"), err
}

func backend(t testing.TB, name string, opts ...grpc.ServerOption) *testbackend.Backend {
	t.Helper()
	b, err := testbackend.Start(name, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

const base = `
listeners:
  - name: public
    address: 127.0.0.1:0
admin:
  address: 127.0.0.1:0
`
