package control

import (
	"encoding/json"
	"testing"

	"github.com/luminyra/seal"
)

// A person's display name cannot pass for an API key in the audit log.
func TestWardCallerName(t *testing.T) {
	claims := func(name string) *seal.Claims {
		return &seal.Claims{Subject: "u-1", Raw: map[string]json.RawMessage{
			"roles":              json.RawMessage(`["editor"]`),
			"preferred_username": json.RawMessage(`"` + name + `"`),
			"email":              json.RawMessage(`"a@example.com"`),
		}}
	}
	for name, want := range map[string]string{"alice": "alice", "key:deploy": "a@example.com"} {
		c, err := wardCaller(claims(name))
		if err != nil || c.Name != want || c.Role != RoleEditor {
			t.Errorf("wardCaller(%q) = %+v, %v; want name %q", name, c, err, want)
		}
	}
}
