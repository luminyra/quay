package app_test

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/mint"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	gcreds "google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

type pki struct {
	ca                *mint.CA
	pool              *x509.CertPool
	dir               string
	caFile, cert, key string
}

func newPKI(t *testing.T, hosts ...string) pki {
	t.Helper()
	ca, err := mint.NewCA("test CA")
	if err != nil {
		t.Fatal(err)
	}
	p := pki{ca: ca, pool: x509.NewCertPool(), dir: t.TempDir()}
	p.pool.AppendCertsFromPEM(ca.PEM())
	p.caFile = filepath.Join(p.dir, "ca.pem")
	write(t, p.caFile, string(ca.PEM()))
	p.cert, p.key = p.issue(t, "server", hosts...)
	return p
}

func (p pki) issue(t *testing.T, name string, hosts ...string) (cert, key string) {
	t.Helper()
	pair, err := p.ca.Issue(mint.Leaf{Hosts: hosts})
	if err != nil {
		t.Fatal(err)
	}
	cert, key = filepath.Join(p.dir, name+".crt"), filepath.Join(p.dir, name+".key")
	write(t, cert, string(pair.Cert))
	write(t, key, string(pair.Key))
	return cert, key
}

func (p pki) pair(t *testing.T, name string, hosts ...string) tls.Certificate {
	t.Helper()
	cert, key := p.issue(t, name, hosts...)
	c, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTLS(t *testing.T) {
	front, back := newPKI(t, "127.0.0.1"), newPKI(t, "echo.internal")
	clientCert, clientKey := back.issue(t, "quay", "spiffe://test/quay")
	backTLS, err := tls.LoadX509KeyPair(back.cert, back.key)
	if err != nil {
		t.Fatal(err)
	}
	// The backend accepts only the gateway's certificate.
	secured := backend(t, "tls", grpc.Creds(gcreds.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{backTLS}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: back.pool,
	})))

	config := func(caFile string) string {
		return `
listeners:
  - name: public
    address: 127.0.0.1:0
    tls:
      cert_file: ` + front.cert + `
      key_file: ` + front.key + `
      client_ca_file: ` + front.caFile + `
      client_auth: optional
      min_version: "1.3"
admin: {address: "127.0.0.1:0"}
auth:
  providers:
    - name: mesh
      mtls:
        allow: ["spiffe://test/ns/*/sa/orders"]
        scopes: {"spiffe://test/ns/*/sa/orders": ["orders"]}
clusters:
  - name: echo
    protocol: h2
    server_name: echo.internal
    endpoints: [{address: "` + secured.Address + `"}]
    upstream_tls: {ca_file: ` + caFile + `, cert_file: ` + clientCert + `, key_file: ` + clientKey + `}
routes:
  - name: api
    match: {prefix: /v1}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {providers: [mesh], scopes: [orders]}}
  - name: grpc
    cluster: echo
    plugins: {auth: {providers: [mesh]}}
`
	}
	q := start(t, config(back.caFile))
	address := q.addrs["public"].String()
	clientTLS := func(certs ...tls.Certificate) *tls.Config {
		return &tls.Config{RootCAs: front.pool, Certificates: certs, ServerName: "127.0.0.1"}
	}
	orders := front.pair(t, "orders", "spiffe://test/ns/prod/sa/orders")
	other := front.pair(t, "other", "spiffe://test/ns/prod/sa/other")

	get := func(certs ...tls.Certificate) response {
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS(certs...), ForceAttemptHTTP2: true, DisableKeepAlives: true}}
		return do(t, c, "GET", "https://"+address+"/v1/echo/tls", "")
	}
	res := get(orders)
	if res.status != 200 || !strings.Contains(res.body, "identity-subject=spiffe://test/ns/prod/sa/orders") {
		t.Fatalf("mtls = %d %s", res.status, res.body)
	}
	if res = get(); res.status != http.StatusUnauthorized {
		t.Errorf("without certificate = %d", res.status)
	}
	if res = get(other); res.status != http.StatusForbidden {
		t.Errorf("unlisted certificate = %d", res.status)
	}
	conn := dial(t, address, clientTLS(orders))
	if name, _, err := say(t, conn, "grpc"); err != nil || name != "tls" {
		t.Fatalf("gRPC over TLS = %q %v", name, err)
	}
	if _, _, err := say(t, dial(t, address, clientTLS()), "grpc"); status.Code(err) != codes.Unauthenticated {
		t.Errorf("gRPC without certificate = %v", err)
	}

	// Another authority for the upstream takes effect on reload, and fails
	// the handshake.
	if res := q.reload(config(front.caFile)); res.status != 200 {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	if _, _, err := say(t, conn, "grpc"); status.Code(err) != codes.Unavailable {
		t.Errorf("wrong upstream CA = %v", err)
	}
	if res := q.reload(config(back.caFile)); res.status != 200 {
		t.Fatalf("reload = %d %s", res.status, res.body)
	}
	if _, _, err := say(t, conn, "grpc"); err != nil {
		t.Errorf("restored = %v", err)
	}
	if res := q.admin("GET", "/status"); strings.Contains(res.body, "echo@") {
		t.Errorf("internal cluster name shown: %s", res.body)
	}
	if res := q.reload(config(filepath.Join(os.TempDir(), "no-such-ca"))); res.status != http.StatusUnprocessableEntity {
		t.Errorf("missing CA = %d %s", res.status, res.body)
	}
}
