package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Every port the chain takes, all on 127.0.0.1 and apart from those of the
// resident services.
const (
	portQuay       = 27080
	portQuayAdmin  = 27081
	portWardHTTP   = 27101
	portWardGRPC   = 27102
	portWardInt    = 27103
	portWeir       = 27111
	portWeirInt    = 27112
	portTillHTTP   = 27121
	portTillGRPC   = 27122
	portTillInt    = 27123
	portBellHTTP   = 27131
	portBellGRPC   = 27132
	portBellInt    = 27133
	portMastHTTP   = 27141
	portMastGRPC   = 27142
	portMastInt    = 27143
	portCrateHTTP  = 27181
	portCrateGRPC  = 27182
	portCrateInt   = 27183
	portMurmurHTTP = 27191
	portMurmurGRPC = 27192
	portMurmurInt  = 27193
	portPierTCP    = 27201
	portPierWS     = 27202
	portPierInt    = 27203
	portLarkHTTP   = 27211
	portLarkGRPC   = 27212
	portLarkInt    = 27213
	portAtoll      = 27221
	portAtollInt   = 27222
	portApp        = 27151
	portStripe     = 27161
	portVendorA    = 27171
	portVendorB    = 27172
	portRobot      = 27173
	portPostgres   = 27032
	portNATS       = 27042
	portStorage    = 27083
	portMailSMTP   = 27025
	portMailHTTP   = 27026
	wardIssuer     = "http://auth.localhost:27080"
	appURL         = "http://localhost:27080" // ward takes no app.localhost as a redirect URI
	modelsURL      = "http://models.localhost:27080"
	payURL         = "http://pay.localhost:27080"
	filesURL       = "http://files.localhost:27080/v1/files"
	feedURL        = "http://feed.localhost:27080/v1/feed"
	accessTokenTTL = 40 * time.Second
)

var ports = []int{portQuay, portQuayAdmin, portWardHTTP, portWardGRPC, portWardInt, portWeir, portWeirInt,
	portTillHTTP, portTillGRPC, portTillInt, portBellHTTP, portBellGRPC, portBellInt, portMastHTTP, portMastGRPC,
	portMastInt, portPierTCP, portPierWS, portPierInt, portLarkHTTP, portLarkGRPC, portLarkInt, portAtoll, portAtollInt, portApp, portStripe, portVendorA, portVendorB, portRobot, portPostgres, portNATS, portStorage,
	portCrateHTTP, portCrateGRPC, portCrateInt, portMurmurHTTP, portMurmurGRPC, portMurmurInt, portMailSMTP, portMailHTTP}

// platform is the running chain: containers, processes and their secrets.
type platform struct {
	root    string // this directory
	dir     string // .run: binaries, configurations, logs, state
	secrets map[string]string
	offset  time.Duration // of the services' clocks from this machine's
	mu      sync.Mutex
	procs   map[string]*process
}

// now is the time that the services have.
func (p *platform) now() time.Time { return time.Now().Add(p.offset) }

type process struct {
	name string
	args []string
	env  []string
	cmd  *exec.Cmd
	done chan struct{}
}

func (p *platform) path(parts ...string) string {
	return filepath.Join(append([]string{p.dir}, parts...)...)
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func (p *platform) makeSecrets() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	b64 := func(n int) string { return base64.StdEncoding.EncodeToString(random(n)) }
	p.secrets = map[string]string{
		"SIGNING_KEY":    strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))),
		"PG_PASSWORD":    hex.EncodeToString(random(16)),
		"ADMIN_TOKEN":    hex.EncodeToString(random(32)),
		"ENCRYPTION_KEY": b64(32),
		"IDENTITY":       b64(48),
		"BELL_SECRETS":   b64(32),
		"WEIR_KEY":       b64(32),
		"MAST_SEAL":      b64(32),
		"TILL_KEY":       "till_sk_" + hex.EncodeToString(random(24)),
		"TILL_HOOK":      "whsec_" + b64(32),
		"TILL_SEAL":      b64(32),
		"STRIPE_HOOK":    "whsec_" + hex.EncodeToString(random(24)),
		"CRATE_KEY":      "crate_sk_" + hex.EncodeToString(random(24)),
		"CRATE_SEAL":     b64(32),
		"MURMUR_KEY":     "murmur_sk_" + hex.EncodeToString(random(24)),
		"LARK_SEAL":      b64(32),
		"MURMUR_SEAL":    b64(32),
		"S3_SECRET":      hex.EncodeToString(random(24)),
		"NATS_APP":       hex.EncodeToString(random(16)),
	}
	return nil
}

// lockFile is this user's on this machine, whatever directory a run is of:
// its ports and containers are the same.
func lockFile() string { return filepath.Join(os.TempDir(), "luminyra-chain.lock") }

// claim locks path until the process ends, and fails when another run has.
func claim(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return fmt.Errorf("another run is under way (%s is locked)", path)
	}
	held = f
	return nil
}

// held is the lock: a file that nobody refers to is closed.
var held *os.File

// checkPorts fails when anything listens on a port of the chain.
func checkPorts() error {
	var busy []string
	for _, port := range ports {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			busy = append(busy, strconv.Itoa(port))
			continue
		}
		l.Close()
	}
	if len(busy) > 0 {
		return fmt.Errorf("ports in use: %s", strings.Join(busy, " "))
	}
	return nil
}

// build compiles the services from the local source.
func (p *platform) build() error {
	g := make(chan error)
	limit := make(chan struct{}, 3) // this machine is shared
	programs := [][2]string{
		{"ward", "github.com/luminyra/ward/cmd/ward"}, {"weir", "github.com/luminyra/weir/cmd/weir"},
		{"till", "github.com/luminyra/till/cmd/till"}, {"stripe-fake", "github.com/luminyra/till/cmd/stripe-fake"},
		{"bell", "github.com/luminyra/bell/cmd/bell"}, {"mast", "github.com/luminyra/mast/cmd/mast"},
		{"crate", "github.com/luminyra/crate/cmd/crate"}, {"murmur", "github.com/luminyra/murmur/cmd/murmur"},
		{"pier", "github.com/luminyra/pier/cmd/pier"}, {"lark", "github.com/luminyra/lark/cmd/lark"}, {"atoll", "github.com/luminyra/atoll/cmd/atoll"},
		{"quay", "github.com/luminyra/quay/cmd/quay"}, {"app", "github.com/luminyra/quay/examples/chain/cmd/app"},
	}
	for _, t := range programs {
		go func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			cmd := exec.Command("go", "build", "-p", "2", "-o", p.path("bin", t[0]), t[1])
			cmd.Dir = p.root
			out, err := cmd.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("build %s: %w\n%s", t[0], err, out)
			}
			g <- err
		}()
	}
	var errs error
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("cc", "-dynamiclib", "-O1", "-o", p.path("bin", "clock.dylib"), filepath.Join(p.root, "clock", "clock.c")).CombinedOutput(); err != nil {
			errs = fmt.Errorf("build clock.dylib: %w\n%s", err, out)
		}
	}
	for range programs {
		errs = errors.Join(errs, <-g)
	}
	return errs
}

// compose runs docker compose on the chain's own project.
func (p *platform) compose(args ...string) (string, error) {
	cmd := exec.Command("docker", append([]string{"compose", "-f", filepath.Join(p.root, "compose.yaml")}, args...)...)
	cmd.Env = append(os.Environ(), "CHAIN_DIR="+p.dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("docker compose %s: %w: %s", args[0], err, bytes.TrimSpace(stderr.Bytes()))
	}
	return strings.TrimSpace(string(out)), nil
}

func (p *platform) startContainers(ctx context.Context) error {
	if err := os.WriteFile(p.path("state", "postgres-password"), []byte(p.secrets["PG_PASSWORD"]), 0o600); err != nil {
		return err
	}
	if err := p.accounts(""); err != nil {
		return err
	}
	// SeaweedFS reads it as a user of its own.
	s3 := strings.ReplaceAll(configs["s3.json"], "@S3_SECRET@", p.secrets["S3_SECRET"])
	if err := os.WriteFile(p.path("state", "s3.json"), []byte(s3), 0o644); err != nil {
		return err
	}
	if _, err := p.compose("up", "-d", "--wait", "--wait-timeout", "90"); err != nil {
		return err
	}
	// The server that runs the init script listens on no TCP port.
	if err := eventually(ctx, 60*time.Second, func() error {
		_, err := p.compose("exec", "-T", "postgres", "psql", "-h", "127.0.0.1", "-U", "luminyra", "-d", "murmur", "-tAc", "SELECT 1")
		return err
	}); err != nil {
		return err
	}
	_, err := p.sql("postgres", "CREATE DATABASE scribe") // the app's
	return err
}

// sql reads a database of the chain, to compare what the services keep.
func (p *platform) sql(db, query string) (string, error) {
	return p.compose("exec", "-T", "postgres", "psql", "-U", "luminyra", "-d", db, "-tAc", query)
}

// start runs a service, whose output goes to logs/<name>.log.
func (p *platform) start(name string, args []string, env ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	log, err := os.OpenFile(p.path("logs", name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	bin := name
	cmd := exec.Command(p.path("bin", bin), args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = p.dir, log, log
	// Nothing of the caller's environment reaches the services but this.
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + p.path("home"), "TMPDIR=" + os.TempDir(), "GOMEMLIMIT=256MiB"}, env...)
	if p.offset != 0 {
		cmd.Env = append(cmd.Env, "DYLD_INSERT_LIBRARIES="+p.path("bin", "clock.dylib"), fmt.Sprintf("CLOCK_OFFSET=%d", int64(p.offset.Seconds())))
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pr := &process{name: name, args: args, env: env, cmd: cmd, done: make(chan struct{})}
	go func() { cmd.Wait(); log.Close(); close(pr.done) }()
	p.procs[name] = pr
	return os.WriteFile(p.path("pids", name), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
}

// stop ends a service it started, with TERM, or KILL to crash it.
func (p *platform) stop(name string, sig syscall.Signal) error {
	p.mu.Lock()
	pr := p.procs[name]
	p.mu.Unlock()
	if pr == nil {
		return fmt.Errorf("%s does not run", name)
	}
	select {
	case <-pr.done:
	default:
		pr.cmd.Process.Signal(sig)
		select {
		case <-pr.done:
		case <-time.After(40 * time.Second):
			pr.cmd.Process.Kill()
			<-pr.done
			return fmt.Errorf("%s did not stop within 40 s", name)
		}
	}
	os.Remove(p.path("pids", name))
	return nil
}

// restart starts a stopped service as it was started, with env added.
func (p *platform) restart(ctx context.Context, name string, env ...string) error {
	p.mu.Lock()
	pr := p.procs[name]
	p.mu.Unlock()
	if err := p.start(name, pr.args, slices.Concat(pr.env, env)...); err != nil {
		return err
	}
	return p.ready(ctx, name)
}

var readyURLs = map[string]string{
	"ward":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portWardInt),
	"weir":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portWeirInt),
	"till":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portTillInt),
	"bell":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portBellInt),
	"mast":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portMastInt),
	"crate":       fmt.Sprintf("http://127.0.0.1:%d/readyz", portCrateInt),
	"murmur":      fmt.Sprintf("http://127.0.0.1:%d/readyz", portMurmurInt),
	"pier":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portPierInt),
	"lark":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portLarkInt),
	"atoll":       fmt.Sprintf("http://127.0.0.1:%d/readyz", portAtollInt),
	"quay":        fmt.Sprintf("http://127.0.0.1:%d/readyz", portQuayAdmin),
	"app":         fmt.Sprintf("http://127.0.0.1:%d/healthz", portApp),
	"stripe-fake": fmt.Sprintf("http://127.0.0.1:%d/", portStripe),
}

func (p *platform) ready(ctx context.Context, name string) error {
	p.mu.Lock()
	pr := p.procs[name]
	p.mu.Unlock()
	err := eventually(ctx, 60*time.Second, func() error {
		select {
		case <-pr.done:
			return stopNow{fmt.Errorf("%s exited", name)}
		default:
		}
		resp, err := http.Get(readyURLs[name])
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			return fmt.Errorf("%s: %s", name, resp.Status)
		}
		return nil
	})
	if err != nil {
		tail, _ := os.ReadFile(p.path("logs", name+".log"))
		return fmt.Errorf("%s is not ready: %w\n%s", name, err, tail[max(0, len(tail)-1500):])
	}
	return nil
}

// close stops everything it started and deletes the run's state but logs.
func (p *platform) close() {
	p.mu.Lock()
	names := make([]string, 0, len(p.procs))
	for n := range p.procs {
		names = append(names, n)
	}
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Go(func() { p.stop(n, syscall.SIGTERM) })
	}
	wg.Wait()
	if _, err := p.compose("down", "-v", "--timeout", "5"); err != nil {
		fmt.Fprintln(os.Stderr, "chain:", err)
	}
	for _, d := range []string{"config", "state", "home", "pids"} {
		os.RemoveAll(p.path(d))
	}
}

// clean removes what an interrupted run left: the processes in pids/, only
// while they still run a binary of this directory, and the containers.
func (p *platform) clean() {
	files, _ := os.ReadDir(p.path("pids"))
	for _, f := range files {
		b, _ := os.ReadFile(p.path("pids", f.Name()))
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 1 {
			continue
		}
		out, _ := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
		if !strings.HasPrefix(string(out), p.path("bin")+"/") {
			continue
		}
		fmt.Println("stopping", f.Name(), pid)
		syscall.Kill(pid, syscall.SIGTERM)
	}
	time.Sleep(time.Second)
	p.close()
}

// stopNow ends eventually at once.
type stopNow struct{ error }

// eventually calls f until it succeeds or d passes.
func eventually(ctx context.Context, d time.Duration, f func() error) error {
	deadline := time.Now().Add(d)
	for {
		err := f()
		if err == nil {
			return nil
		}
		if s, ok := err.(stopNow); ok {
			return s.error
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("after %s: %w", d, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}
