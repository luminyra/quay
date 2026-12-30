package control

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/disc/consul"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	domain "github.com/luminyra/quay/internal/domain/control"
	portcontrol "github.com/luminyra/quay/internal/port/control"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
)

// Config is the control plane's configuration file.
type Config struct {
	HTTP       HTTP                 `toml:"http" env:"HTTP"`
	Database   cask.PoolConfig      `toml:"database" env:"DATABASE"`
	Ward       *Ward                `toml:"ward"`
	Keys       []Key                `toml:"keys"`
	Validation Validation           `toml:"validation"`
	Consul     *Mirroring           `toml:"consul"`
	Discovery  consul.ServiceConfig `toml:"discovery" env:"DISCOVERY"`
	Log        sl.Config            `toml:"log" env:"LOG"`
	Telemetry  telemetry.Config     `toml:"telemetry" env:"TELEMETRY"`
	Lifecycle  srv.Config           `toml:"lifecycle" env:"LIFECYCLE"`
}

// HTTP is the address that serves the API, to the console, the command line
// and the gateways.
type HTTP struct {
	Address string `toml:"address" env:"ADDRESS" default:":9902"`
	// TLS serves HTTPS, and with client_ca_file asks gateways for
	// certificates. The files reload.
	TLS *config.TLS `toml:"tls"`
	// CORSOrigins are the origins of the web console, which is served from
	// elsewhere.
	CORSOrigins []string `toml:"cors_origins" env:"CORS_ORIGINS"`
	// LongPoll bounds how long a gateway's request for a new revision is
	// held; the default is 30s.
	LongPoll time.Duration `toml:"long_poll"`
}

// Re-exported configuration types from the domain and inbound port layers.
type (
	Ward       = portcontrol.Ward
	Key        = portcontrol.Key
	Validation = domain.Validation
	Role       = domain.Role
)

// Re-exported role constants and API key prefix.
const (
	RoleNode      = domain.RoleNode
	RoleViewer    = domain.RoleViewer
	RoleEditor    = domain.RoleEditor
	RolePublisher = domain.RolePublisher
	KeyPrefix     = portcontrol.KeyPrefix
)

// Mirroring also writes the published revision to a Consul KV entry, for
// gateways that read their configuration there.
type Mirroring struct {
	// Addr is the agent URL; the default is http://127.0.0.1:8500.
	Addr  string `toml:"addr"`
	Key   string `toml:"key"`
	Token string `toml:"token" secret:"true"`
	// Interval is how often the entry is checked and repaired; the default
	// is 30s.
	Interval time.Duration `toml:"interval"`
}

// demoKeys are the SHA-256 hashes of the keys in examples/control, which
// everybody can read.
var demoKeys = []string{
	"7e0f6edc1fe6a3c46602557f15a0391807b63963c4facdc38ebb6acddb958745",
	"2d98b8696259ed72b9dbfe577d55f1a43ffb1901bbad00c3fcbcb5e8dcdd29c0",
}

// loopback reports whether only this machine reaches a listener at address.
func loopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	ip, ipErr := netip.ParseAddr(host)
	return err == nil && (host == "localhost" || ipErr == nil && ip.Unmap().IsLoopback())
}

// Validate reports every problem at once.
func (c Config) Validate() error {
	var errs []error
	add := func(field, msg string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", field, fmt.Sprintf(msg, args...)))
	}
	if c.Database.URL == "" {
		add("database.url", "is required")
	}
	if c.Ward == nil && len(c.Keys) == 0 {
		add("keys", "without ward, at least one key is required, or nobody can sign in")
	}
	if w := c.Ward; w != nil {
		if w.Issuer == "" {
			add("ward.issuer", "is required")
		}
		if w.App == "" {
			add("ward.app", "is required")
		}
		some := false
		for _, l := range w.RoleLists() {
			some = some || len(l.Names) > 0
			for i, name := range l.Names {
				if name == "" || strings.TrimSpace(name) != name {
					add(fmt.Sprintf("%s[%d]", l.Field, i), "must name a role, without space around it")
				}
			}
		}
		if !some {
			add("ward.publisher_roles", "must name a role, or ward.viewer_roles or ward.editor_roles must, or nobody could sign in")
		}
	}
	ids := map[string]bool{}
	for i, k := range c.Keys {
		f := fmt.Sprintf("keys[%d]", i)
		if k.ID == "" || ids[k.ID] {
			add(f+".id", "is required and unique")
		}
		ids[k.ID] = true
		if b, err := hex.DecodeString(k.SHA256); err != nil || len(b) != sha256.Size {
			add(f+".sha256", "must be the hex of a SHA-256, as quay apikey prints it")
		} else if slices.Contains(demoKeys, strings.ToLower(k.SHA256)) && !loopback(c.HTTP.Address) {
			add(f+".sha256", "is that of a public key of examples/control, for a loopback http.address only; make your own with quay apikey")
		}
		if k.Name == "" {
			add(f+".name", "is required")
		}
		if !k.Role.Valid() {
			add(f+".role", "must be node, viewer, editor or publisher")
		}
	}
	if c.HTTP.LongPoll < 0 {
		add("http.long_poll", "must not be negative")
	}
	if c.Validation.SharedMaxWindow < 0 {
		add("validation.shared_max_window", "must not be negative")
	}
	if m := c.Consul; m != nil {
		if m.Key == "" {
			add("consul.key", "is required")
		}
		if m.Interval < 0 {
			add("consul.interval", "must not be negative")
		}
	}
	return errors.Join(errs...)
}
