package control

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/disc/consul"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/seal"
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

// Ward signs people in to the console: they sign in at ward's login page as
// users of App, whose roles there grant access.
type Ward struct {
	Issuer string `toml:"issuer"`
	// App is the console's ward app: its client_id, and the audience of the
	// access tokens it gets.
	App string `toml:"app"`
	// ViewerRoles, EditorRoles and PublisherRoles are the roles in App that
	// make somebody a viewer, an editor or a publisher here; the strongest
	// counts. The default is quay.viewer and viewer, and so on; an empty list
	// gives nobody the role. Where other services share App, list only names
	// that are quay's own: their publishers would be quay's too.
	ViewerRoles    []string `toml:"viewer_roles"`
	EditorRoles    []string `toml:"editor_roles"`
	PublisherRoles []string `toml:"publisher_roles"`
	// JWKSURL fetches the keys elsewhere, such as at ward's address inside
	// the network; the default is <issuer>/.well-known/jwks.json.
	JWKSURL string          `toml:"jwks_url"`
	JWKS    seal.JWKSConfig `toml:"jwks"`
}

// roleList is the names in ward's app of a role here, and their setting.
type roleList struct {
	role  Role
	field string
	names []string
}

// roleLists are the names of each role that people have, the strongest first.
// The defaults are here since conf leaves the default tags of an optional
// section alone.
func (w Ward) roleLists() []roleList {
	lists := []roleList{
		{RolePublisher, "ward.publisher_roles", w.PublisherRoles},
		{RoleEditor, "ward.editor_roles", w.EditorRoles},
		{RoleViewer, "ward.viewer_roles", w.ViewerRoles},
	}
	for i, l := range lists {
		if l.names == nil {
			lists[i].names = []string{"quay." + string(l.role), string(l.role)}
		}
	}
	return lists
}

// Role is what a caller may do. Each role may do what the ones before it
// may.
type Role string

// The roles.
const (
	RoleNode      Role = "node"
	RoleViewer    Role = "viewer"
	RoleEditor    Role = "editor"
	RolePublisher Role = "publisher"
)

var people = []Role{RoleViewer, RoleEditor, RolePublisher}

// Allows reports whether r may do what need takes. Gateways may only fetch
// their configuration and report.
func (r Role) Allows(need Role) bool {
	if r == RoleNode || need == RoleNode {
		return r == need
	}
	return slices.Index(people, r) >= slices.Index(people, need)
}

// Key is an API key, made with quay apikey, for the command line, automation
// or a gateway.
type Key struct {
	ID     string `toml:"id"`
	SHA256 string `toml:"sha256"`
	// Name says whose key it is, in the audit log.
	Name string `toml:"name"`
	Role Role   `toml:"role"`
	// ExpiresAt, if set, ends the key.
	ExpiresAt time.Time `toml:"expires_at"`
}

// KeyPrefix is the prefix of the control plane's API keys.
const KeyPrefix = "qcp"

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
		for _, l := range w.roleLists() {
			some = some || len(l.names) > 0
			for i, name := range l.names {
				if name == "" || strings.TrimSpace(name) != name {
					add(fmt.Sprintf("%s[%d]", l.field, i), "must name a role, without space around it")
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
		}
		if k.Name == "" {
			add(f+".name", "is required")
		}
		if k.Role != RoleNode && !slices.Contains(people, k.Role) {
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
