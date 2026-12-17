// Command quay is an API gateway for gRPC and HTTP services.
//
//	quay -config quay.toml                 serve
//	quay check -config quay.toml           validate the configuration and exit
//	quay apikey -prefix quay               make an API key and its record
//	quay control -config control.toml      serve the control plane
//	quay ctl <command>                     drive a control plane
//	quay version                           print the version
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"

	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/control"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/seal"
	"github.com/luminyra/srv"
)

func main() {
	srv.Main(func(ctx context.Context) error { return run(ctx, os.Args[1:], os.Stdout) })
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "check":
		return check(args[1:], stdout)
	case "apikey":
		return apikey(args[1:], stdout)
	case "control":
		return control.Run(ctx, args[1:], control.Options{Version: version()})
	case "ctl":
		return control.CLI{Stdout: stdout, Stderr: os.Stderr, Stdin: os.Stdin}.Run(ctx, args[1:])
	case "version":
		_, err := fmt.Fprintln(stdout, version())
		return err
	}
	return app.Run(ctx, args, app.Options{Version: version()})
}

func check(args []string, stdout io.Writer) error {
	sources, err := app.Load(args, nil, version(), true)
	if err != nil {
		return srv.UsageError(err)
	}
	cfg, err := sources.Program.Load[config.Config](args)
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	if err == nil {
		err = gateway.Check(&cfg)
	}
	if err != nil {
		return srv.UsageError(err)
	}
	_, err = fmt.Fprintf(stdout, "configuration ok: %d listeners, %d clusters, %d routes\n",
		len(cfg.Listeners), len(cfg.Clusters), len(cfg.Routes))
	if err == nil && cfg.Control.Enabled() {
		if cfg.ControlRevision != 0 {
			_, err = fmt.Fprintf(stdout, "the routes are control plane revision %d, from the cache\n", cfg.ControlRevision)
		} else {
			_, err = fmt.Fprintln(stdout, "the routes come from the control plane, which check does not ask")
		}
	}
	return err
}

func apikey(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("quay apikey", flag.ContinueOnError)
	prefix := fs.String("prefix", "", "key prefix, as the provider's api_key.prefix; the default is quay, or qcp with -role")
	role := fs.String("role", "", "make a control plane key with this role: viewer, editor, publisher or node")
	name := fs.String("name", "CHANGE-ME", "with -role, whose key it is, as the audit log names it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *prefix == "" {
		*prefix = "quay"
		if *role != "" {
			*prefix = control.KeyPrefix
		}
	}
	if *role != "" && *prefix != control.KeyPrefix {
		return srv.UsageError(fmt.Errorf("control plane keys have the prefix %s", control.KeyPrefix))
	}
	key, record, err := seal.GenerateAPIKey(*prefix)
	if err != nil {
		return srv.UsageError(err)
	}
	sum := hex.EncodeToString(record.Hash[:])
	if *role == "" {
		_, err = fmt.Fprintf(stdout, "key (shown once): %s\nrecord, for api_key.keys:\n  { id = %q, sha256 = %q, subject = \"CHANGE-ME\" }\n",
			key, record.ID, sum)
		return err
	}
	if !slices.Contains([]string{"viewer", "editor", "publisher", "node"}, *role) {
		return srv.UsageError(errors.New("-role must be viewer, editor, publisher or node"))
	}
	_, err = fmt.Fprintf(stdout, "key (shown once): %s\nrecord, for the control plane's file:\n[[keys]]\nid = %q\nsha256 = %q\nname = %q\nrole = %q\n",
		key, record.ID, sum, *name, *role)
	return err
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "devel"
}
