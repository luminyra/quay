package control

import (
	"os"
	"testing"
)

// The files in examples/control load and validate.
func TestExamples(t *testing.T) {
	cfg, err := Program(func(string) (string, bool) { return "", false }).Load[Config]([]string{"-config", "../../examples/control/control.toml"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newAuthenticator(cfg); err != nil {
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
