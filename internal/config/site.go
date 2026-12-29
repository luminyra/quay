package config

import (
	"errors"
	"io/fs"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// Site selects an HTTP action before the shared gateway's route lookup.
type Site struct {
	Method         string `toml:"method"`
	Status         int    `toml:"status"`
	MaxBodyBytes   int64  `toml:"max_body_bytes"`
	AppendPath     bool   `toml:"append_path"`
	TrimSlash      bool   `toml:"trim_slash"`
	DropQuery      bool   `toml:"drop_query"`
	DirectoryIndex bool   `toml:"directory_index"`
	Fallback       string `toml:"fallback"`
	NotFound       string `toml:"not_found"`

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
	if s.MaxBodyBytes < 0 {
		return errors.New("negative site body limit")
	}
	if s.Status != 0 && s.Action != "deny" && s.Action != "redirect" {
		return errors.New("status requires deny or redirect")
	}
	switch s.Action {
	case "gateway":
	case "deny":
		if s.Status != 0 && (s.Status < 400 || s.Status > 599) {
			return errors.New("invalid deny status")
		}
	case "static":
		for _, name := range []string{s.Fallback, s.NotFound} {
			if name != "" && (!fs.ValidPath(name) || name == ".") {
				return errors.New("invalid static page")
			}
		}
		if !filepath.IsAbs(s.Root) {
			return errors.New("static root must be absolute")
		}
	case "redirect":
		switch s.Status {
		case 0, 301, 302, 303, 307, 308:
		default:
			return errors.New("invalid redirect status")
		}
		if s.TrimSlash && !s.AppendPath {
			return errors.New("trim_slash requires append_path")
		}
		if s.Target == "" && !s.AppendPath {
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

// SiteSet holds ordered rules for HTTP listeners that opt in by name.
type SiteSet struct {
	Name         string `toml:"name"`
	Sites        []Site `toml:"sites"`
	MaxBodyBytes int64  `toml:"max_body_bytes"`
}

// ResolveSites fails closed when a set is absent, including after rollback.
func (c *Config) ResolveSites(l Listener) Listener {
	if l.SiteSet == "" {
		return l
	}
	for _, s := range c.SiteSets {
		if s.Name == l.SiteSet {
			l.Sites, l.MaxBodyBytes = s.Sites, s.MaxBodyBytes
			return l
		}
	}
	l.Sites = []Site{{Action: "deny"}}
	return l
}
