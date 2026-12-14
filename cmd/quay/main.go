// Command quay is an API gateway for gRPC and HTTP services.
//
//	quay -config quay.yaml        serve
//	quay check -config quay.yaml  validate the configuration and exit
//	quay apikey -prefix quay      make an API key and its record
//	quay version                  print the version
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

	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/config"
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
	case "version":
		_, err := fmt.Fprintln(stdout, version())
		return err
	}
	return app.Run(ctx, args, app.Options{Version: version()})
}

func check(args []string, stdout io.Writer) error {
	program, _ := app.Program(nil)
	cfg, err := program.Load[config.Config](args)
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
	return err
}

func apikey(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("quay apikey", flag.ContinueOnError)
	prefix := fs.String("prefix", "quay", "key prefix, as the provider's api_key.prefix")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key, record, err := seal.GenerateAPIKey(*prefix)
	if err != nil {
		return srv.UsageError(err)
	}
	_, err = fmt.Fprintf(stdout, "key (shown once): %s\nrecord:\n  - id: %q\n    sha256: %q\n    subject: CHANGE-ME\n",
		key, record.ID, hex.EncodeToString(record.Hash[:]))
	return err
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "devel"
}
