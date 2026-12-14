package gateway

import (
	"log/slog"
	"testing"

	"github.com/luminyra/lane"
	"github.com/luminyra/quay/internal/config"
)

// TestMessages fails when an error of quay's or lane's lacks a translation,
// or when an English file differs from the text in the code.
func TestMessages(t *testing.T) {
	g := &Gateway{logger: slog.New(slog.DiscardHandler)}
	bundle, err := g.loadMessages(config.I18n{})
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	for _, m := range messages {
		all[m.key] = m.text
	}
	for reason, text := range lane.ErrorMessages() {
		all["lane/"+reason] = text
	}
	required := map[string]map[string]any{}
	for key, text := range all {
		required[key] = nil
		if got, ok := bundle.Translate("en", key, nil); !ok || got != text {
			t.Errorf("%s: %q in en.json, %q in the code", key, got, text)
		}
	}
	if err := bundle.Require(required); err != nil {
		t.Error(err)
	}
	if _, ok := g.Translate("en", "quay/FORBIDDEN", nil); ok {
		t.Error("translated before any configuration")
	}
}
