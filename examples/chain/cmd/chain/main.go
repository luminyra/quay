// Command chain runs the Luminyra platform on this machine, apart from
// everything else that runs here, with an example app in front, and checks
// the chain from signing in to being billed, told and switched.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	ward "github.com/luminyra/ward/sdk"
)

// result is one check, as results.json keeps it.
type result struct {
	Group    string  `json:"group"`
	Name     string  `json:"name"`
	OK       bool    `json:"ok"`
	Evidence string  `json:"evidence"`
	Seconds  float64 `json:"seconds"`
}

type suite struct {
	*platform
	ctx     context.Context
	only    map[string]bool
	group   string
	results []result

	a, b              *vendor
	robot             *robot
	app, secret       string // the ward app's ID and secret key
	li, ada, bob, ops *user  // li reads Chinese
	seq               int
	job               *ward.MachineTokens // a machine of the app's
	jobID             string
	paid              answer // ada's first payment
	old               string // an access token of ada's, and when it expires
	oldUntil          time.Time
	quietEnd          time.Time // when ada's quiet hours end, and the chat messages before
	heard             int
	optedOut          int   // the last request before li opted out of its mail
	version           int64 // the latest release at mast
}

// check runs one check and records what it proved.
func (s *suite) check(name string, f func() (string, error)) bool {
	start := time.Now()
	evidence, err := f()
	r := result{Group: s.group, Name: name, OK: err == nil, Evidence: evidence, Seconds: time.Since(start).Round(10 * time.Millisecond).Seconds()}
	mark := "ok  "
	if err != nil {
		mark = "FAIL"
		r.Evidence = strings.TrimSpace(evidence + " " + err.Error())
	}
	s.results = append(s.results, r)
	fmt.Printf("  %s %-46s %6.2fs  %s\n", mark, name, r.Seconds, r.Evidence)
	return err == nil
}

func (s *suite) run(group string, f func()) {
	if len(s.only) > 0 && !s.only[group] && group != "setup" {
		return
	}
	s.group = group
	fmt.Printf("\n%s\n", group)
	f()
}

func main() {
	root, _ := os.Getwd()
	p := &platform{root: root, dir: filepath.Join(root, ".run"), procs: map[string]*process{}}
	// Until the platform is this run's alone, it touches and removes nothing.
	if err := claim(lockFile()); err != nil {
		fmt.Fprintln(os.Stderr, "chain:", err)
		os.Exit(2)
	}
	if len(os.Args) > 1 && os.Args[1] == "clean" {
		if err := os.MkdirAll(p.path("state"), 0o700); err == nil {
			p.clean()
		}
		return
	}
	keep := flag.Bool("keep", false, "leave the platform running until Ctrl-C")
	only := flag.String("only", "", "groups to run, separated by commas")
	flag.Parse()
	if err := checkPorts(); err != nil {
		fmt.Fprintf(os.Stderr, "chain: %v; ./run.sh clean stops what an interrupted run left\n", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := &suite{platform: p, ctx: ctx, only: map[string]bool{}}
	for g := range strings.SplitSeq(*only, ",") {
		if g != "" {
			s.only[g] = true
		}
	}
	code := s.main(*keep)
	p.close()
	os.Exit(code)
}

func (s *suite) main(keep bool) int {
	for _, d := range []string{"config/templates", "state", "state/nats", "home", "pids", "logs"} {
		os.RemoveAll(s.path(d))
		if err := os.MkdirAll(s.path(d), 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "chain:", err)
			return 2
		}
	}
	start := time.Now()
	s.run("setup", s.setup)
	for _, r := range s.results {
		if !r.OK {
			return s.report(start)
		}
	}
	s.run("login", s.login)
	s.run("pay", s.pay)
	s.run("models", s.models)
	s.run("credit", s.credit)
	s.run("notify", s.notify)
	s.run("flags", s.flags)
	s.run("faults", s.faults)
	s.run("events", s.events)
	s.run("books", s.books)
	code := s.report(start)
	if keep {
		fmt.Println("running until Ctrl-C")
		<-s.ctx.Done()
	}
	return code
}

func (s *suite) report(start time.Time) int {
	failed := 0
	for _, r := range s.results {
		if !r.OK {
			failed++
		}
	}
	b, _ := json.MarshalIndent(s.results, "", "  ")
	os.WriteFile(s.path("results.json"), b, 0o644)
	fmt.Printf("\n%d checks, %d failed, %s\n", len(s.results), failed, time.Since(start).Round(time.Second))
	if failed > 0 {
		return 1
	}
	return 0
}
