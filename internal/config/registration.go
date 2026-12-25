package config

import (
	"cmp"
	"net"
	"strconv"
	"time"

	"github.com/luminyra/disc"
	"github.com/luminyra/disc/consul"
	"github.com/luminyra/veto"
)

// Registration lists this gateway in Consul. Its keys are those of
// consul.ServiceConfig. Nothing in it is checked unless Enabled, so a section
// that is turned off never stops the gateway.
type Registration struct {
	Enabled  bool           `toml:"enabled" env:"ENABLED"`
	Consul   RegistryAgent  `toml:"consul" env:"CONSUL"`
	Name     string         `toml:"name" env:"NAME"`
	Address  string         `toml:"address" env:"ADDRESS"`
	Zone     string         `toml:"zone" env:"ZONE"`
	Announce AnnounceLimits `toml:"announce" env:"ANNOUNCE"`
}

// RegistryAgent is consul.Config without its Validate method, which conf
// would call whether or not the registration is enabled.
type RegistryAgent consul.Config

// AnnounceLimits bounds each registration and withdrawal.
type AnnounceLimits struct {
	Timeout time.Duration `toml:"timeout" env:"TIMEOUT" default:"2s"`
}

// defaultAnnounceTimeout is ample for an agent beside the gateway, and keeps
// a shutdown well within the ten seconds that docker stop allows when the
// agent never answers.
const defaultAnnounceTimeout = 2 * time.Second

// announceTimeout is registration.announce.timeout, or less when
// lifecycle.withdraw_timeout leaves no room for a registration under way, the
// withdrawal after it and some slack.
func (c *Config) announceTimeout() time.Duration {
	t := cmp.Or(c.Registration.Announce.Timeout, defaultAnnounceTimeout)
	if w := c.Lifecycle.WithdrawTimeout; w > 0 {
		t = min(t, max(w/3, 1))
	}
	return t
}

// WithdrawTimeout is how long a shutdown waits for the gateway to leave
// Consul, while it still serves: lifecycle.withdraw_timeout when set, or else
// long enough for a registration still under way and the withdrawal after it
// to time out, so that a Consul that never answers is no failure.
func (c *Config) WithdrawTimeout() time.Duration {
	if !c.Registration.Enabled || c.Lifecycle.WithdrawTimeout != 0 {
		return c.Lifecycle.WithdrawTimeout
	}
	return 2*c.announceTimeout() + time.Second
}

// ServiceConfig is the registration as disc/consul takes it.
func (c *Config) ServiceConfig() consul.ServiceConfig {
	r := c.Registration
	return consul.ServiceConfig{
		Enabled: r.Enabled, Consul: consul.Config(r.Consul), Name: r.Name, Address: r.Address, Zone: r.Zone,
		Announce: disc.AnnouncerConfig{Timeout: c.announceTimeout()},
	}
}

// validateRegistration finds now what would otherwise stop the gateway once
// its listeners are open.
func (c *Config) validateRegistration(p *veto.Collector) {
	host, port, err := net.SplitHostPort(c.Registration.Address)
	ip := net.ParseIP(host)
	n, portErr := strconv.ParseUint(port, 10, 16)
	switch {
	case c.Registration.Address == "":
		p.Addf("registration.address", "is required: the host:port at which others reach this gateway")
	case err != nil || host == "" || portErr != nil || n == 0:
		p.Addf("registration.address", "must be host:port")
	case ip != nil && ip.IsUnspecified():
		p.Addf("registration.address", "must name a reachable host, not a wildcard")
	}
	p.Check("registration.consul", consul.Config(c.Registration.Consul).Validate())
	nonNegative(p, "registration.announce.timeout", c.Registration.Announce.Timeout)
	life := c.Lifecycle
	life.WithdrawTimeout = c.WithdrawTimeout()
	if c.Lifecycle.Validate() == nil && life.Validate() != nil {
		p.Addf("registration.announce.timeout", "leaves no time to shut down: twice it, a second and lifecycle.drain_delay must be less than lifecycle.shutdown_timeout")
	}
}
