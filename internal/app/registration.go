package app

import (
	"context"
	"log/slog"
	"net"
	"os"

	"github.com/luminyra/disc"
	discconsul "github.com/luminyra/disc/consul"
	"github.com/luminyra/quay/internal/config"
)

// serviceName is what gateways register as in Consul. The control plane is
// quay-control.
const serviceName = "quay"

// registration keeps the gateway in Consul while it is ready. Consul only
// lists the gateway: no request waits for it, and a Consul that is away
// neither delays the start nor makes the shutdown fail.
type registration struct {
	*disc.Announcer
	logger *slog.Logger
}

// Shutdown leaves Consul. An entry that cannot be withdrawn fails its check
// and goes by itself, so that is worth a warning, not a failed exit.
func (r *registration) Shutdown(ctx context.Context) error {
	if err := r.Announcer.Shutdown(ctx); err != nil {
		r.logger.Warn("cannot leave Consul; the entry expires by itself", slog.Any("error", err))
	}
	return nil
}

// newRegistration returns nil when the gateway does not register. Gateways
// share a service name; their IDs, made of the host name, port and process,
// tell them apart, and so does the node name that the control plane lists
// them by.
func newRegistration(cfg *config.Config, w wiring, logger *slog.Logger) (*registration, error) {
	if !cfg.Registration.Enabled {
		return nil, nil
	}
	node := ""
	if w.control != nil {
		node = w.control.node
	} else {
		node, _ = os.Hostname() // the ID has it too, and reports the error
	}
	meta := map[string]string{disc.MetaProtocol: registeredProtocol(cfg), "node": node}
	if w.options.Version != "" {
		meta["version"] = w.options.Version
	}
	_, announcer, err := discconsul.Join(cfg.Registration, serviceName, meta, logger)
	if err != nil {
		return nil, err
	}
	return &registration{announcer, logger}, nil
}

// registeredProtocol is what the listener on the registered port speaks. A
// port of no listener belongs to something in front of quay, such as a
// published container port, and is taken for plain HTTP.
func registeredProtocol(cfg *config.Config) string {
	_, port, _ := net.SplitHostPort(cfg.Registration.Address)
	for _, l := range cfg.Listeners {
		_, p, _ := net.SplitHostPort(l.Address)
		switch {
		case p != port:
			continue
		case l.TCP != nil:
			return "tcp"
		case l.TLS != nil:
			return "https"
		}
		return "http"
	}
	return "http"
}
