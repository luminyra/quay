package config

import (
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// Site selects an HTTP action before the shared gateway's route lookup.
type Site struct {
	Host           string            `toml:"host"`
	Path           string            `toml:"path"`
	Action         string            `toml:"action"`
	Root           string            `toml:"root"`
	SPA            bool              `toml:"spa"`
	Headers        map[string]string `toml:"headers"`
	Target         string            `toml:"target"`
	Prefix         string            `toml:"prefix"`
	Strip          string            `toml:"strip"`
	Cookie         string            `toml:"cookie"`
	Origin         string            `toml:"origin"`
	PublicOrigin   string            `toml:"public_origin"`
	FormPath       string            `toml:"form_path"`
	EndpointPrefix string            `toml:"endpoint_prefix"`
}

func (s Site) validate(address string) error {
	for _, pattern := range []string{s.Path, s.FormPath} {
		if _, err := regexp.Compile(pattern); err != nil {
			return err
		}
	}
	switch s.Action {
	case "deny", "gateway":
	case "static":
		if !filepath.IsAbs(s.Root) {
			return errors.New("static root must be absolute")
		}
	case "redirect":
		if s.Target == "" {
			return errors.New("missing redirect target")
		}
	case "local_proxy":
		h, _, _ := net.SplitHostPort(address)
		dest, _, err := net.SplitHostPort(s.Target)
		if err != nil || !net.ParseIP(h).IsLoopback() || !net.ParseIP(dest).IsLoopback() {
			return errors.New("local proxy requires loopback listener and destination")
		}
		if s.Origin != "" || s.PublicOrigin != "" {
			for _, v := range []string{s.Origin, s.PublicOrigin} {
				u, err := url.Parse(v)
				if err != nil || u.Host == "" || u.Path != "" || (u.Scheme != "http" && u.Scheme != "https") {
					return errors.New("invalid proxy origin")
				}
			}
			if !strings.HasPrefix(s.EndpointPrefix, "/") || s.FormPath == "" {
				return errors.New("origin mapping requires endpoint prefix and form path")
			}
		}
	default:
		return errors.New("unknown site action")
	}
	return nil
}
