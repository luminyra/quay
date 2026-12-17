package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "quay.toml")
	content := `
listeners = [{name = "public", address = ":0"}]
clusters = [{name = "a", endpoints = [{address = "127.0.0.1:1"}]}]
routes = [{name = "a", cluster = "a", plugins = {auth = {public = true}}}]
`
	if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
		ok   bool
	}{
		{[]string{"check", "-config", config}, "configuration ok: 1 listeners", true},
		{[]string{"check", "-config", dir + "/none"}, "", false},
		{[]string{"check", "-h"}, "", false},
		{[]string{"apikey", "-prefix", "quay"}, "key (shown once): quay_", true},
		{[]string{"apikey", "-prefix", "!"}, "", false},
		{[]string{"apikey", "-nope"}, "", false},
		{[]string{"apikey", "-role", "publisher", "-name", "ci"}, "role = \"publisher\"", true},
		{[]string{"apikey", "-role", "root"}, "", false},
		{[]string{"apikey", "-role", "node", "-prefix", "quay"}, "", false},
		{[]string{"version"}, "", true},
		{[]string{"-config", dir + "/none"}, "", false},
	} {
		var out bytes.Buffer
		err := run(context.Background(), c.args, &out)
		if (err == nil) != c.ok || !strings.Contains(out.String(), c.want) {
			t.Errorf("run(%v) = %v, %q", c.args, err, out.String())
		}
	}
	// Referenced files are checked too.
	if err := os.WriteFile(config, []byte(strings.Replace(content, `address = ":0"`, `address = ":0", tls = {cert_file = "no", key_file = "no"}`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"check", "-config", config}, &bytes.Buffer{}); err == nil {
		t.Error("a missing certificate passed the check")
	}
}
