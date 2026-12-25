package control

import (
	"context"
	"io"
	"testing"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf/conftest"
)

// No secret of the configuration shows in the log or in an error, whether it
// is right, malformed or of the wrong type.
func TestHidesSecrets(t *testing.T) {
	noVars := func(string) (string, bool) { return "", false }
	conftest.HidesSecrets(t, conftest.Secrets[Config]{
		Program: Program(noVars),
		Encode:  toml.Marshal,
		Public:  []string{"consul.key"},
		Config: `
http.address = "127.0.0.1:0"
database.url = "postgres://quay:hunter2@127.0.0.1:1/quay"
consul = { addr = "http://127.0.0.1:1", key = "quay/config.toml", token = "consul-token" }
ward = { issuer = "https://ward.test", app = "quay" }
`,
		Run: func(ctx context.Context, args []string, out io.Writer) error {
			return Run(ctx, args, Options{Log: out, Lookup: noVars})
		},
	})
}
