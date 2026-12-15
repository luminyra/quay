package gateway_test

import (
	"testing"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/codec/yaml"
)

// toTOML converts a configuration that a test composes from YAML fragments,
// which concatenate where TOML tables cannot, into the TOML that quay reads.
func toTOML(t testing.TB, doc string) []byte {
	t.Helper()
	var v map[string]any
	if err := yaml.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("test configuration: %v\n%s", err, doc)
	}
	data, err := toml.Marshal(v)
	if err != nil {
		t.Fatalf("test configuration: %v", err)
	}
	return data
}
