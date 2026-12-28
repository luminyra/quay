package control

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	portcontrol "github.com/luminyra/quay/internal/port/control"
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
		c, err := portcontrol.WardCaller(claims(name), Ward{}.RoleLists())
		if err != nil || c.Name != want || c.Role != RoleEditor {
			t.Errorf("wardCaller(%q) = %+v, %v; want name %q", name, c, err, want)
		}
	}
}

// loadWard reads a file whose [ward] ends in more.
func loadWard(t *testing.T, more string) (Ward, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control.toml")
	file := "[database]\nurl = \"postgres://db/quay\"\n[ward]\nissuer = \"https://auth.example.com\"\napp = \"console\"\n" + more
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Program(func(string) (string, bool) { return "", false }).Load[Config]([]string{"-config", path})
	if cfg.Ward == nil {
		t.Fatalf("no ward: %v", err)
	}
	return *cfg.Ward, err
}

// People have the strongest role that one of their roles in ward's app names,
// by quay's own names or the plain ones, unless the file leaves those out.
func TestWardRoles(t *testing.T) {
	const (
		own     = `viewer_roles = ["quay.viewer"]` + "\n" + `editor_roles = ["quay.editor"]` + "\n" + `publisher_roles = ["quay.publisher"]`
		noneBut = "viewer_roles = []\neditor_roles = []\npublisher_roles = [\"gateway-team\"]"
	)
	for _, tt := range []struct {
		file string
		held []string
		want Role // empty is refused
	}{
		{"", []string{"viewer"}, RoleViewer},
		{"", []string{"editor"}, RoleEditor},
		{"", []string{"publisher"}, RolePublisher},
		{"", []string{"quay.viewer"}, RoleViewer},
		{"", []string{"quay.editor"}, RoleEditor},
		{"", []string{"quay.publisher"}, RolePublisher},
		{"", []string{"quay.editor", "editor"}, RoleEditor},
		{"", []string{"viewer", "quay.publisher"}, RolePublisher},
		{"", []string{"quay.viewer", "editor"}, RoleEditor},
		{"", nil, ""},
		{"", []string{"admin", "node", "quay.node", "mast.publisher", "Publisher", ""}, ""},
		{own, []string{"viewer", "editor", "publisher"}, ""},
		{own, []string{"publisher", "quay.viewer"}, RoleViewer},
		{own, []string{"quay.publisher"}, RolePublisher},
		{`publisher_roles = ["quay.publisher"]`, []string{"publisher", "editor"}, RoleEditor},
		{noneBut, []string{"quay.viewer", "editor", "publisher"}, ""},
		{noneBut, []string{"gateway-team"}, RolePublisher},
	} {
		w, err := loadWard(t, tt.file)
		if err != nil {
			t.Fatalf("%s: %v", tt.file, err)
		}
		held, err := json.Marshal(tt.held)
		if err != nil {
			t.Fatal(err)
		}
		c, err := portcontrol.WardCaller(&seal.Claims{Subject: "u-1", Raw: map[string]json.RawMessage{"roles": held}}, w.RoleLists())
		if c.Role != tt.want || (tt.want == "") != errors.Is(err, ErrNoRole) {
			t.Errorf("%q with %q: role %q, %v; want %q", tt.held, tt.file, c.Role, err, tt.want)
		}
	}
}

func TestWardRolesAreNamed(t *testing.T) {
	for more, field := range map[string]string{
		`viewer_roles = [""]`:                                        "ward.viewer_roles[0]",
		`editor_roles = ["quay.editor", " editor"]`:                  "ward.editor_roles[1]",
		"viewer_roles = []\neditor_roles = []\npublisher_roles = []": "ward.publisher_roles",
	} {
		_, err := loadWard(t, more)
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("%s: %v, want an error of %s", more, err, field)
		}
	}
}
