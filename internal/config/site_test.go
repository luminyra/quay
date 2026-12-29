package config_test

import (
	"strings"
	"testing"
)

func TestStaticListener(t *testing.T) {
	const doc = `
admin: {disabled: true}
listeners:
  - name: web
    address: ":8080"
    max_body_bytes: 1024
    sites: [{action: static, root: /srv/web, path: "^/"}]
`
	if _, err := decode(t, doc); err != nil {
		t.Fatal(err)
	}
	for old, replacement := range map[string]string{
		"1024":           "-1",
		"^/":             "[",
		"/srv/web":       "relative",
		"static":         "gateway",
		"action: static": "action: local_proxy, target: '127.0.0.1:9090'",
	} {
		if _, err := decode(t, strings.Replace(doc, old, replacement, 1)); err == nil {
			t.Errorf("accepted %s", replacement)
		}
	}
}

func TestInvalidEdgeSite(t *testing.T) {
	for _, rule := range []string{"action: deny, status: 200", "action: redirect, target: /, status: 404", "action: static, root: /srv, fallback: ../file", "action: static, root: /srv, max_body_bytes: -1"} {
		if _, err := decode(t, "admin: {disabled: true}\nlisteners:\n  - name: web\n    address: ':8080'\n    sites: [{"+rule+"}]\n"); err == nil {
			t.Errorf("accepted %s", rule)
		}
	}
}
