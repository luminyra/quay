package config

import (
	"maps"
	"slices"
	"strings"

	"github.com/luminyra/codec/toml"
)

const masked = "***"

// Redacted returns c as TOML with its secrets masked: the identity secret,
// HMAC secrets, API key hashes, the Consul tokens of discovery and
// registration, and header rules that look like credentials.
func (c *Config) Redacted() ([]byte, error) {
	d := c.clone()
	if d.Admin.WriteToken != "" {
		d.Admin.WriteToken = masked
	}
	if d.Auth.Identity.Secret != "" {
		d.Auth.Identity.Secret = masked
	}
	if d.Registration.Consul.Token != "" {
		d.Registration.Consul.Token = masked
	}
	for i, p := range d.Auth.Providers {
		if p.HMAC != nil {
			h := *p.HMAC
			h.Keys = slices.Clone(h.Keys)
			for j := range h.Keys {
				if h.Keys[j].Secret != "" {
					h.Keys[j].Secret = masked
				}
			}
			d.Auth.Providers[i].HMAC = &h
		}
		if p.APIKey != nil {
			a := *p.APIKey
			a.Keys = slices.Clone(a.Keys)
			for j := range a.Keys {
				a.Keys[j].SHA256 = masked
			}
			if a.Store != nil && a.Store.Token != "" {
				st := *a.Store
				st.Token = masked
				a.Store = &st
			}
			d.Auth.Providers[i].APIKey = &a
		}
	}
	d.Discovery = maps.Clone(d.Discovery)
	for name, disco := range d.Discovery {
		if disco.Consul != nil && disco.Consul.Token != "" {
			cc := *disco.Consul
			cc.Token = masked
			disco.Consul = &cc
			d.Discovery[name] = disco
		}
	}
	for i := range d.Routes {
		r := &d.Routes[i]
		for _, rules := range []*map[string]string{
			&r.RequestHeaders.Set, &r.RequestHeaders.Add, &r.ResponseHeaders.Set, &r.ResponseHeaders.Add,
		} {
			*rules = maps.Clone(*rules)
			for k := range *rules {
				if sensitive(k) {
					(*rules)[k] = masked
				}
			}
		}
	}
	data, err := toml.Marshal(d)
	if err != nil {
		return nil, err
	}
	// Unset sections read as null, which Decode refuses, and some types refuse
	// an empty string; leave both out, so that the result decodes again.
	var doc any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return toml.Marshal(prune(doc))
}

func prune(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, item := range v {
			if item == nil || item == "" {
				delete(v, k)
				continue
			}
			v[k] = prune(item)
		}
	case []any:
		for i := range v {
			v[i] = prune(v[i])
		}
	}
	return v
}

func sensitive(header string) bool {
	h := strings.ToLower(header)
	return slices.ContainsFunc([]string{"auth", "token", "key", "secret", "cookie", "password"},
		func(part string) bool { return strings.Contains(h, part) })
}
