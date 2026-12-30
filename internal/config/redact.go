package config

import (
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/lane"
)

const masked = "***"

// Redacted returns c as TOML with its secrets masked: every setting tagged
// secret, API key hashes, credentials in addresses, and the values of header
// rules and conditions whose name looks like a credential's.
func (c *Config) Redacted() ([]byte, error) {
	data, err := toml.Marshal(c)
	if err != nil {
		return nil, err
	}
	var doc any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	// Unset sections read as null, which Decode refuses, and some types refuse
	// an empty string; leave both out, so that the result decodes again.
	return toml.Marshal(redact(reflect.TypeFor[Config](), "", prune(doc), false))
}

var (
	apiRecordType   = reflect.TypeFor[APIRecord]()
	headerRulesType = reflect.TypeFor[lane.HeaderRules]()
	headerMatchType = reflect.TypeFor[lane.HeaderMatch]()
)

// redact masks v, the value of a setting called key of type t, by the tags of
// t. What it does not know the type of is as secret as what holds it.
func redact(t reflect.Type, key string, v any, secret bool) any {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch v := v.(type) {
	case map[string]any:
		for k, item := range v {
			of, hide := reflect.Type(nil), secret
			switch {
			case t == nil:
			case t.Kind() == reflect.Map:
				of = t.Elem()
			case t.Kind() == reflect.Struct:
				if f, ok := fieldOf(t, k); ok {
					of, hide = f.Type, secret || f.Tag.Get("secret") == "true"
				}
			}
			switch t {
			case apiRecordType:
				hide = hide || k == "sha256"
			case headerMatchType:
				name, _ := v["name"].(string)
				hide = hide || k != "name" && sensitive(name)
			case headerRulesType:
				if rules, ok := item.(map[string]any); ok {
					for name := range rules {
						if sensitive(name) {
							rules[name] = masked
						}
					}
				}
			}
			v[k] = redact(of, k, item, hide)
		}
		return v
	case []any:
		var of reflect.Type
		if t != nil && t.Kind() == reflect.Slice {
			of = t.Elem()
		}
		for i := range v {
			v[i] = redact(of, key, v[i], secret)
		}
		return v
	case string:
		switch {
		case secret && key == "url":
			return maskServers(v)
		case secret:
			return masked
		}
		return maskAddress(v)
	}
	if secret && v != nil {
		return masked
	}
	return v
}

// maskServers masks a secret address, or several with commas between them, but
// for where they lead. Whatever is no plain address goes as a whole.
func maskServers(s string) string {
	servers := strings.Split(s, ",")
	for i, server := range servers {
		scheme, rest, ok := strings.Cut(strings.TrimSpace(server), "://")
		if !ok {
			return masked
		}
		user := ""
		if at := strings.LastIndexByte(rest, '@'); at >= 0 {
			user, rest = masked+"@", rest[at+1:]
		}
		u, err := url.Parse(scheme + "://" + rest)
		if err != nil || u.Host == "" {
			return masked
		}
		servers[i] = scheme + "://" + user + u.Host
	}
	return strings.Join(servers, ",")
}

// maskAddress masks the user and password of s if it is a URL that has them.
func maskAddress(s string) string {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok || !strings.Contains(rest, "@") {
		return s
	}
	u, err := url.Parse(s)
	switch {
	case err != nil:
		return masked
	case u.User == nil:
		return s
	}
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	return scheme + "://" + masked + rest[strings.LastIndexByte(authority, '@'):]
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
