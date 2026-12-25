package app

import (
	"testing"

	"github.com/luminyra/disc/consul"
	"github.com/luminyra/quay/internal/config"
)

func TestRegisteredProtocol(t *testing.T) {
	cfg := &config.Config{Listeners: []config.Listener{
		{Name: "plain", Address: ":8080"}, {Name: "secure", Address: ":8443", TLS: &config.TLS{}}, {Name: "raw", Address: ":7000", TCP: &config.TCP{}},
	}}
	for address, want := range map[string]string{"gw:8080": "http", "gw:8443": "https", "gw:7000": "tcp", "gw:31080": "http"} {
		cfg.Registration = consul.ServiceConfig{Address: address}
		if got := registeredProtocol(cfg); got != want {
			t.Errorf("%s: %q, want %q", address, got, want)
		}
	}
}
