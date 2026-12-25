package app_test

import (
	"context"
	"io"
	"testing"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf/conftest"
	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/config"
)

// No secret of the configuration shows in the log or in an error, whether it
// is right, malformed or of the wrong type.
func TestHidesSecrets(t *testing.T) {
	noVars := func(string) (string, bool) { return "", false }
	sources, err := app.Load(nil, noVars, "", false)
	if err != nil {
		t.Fatal(err)
	}
	conftest.HidesSecrets(t, conftest.Secrets[config.Config]{
		Program: sources.Program,
		Encode:  toml.Marshal,
		Config: `
admin = { address = "127.0.0.1:0", write_token = "0123456789abcdef0123456789abcdef" }
listeners = [{ name = "web", address = "127.0.0.1:0" }]
clusters = [{ name = "app", endpoints = [{ address = "127.0.0.1:1" }] }]
shared_store.nats.url = "nats://nats:hunter2@127.0.0.1:1"

[auth]
identity.secret = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="

[[auth.providers]]
name = "partners"
hmac.keys = [{ id = "acme", secret = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc=", subject = "acme" }]

[[auth.providers]]
name = "agents"
api_key.prefix = "ak"
api_key.store = { url = "http://user:hunter2@127.0.0.1:1/keys/{id}", token = "store-token" }

[[routes]]
name = "all"
match.prefix = "/"
cluster = "app"
plugins.auth = { providers = ["partners", "agents"] }
`,
		Run: func(ctx context.Context, args []string, out io.Writer) error {
			return app.Run(ctx, args, app.Options{Log: out, Lookup: noVars})
		},
	})
}
