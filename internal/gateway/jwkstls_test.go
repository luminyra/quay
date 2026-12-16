package gateway_test

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/mint"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/seal"
)

// A ward that serves its keys only over mutual TLS: the provider fetches
// them with jwks_tls, and a token it signed passes.
func TestWardKeysOverMutualTLS(t *testing.T) {
	ca, err := mint.NewCA("test")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	caFile := write("ca.pem", ca.PEM())
	server, err := ca.Issue(mint.Leaf{Hosts: []string{"ward", "127.0.0.1"}, TTL: 90 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	client, err := ca.Issue(mint.Leaf{Hosts: []string{"quay"}, TTL: 90 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := write("quay.pem", client.Cert), write("quay.key", client.Key)

	key, err := seal.GenerateKey("EdDSA")
	if err != nil {
		t.Fatal(err)
	}
	ring, _ := seal.NewKeyRing(key)
	signer, _ := seal.NewSigner(seal.SignerConfig{Issuer: "https://auth.test", Keys: ring, Type: seal.AccessTokenType})
	token, err := signer.Sign(t.Context(), seal.Token{Subject: "bob", Audience: []string{"app"}})
	if err != nil {
		t.Fatal(err)
	}

	pair, err := tls.X509KeyPair(server.Cert, server.Key)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca.PEM())
	ward := httptest.NewUnstartedServer(ring.Handler(time.Minute))
	ward.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert}
	ward.StartTLS()
	t.Cleanup(ward.Close)
	port := ward.Listener.Addr().String()[strings.LastIndex(ward.Listener.Addr().String(), ":"):]

	provider := func(tlsDoc string) string {
		return `
auth:
  providers:
    - name: ward
      ward: {issuer: "https://auth.test", apps: [app], jwks_url: "https://127.0.0.1` + port + `/keys"` + tlsDoc + `}
clusters: [{name: web, endpoints: [{address: "` + upstream(t) + `"}]}]
routes: [{name: web, cluster: web, plugins: {auth: {providers: [ward]}}}]
`
	}
	for _, c := range []struct {
		name, doc string
		want      int
	}{
		{"jwks_tls", provider(`, jwks_tls: {ca_file: ` + caFile + `, cert_file: ` + certFile + `, key_file: ` + keyFile + `}`), http.StatusOK},
		{"no client certificate", provider(`, jwks_tls: {ca_file: ` + caFile + `}`), http.StatusServiceUnavailable},
		{"no jwks_tls", provider(``), http.StatusServiceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := gateway.New(gateway.Options{Logger: quiet()})
			t.Cleanup(func() { _ = g.Close() })
			if err := g.Apply(decode(t, c.doc)); err != nil {
				t.Fatal(err)
			}
			if res := serve(g, "GET", "/", "Authorization", "Bearer "+token); res.Code != c.want {
				t.Errorf("= %d, want %d: %s", res.Code, c.want, res.Body)
			}
			// Applying again keeps the client and its certificates.
			if err := g.Apply(decode(t, c.doc)); err != nil {
				t.Fatal(err)
			}
			if res := serve(g, "GET", "/", "Authorization", "Bearer "+token); res.Code != c.want {
				t.Errorf("again = %d, want %d", res.Code, c.want)
			}
		})
	}

	for _, bad := range []string{
		`, jwks_tls: {cert_file: ` + certFile + `}`,
		`, jwks_tls: {}`,
	} {
		if rejected(t, provider(bad)) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	plain := strings.Replace(provider(`, jwks_tls: {ca_file: `+caFile+`}`), "https://127", "http://127", 1)
	if rejected(t, plain) == nil {
		t.Error("accepted jwks_tls with an http URL")
	}
}

// rejected returns the error of decoding, validating or applying doc.
func rejected(t *testing.T, doc string) error {
	cfg := new(config.Config)
	err := config.Decode(toTOML(t, "listeners: [{name: p, address: \":0\"}]\nadmin: {disabled: true}\n"+doc), cfg)
	if err == nil {
		err = cfg.Validate()
	}
	if err == nil {
		g := gateway.New(gateway.Options{Logger: quiet()})
		defer g.Close()
		err = g.Apply(cfg)
	}
	return err
}
