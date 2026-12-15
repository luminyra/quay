// Package platform holds the reference configuration of quay in front of
// ward, lark and pier. Its test keeps the file valid.
package platform_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
)

// TestConfig loads quay.yaml as quay check does, with the identity secret in
// a file of the test's own.
func TestConfig(t *testing.T) {
	data, err := os.ReadFile("quay.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	secret := filepath.Join(dir, "identity")
	if err := os.WriteFile(secret, []byte(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const path = "/run/secrets/quay-identity"
	if !strings.Contains(string(data), path) {
		t.Fatalf("quay.yaml does not read %s", path)
	}
	file := filepath.Join(dir, "quay.yaml")
	if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(data), path, secret)), 0o600); err != nil {
		t.Fatal(err)
	}
	program, _ := app.Program(func(string) (string, bool) { return "", false })
	cfg, err := program.Load[config.Config]([]string{"-config", file})
	if err != nil {
		t.Fatal(err)
	}
	if err := gateway.Check(&cfg); err != nil {
		t.Fatal(err)
	}
	ward := cfg.Auth.Providers[0]
	if ward.Kind() != "ward" || len(cfg.Routes) != 5 || len(cfg.Listeners) != 2 {
		t.Errorf("unexpected configuration: %+v", cfg)
	}
}
