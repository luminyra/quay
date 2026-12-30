package platform_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/luminyra/codec/toml"
)

// TestUpAgain runs up.sh with a docker and a curl that do nothing. A service
// whose configuration a newer checkout changes needs a new container: that of
// before has the file mounted that up.sh replaced.
func TestUpAgain(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{
		"docker": `echo "$*" >> "$DOCKER_LOG"; case "$*" in *psql*) echo 1 ;; *--print-secret*) echo whsec_listen ;; esac`,
		"curl":   `echo '{"id":"price_1","appId":"app_1","secret":"sk_1","userId":"user_1","accessToken":"t"}'`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"up.sh", "ports.sh"} {
		script, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), script, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(dir, "config"), os.DirFS("config")); err != nil {
		t.Fatal(err)
	}
	setup := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "local", "till-import.toml"))
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := toml.Unmarshal(data, &v); err != nil {
			t.Errorf("what till imports: %v\n%s", err, data)
		}
		return string(data)
	}
	removed := regexp.MustCompile(`(?m)^compose rm -sf (.+)$`)
	// up returns the services whose containers it removed.
	up := func(env ...string) (services []string) {
		t.Helper()
		log := filepath.Join(t.TempDir(), "docker.log")
		cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(dir, "up.sh"))
		cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "DOCKER_LOG=" + log}
		cmd.Env = append(cmd.Env, env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		calls, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		before, _, ok := strings.Cut(string(calls), " up -d --build\n")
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
	// Another port of the machine, in .env, reaches what has it written down.
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("# mine\nPORT_STORAGE=28333\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := up(); !slices.Equal(got, []string{"crate"}) {
		t.Errorf("another port: new containers for %q", got)
	}
	if got := setup(); strings.Contains(got, "[stripe]") {
		t.Errorf("till gets a payment provider without a key:\n%s", got)
	}
	// With a key, on a till without data, Stripe's test mode; again, no change.
	if err := os.Remove(filepath.Join(dir, "local", "till.env")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := up("STRIPE_SECRET_KEY=sk_test_1"); got != nil {
			t.Errorf("with Stripe's test mode: new containers for %q", got)
		}
		if got := setup(); !strings.Contains(got, `secret_key = "sk_test_1"`) || !strings.Contains(got, `webhook_secrets = ["whsec_listen"]`) || !strings.Contains(got, `stripe_price = "price_1"`) {
			t.Errorf("till gets\n%s", got)
		}
	}
}

// TestPorts checks that ports.sh and compose.yaml have the same ports with the
// same defaults, and that the environment goes before .env.
func TestPorts(t *testing.T) {
	compose, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if fixed := regexp.MustCompile(`"127\.0\.0\.1:\d+:\d+"`).FindString(string(compose)); fixed != "" {
		t.Errorf("%s cannot be changed", fixed)
	}
	script, err := os.ReadFile("ports.sh")
	if err != nil {
		t.Fatal(err)
	}
	ports := func(text []byte) []string {
		found := regexp.MustCompile(`\$\{PORT_[A-Z_]+:-\d+\}`).FindAllString(string(text), -1)
		slices.Sort(found)
		return slices.Compact(found)
	}
	if a, b := ports(compose), ports(script); len(a) != 15 || !slices.Equal(a, b) {
		t.Errorf("compose.yaml has %q\nports.sh has %q", a, b)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("PORT_WARD=1\nPORT_BELL=2\nCOMPOSE_PROJECT_NAME=other\nPATH=/nowhere\nPORT_$(false)=3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ports.sh"), script, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-euc", `. ./ports.sh; echo "$PORT_WARD $PORT_BELL $PORT_TILL $COMPOSE_PROJECT_NAME"; env | grep -c '^PORT_'`)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "PORT_WARD=9"}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "9 2 18082 other\n15\n" {
		t.Errorf("%v: %q", err, out)
	}
}
