package gateway

import (
	"testing"
	"time"

	"github.com/luminyra/quay/internal/config"
)

func TestFingerprintFollowsPointers(t *testing.T) {
	route := func(maxBytes int64) config.Route {
		var r config.Route
		r.Name = "api"
		r.Timeout = 5 * time.Second
		r.Plugins.Cache = &config.Cache{MaxBytes: maxBytes}
		return r
	}
	// Each reload decodes the configuration anew, so equal settings sit
	// behind different pointers.
	if a, b := fingerprint(route(1<<20)), fingerprint(route(1<<20)); a != b {
		t.Errorf("equal routes: %s != %s", a, b)
	}
	if a, b := fingerprint(route(1<<20)), fingerprint(route(2<<20)); a == b {
		t.Errorf("different routes share %s", a)
	}
	m := func(v string) map[string]*string { return map[string]*string{"a": &v, "b": nil} }
	if fingerprint(m("x")) != fingerprint(m("x")) || fingerprint(m("x")) == fingerprint(m("y")) {
		t.Error("maps are not compared by content")
	}
	if fingerprint([]string(nil)) == fingerprint([]string{}) || fingerprint("a", "b") == fingerprint("ab") {
		t.Error("distinct values collide")
	}
	type node struct{ next *node }
	n := &node{}
	n.next = n
	_ = fingerprint(n) // must not loop forever
}
