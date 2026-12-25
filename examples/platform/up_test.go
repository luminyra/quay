package platform_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestUpAgain runs up.sh with a docker and a curl that do nothing. A service
// whose configuration a newer checkout changes needs a new container: that of
// before has the file mounted that up.sh replaced.
func TestUpAgain(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{
		"docker": `echo "$*" >> "$DOCKER_LOG"; case "$*" in *psql*) echo 1 ;; esac`,
		"curl":   `echo '{"appId":"app_1","secret":"sk_1","userId":"user_1","accessToken":"t"}'`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("up.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "up.sh"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dir, "config"), os.DirFS("config")); err != nil {
		t.Fatal(err)
	}
	removed := regexp.MustCompile(`(?m)^compose rm -sf (.+)$`)
	// up returns the services whose containers it removed.
	up := func() (services []string) {
		t.Helper()
		log := filepath.Join(t.TempDir(), "docker.log")
		cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(dir, "up.sh"))
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "DOCKER_LOG="+log, "STRIPE_SECRET_KEY=")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		calls, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		before, _, ok := strings.Cut(string(calls), "compose up -d --build\n")
		if !ok {
			t.Fatalf("nothing started:\n%s", calls)
		}
		for _, m := range removed.FindAllStringSubmatch(before, -1) {
			if m[1] != "stripe-cli" {
				services = append(services, m[1])
			}
		}
		return services
	}
	if got := up(); got != nil {
		t.Errorf("first run: new containers for %q", got)
	}
	if got := up(); got != nil {
		t.Errorf("nothing changed: new containers for %q", got)
	}
	for _, f := range []string{"ward.toml", "quay.toml", "s3.json"} {
		p := filepath.Join(dir, "config", f)
		old, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, append(old, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := up(); !slices.Equal(got, []string{"ward", "storage", "quay"}) {
		t.Errorf("new containers for %q", got)
	}
}
