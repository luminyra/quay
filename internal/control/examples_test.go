package control

import (
	"os"
	"strings"
	"testing"

	portcontrol "github.com/luminyra/quay/internal/port/control"
)

// The files in examples/control load and validate.
func TestExamples(t *testing.T) {
	cfg, err := Program(func(string) (string, bool) { return "", false }).Load[Config]([]string{"-config", "../../examples/control/control.toml"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := portcontrol.NewAuthenticator(cfg.Keys, cfg.Ward); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../examples/control/routes.toml")
	if err != nil {
		t.Fatal(err)
	}
	rs, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if problems := Validate(rs, cfg.Validation); len(problems) > 0 {
		t.Fatal(problems)
	}
}

// Everybody knows the keys of examples/control, so only a control plane that
// this machine alone reaches takes them.
func TestDemoKeys(t *testing.T) {
	load := func(address string) (Config, error) {
		return Program(func(name string) (string, bool) { return address, name == "QUAY_CONTROL_HTTP_ADDRESS" }).
			Load[Config]([]string{"-config", "../../examples/control/control.toml"})
	}
	for address, ok := range map[string]bool{"127.0.0.1:9902": true, "localhost:9902": true, "[::1]:9902": true, ":9902": false, "0.0.0.0:9902": false, "10.0.0.7:9902": false} {
		cfg, err := load(address)
		if (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
			continue
		}
		if err != nil && (!strings.Contains(err.Error(), "keys[0].sha256") || !strings.Contains(err.Error(), "keys[1].sha256")) {
			t.Errorf("%s: %v", address, err)
		}
		if err == nil && (cfg.HTTP.Address != address || len(cfg.Keys) != len(demoKeys)) {
			t.Errorf("%s: loaded %+v", address, cfg.HTTP)
		}
	}
}
