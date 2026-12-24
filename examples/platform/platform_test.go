// Package platform holds the reference configuration of quay in front of
// ward, lark and pier. Its test keeps the file valid.
package platform_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/mint"
	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
)

// TestConfig loads quay.toml as quay check does, with the identity secret in
// a file of the test's own.
func TestConfig(t *testing.T) {
	cfg := load(t, "quay.toml")
	ward := cfg.Auth.Providers[0]
	if ward.Kind() != "ward" || len(cfg.Routes) != 7 || len(cfg.Listeners) != 2 {
		t.Errorf("unexpected configuration: %+v", cfg)
	}
}

// TestLocal loads the configuration that up.sh writes for compose.yaml,
// whose gRPC clusters follow Consul and which calls the services with
// mutual TLS.
func TestLocal(t *testing.T) {
	cfg := load(t, "config/quay.toml")
	if len(cfg.Routes) != 10 || cfg.Discovery["consul"].Consul == nil || cfg.Auth.Providers[0].Ward.JWKSTLS == nil {
		t.Errorf("unexpected configuration: %+v", cfg)
	}
}

func load(t *testing.T, name string) config.Config {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.ReplaceAll(string(data), "@APP_ID@", "01J9ZQ4M3V6B7N8P9R0S1T2U3W"))
	dir := t.TempDir()
	secret := filepath.Join(dir, "identity")
	if err := os.WriteFile(secret, []byte(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const path = "/run/secrets/quay-identity"
	if !strings.Contains(string(data), path) {
		t.Fatalf("quay.toml does not read %s", path)
	}
	if strings.Contains(string(data), "/run/certs/") {
		data = []byte(strings.ReplaceAll(string(data), "/run/certs/", certificates(t)+"/"))
	}
	file := filepath.Join(dir, "quay.toml")
	if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(data), path, secret)), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-config", file}
	sources, err := app.Load(args, func(string) (string, bool) { return "", false }, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := sources.Program.Load[config.Config](args)
	if err != nil {
		t.Fatal(err)
	}
	if err := gateway.Check(&cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// certificates writes what up.sh issues to quay, ca.pem, cert.pem and
// key.pem, and returns their directory.
func certificates(t *testing.T) string {
	t.Helper()
	ca, err := mint.NewCA("platform")
	if err != nil {
		t.Fatal(err)
	}
	pair, err := ca.Issue(mint.Leaf{Hosts: []string{"quay", "spiffe://luminyra.internal/quay"}, TTL: 90 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{"ca.pem": ca.PEM(), "cert.pem": pair.Cert, "key.pem": pair.Key} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
