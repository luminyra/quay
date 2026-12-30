package control

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// Credential names a static key of a provider, without its secret or hash.
type Credential struct {
	Provider string `json:"provider"`
	Type     string `json:"type"` // api_key or hmac, as the provider's setting
	ID       string `json:"id"`
	Subject  string `json:"subject"`
	// ExpiresAt is set on a key that was not kept out, but keeps an expiry
	// that it was given since.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// expired is the expiry of a revoked API key that has to stay for its
// provider to have any.
var expired = time.Unix(0, 0).UTC()

// WithoutRevoked returns the resources of a revision to go back to without
// the static keys that were revoked since, and what it left out. history has
// that revision, the active one and all between, oldest first.
//
// A key is revoked when a publication took it out and none put it back. One
// that a rollback took out is not: that says nothing about the key. A key that
// the active revision has is as good as it is there: it keeps an earlier
// expiry. The problems are the providers that would have no keys left.
func WithoutRevoked(history []Revision) ([]Resource, []Credential, Problems) {
	target := history[0].Resources
	revoked := map[string]bool{}
	for i, rev := range history[1:] {
		if rev.RestoredFrom != 0 {
			continue
		}
		before, after := keysOf(history[i].Resources), keysOf(rev.Resources)
		for id := range before {
			if _, ok := after[id]; !ok {
				revoked[id] = true
			}
		}
		for id := range after {
			if _, ok := before[id]; !ok {
				delete(revoked, id)
			}
		}
	}
	active := keysOf(history[len(history)-1].Resources)

	var out []Resource
	var kept []Credential
	var problems Problems
	for _, r := range target {
		for _, kind := range keyTypes {
			keys := kind.list(r)
			var left, gone []any
			for _, k := range keys {
				key, _ := k.(map[string]any)
				c := Credential{Provider: r.Name, Type: kind.name, ID: text(key["id"]), Subject: text(key["subject"])}
				current, isActive := active[kind.identity(key)]
				switch {
				case isActive:
					if at := expiry(current); !at.IsZero() && (expiry(key).IsZero() || at.Before(expiry(key))) {
						key = withExpiry(key, at)
						c.ExpiresAt = &at
						kept = append(kept, c)
					}
					left = append(left, key)
				case revoked[kind.identity(key)]:
					gone = append(gone, withExpiry(key, expired))
					kept = append(kept, c)
				default:
					left = append(left, key)
				}
			}
			if len(keys) > 0 && len(left) == 0 {
				if kind.name != "api_key" {
					problems = append(problems, Problem{Kind: r.Kind, Name: r.Name, Field: kind.name + ".keys",
						Message: "were all revoked since; import the revision into the draft, give the provider a key and publish that"})
					continue
				}
				left = gone
			}
			if len(keys) > 0 {
				r = kind.with(r, left)
			}
		}
		out = append(out, r)
	}
	return out, kept, problems
}

// keyType is a provider setting that lists static keys.
type keyType struct {
	name string
	// identity tells the secret of a key from all others, whatever the key
	// is called and whichever provider has it.
	identity func(key map[string]any) string
}

var keyTypes = []keyType{
	{"api_key", func(k map[string]any) string { return "api_key " + strings.ToLower(text(k["sha256"])) }},
	{"hmac", func(k map[string]any) string {
		return strings.Join([]string{"hmac", text(k["id"]), text(k["secret"]), text(k["secret_file"])}, " ")
	}},
}

// list returns the keys of a provider, nil if r is none or has none.
func (t keyType) list(r Resource) []any {
	if r.Kind != KindProvider {
		return nil
	}
	settings, _ := r.Spec[t.name].(map[string]any)
	keys, _ := settings["keys"].([]any)
	return keys
}

// with returns r with other keys, and leaves r's own as they are.
func (t keyType) with(r Resource, keys []any) Resource {
	r.Spec = maps.Clone(r.Spec)
	settings := maps.Clone(r.Spec[t.name].(map[string]any))
	settings["keys"] = slices.Clone(keys)
	r.Spec[t.name] = settings
	return r
}

func keysOf(rs []Resource) map[string]map[string]any {
	keys := map[string]map[string]any{}
	for _, r := range rs {
		for _, t := range keyTypes {
			for _, k := range t.list(r) {
				if key, ok := k.(map[string]any); ok {
					keys[t.identity(key)] = key
				}
			}
		}
	}
	return keys
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

// expiry reads expires_at as TOML and JSON have it; zero is no expiry.
func expiry(key map[string]any) time.Time {
	switch v := key["expires_at"].(type) {
	case time.Time:
		return v
	case string:
		at, _ := time.Parse(time.RFC3339Nano, v)
		return at
	}
	return time.Time{}
}

func withExpiry(key map[string]any, at time.Time) map[string]any {
	key = maps.Clone(key)
	key["expires_at"] = at.Format(time.RFC3339Nano)
	return key
}
