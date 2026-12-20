package app

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/luminyra/conf"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
)

// A reload that changes the configuration applies it once: the OnChange
// function applies it, and reload does not apply it again.
func TestReloadAppliesOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quay.toml")
	doc := func(timeout string) []byte {
		return []byte(`listeners = [{name = "public", address = "127.0.0.1:0"}]

[[clusters]]
name = "web"
[[clusters.endpoints]]
address = "127.0.0.1:1"

[[routes]]
name = "web"
cluster = "web"
timeout = "` + timeout + `"
[routes.plugins.auth]
public = true
`)
	}
	if err := os.WriteFile(path, doc("1s"), 0o600); err != nil {
		t.Fatal(err)
	}
	live, err := conf.Watch[config.Config](conf.Reload{Sources: []conf.Source{conf.File(path, config.Decode)}})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	gw := gateway.New(gateway.Options{Logger: logger, Wait: -1})
	defer gw.Close()
	a := &app{live: live, gw: gw, logger: logger}
	if err := a.apply(); err != nil {
		t.Fatal(err)
	}
	live.OnChange(func(_, _ *config.Config) { _ = a.apply() })

	if err := os.WriteFile(path, doc("2s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.reload(); err != nil {
		t.Fatal(err)
	}
	if a.applies != 2 {
		t.Errorf("a changed configuration was applied %d times, want 1", a.applies-1)
	}
	// An unchanged one is applied again, so that the files it names are
	// read again.
	if err := a.reload(); err != nil {
		t.Fatal(err)
	}
	if a.applies != 3 {
		t.Errorf("an unchanged configuration was applied %d times, want 1", a.applies-2)
	}
	// A configuration that the gateway rejects fails the reload.
	if err := os.WriteFile(path, append(doc("3s"), "[routes.plugins.rate_limit.global]\nrate = 1\nshared = true\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.reload(); err == nil {
		t.Error("a rejected configuration reloaded without error")
	}
}
