//go:build unix

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestMain lets a test run this binary as quay itself, which an upgrade then
// starts again with the same arguments and environment.
func TestMain(m *testing.M) {
	if os.Getenv("QUAY_TEST_MAIN") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// In a binary upgrade the new process registers before the old one leaves,
// so Consul lists a gateway throughout, however long the registration takes.
func TestUpgradeStaysRegistered(t *testing.T) {
	var mu sync.Mutex
	listed, empty := map[string]bool{}, false
	var order []string
	agent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/agent/service/register" {
			var e struct{ ID string }
			_ = json.NewDecoder(r.Body).Decode(&e)
			time.Sleep(300 * time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			listed[e.ID] = true
			order = append(order, "+"+e.ID)
		} else if id, ok := strings.CutPrefix(r.URL.Path, "/v1/agent/service/deregister/"); ok {
			mu.Lock()
			defer mu.Unlock()
			delete(listed, id)
			empty = empty || len(listed) == 0
			order = append(order, "-"+id)
		}
	}))
	defer agent.Close()

	dir := t.TempDir()
	config, pidFile := filepath.Join(dir, "quay.toml"), filepath.Join(dir, "quay.pid")
	if err := os.WriteFile(config, []byte(`
listeners = [{name = "public", address = "127.0.0.1:0"}]
admin.disabled = true
clusters = [{name = "a", endpoints = [{address = "127.0.0.1:1"}]}]
routes = [{name = "a", cluster = "a", plugins = {auth = {public = true}}}]
upgrade = {enabled = true, pid_file = "`+pidFile+`"}
registration = {enabled = true, address = "gateway.internal:8080", consul = {addr = "`+agent.URL+`"}}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	fail := func(what string) {
		t.Helper()
		out, _ := os.ReadFile(log.Name())
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("%s; registrations %v\n%s", what, order, out)
	}
	pid := func() int {
		data, _ := os.ReadFile(pidFile)
		n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		return n
	}
	eventually := func(ok func() bool) bool {
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if ok() {
				return true
			}
		}
		return false
	}
	registered := func(n int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return len(order) == n }
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := exec.Command(exe, "-config", config)
	old.Env = append(os.Environ(), "QUAY_TEST_MAIN=1")
	old.Stdout, old.Stderr = log, log
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- old.Wait() }()
	defer old.Process.Kill()
	if !eventually(func() bool { return registered(1)() && pid() == old.Process.Pid }) {
		fail("not registered")
	}
	if err := old.Process.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			fail("the old process: " + err.Error())
		}
	case <-time.After(20 * time.Second):
		fail("the old process did not leave")
	}
	next := pid()
	if next == 0 || next == old.Process.Pid {
		fail("no new process")
	}
	defer func() { _ = syscall.Kill(next, syscall.SIGKILL) }()
	mu.Lock()
	gap := empty
	mu.Unlock()
	if gap || !registered(3)() {
		fail("Consul listed no gateway for a while")
	}
	if err := syscall.Kill(next, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if !eventually(registered(4)) {
		fail("the new process did not leave Consul")
	}
	_ = eventually(func() bool { return syscall.Kill(next, 0) != nil })
}
