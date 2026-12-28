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
