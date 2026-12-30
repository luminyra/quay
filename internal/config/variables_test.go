package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/luminyra/conf"
)

func TestOwnVariable(t *testing.T) {
	for name, want := range map[string]bool{
		"QUAY_CONFIG":           true,
		"QUAY_CONTROL_KEY":      true,
		"QUAY_CONTROL_KEY_FILE": true,
		"QUAY_CONSUL_TOKEN":     true,
		"QUAY_CTL_KEY":          true,
		"GREETING":              false,
		"QUAY_GREETING":         false, // no setting of quay's
		"STRIPE_KEY_FILE":       false,
	} {
		if got := OwnVariable(name); got != want {
			t.Errorf("OwnVariable(%s) = %v", name, got)
		}
	}
	// Every setting that has a variable, secrets among them.
	for f := range conf.Fields[Config]() {
		if f.Env != "" && !OwnVariable("QUAY_"+f.Env) {
			t.Errorf("QUAY_%s is free to read", f.Env)
		}
	}
}

func TestReferences(t *testing.T) {
	got := References([]byte("a = \"${ONE}\"\nb = \"x${TWO}y${ONE}\"\nc = \"$${NOT}\"\n"))
	if !slices.Equal(got, []string{"ONE", "TWO"}) {
		t.Errorf("References = %v", got)
	}
}

func TestMayRead(t *testing.T) {
	for _, tc := range []struct {
		allowed []string
		name    string
		want    bool
	}{
		{nil, "ANY", true}, // not set
		{[]string{}, "ANY", false},
		{[]string{"*"}, "ANY", true},
		{[]string{"ONE", "APP_*"}, "ONE", true},
		{[]string{"ONE", "APP_*"}, "APP_KEY", true},
		{[]string{"ONE", "APP_*"}, "ONES", false},
	} {
		if got := (Control{Variables: tc.allowed}).MayRead(tc.name); got != tc.want {
			t.Errorf("%v allows %s = %v", tc.allowed, tc.name, got)
		}
	}
}

func TestControlVariablesValid(t *testing.T) {
	for pattern, want := range map[string]bool{"ONE": true, "APP_*": true, "*": true, "": false, "A*B": false, "${ONE}": false} {
		if got := variablePattern.MatchString(pattern); got != want {
			t.Errorf("%q valid = %v", pattern, got)
		}
	}
}

func TestSecretReferences(t *testing.T) {
	got := SecretReferences([]byte(`
[admin]
address = "${ADMIN_ADDRESS}"
write_token = "${ADMIN_TOKEN}"
[control]
url = "${CONTROL_URL}"
key = "${NODE_KEY}"
[[auth.providers]]
name = "h"
hmac.keys = [{id = "a", secret = "${SIGNING}"}]
`))
	slices.Sort(got)
	if strings.Join(got, " ") != "ADMIN_TOKEN NODE_KEY SIGNING" {
		t.Errorf("SecretReferences = %v", got)
	}
	if got := SecretReferences([]byte("= broken")); got != nil {
		t.Errorf("of a broken file: %v", got)
	}
}
