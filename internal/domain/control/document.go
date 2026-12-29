package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/luminyra/codec/toml"
)

// Placeholder stands for ${NAME} while the control plane validates: the
// base64 of 32 zero bytes, which is a valid identity or HMAC secret.
const Placeholder = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// managed is the part of quay's configuration that the control plane holds.
type managed struct {
	Auth struct {
		Providers []any `toml:"providers"`
	} `toml:"auth"`
	ClientPolicies []any `toml:"client_policies"`
	Clusters       []any `toml:"clusters"`
	SiteSets       []any `toml:"site_sets"`
	Routes         []any `toml:"routes"`
}

// ParseDocument reads a TOML document that holds [[auth.providers]],
// [[client_policies]], [[clusters]], [[site_sets]] and [[routes]] alone, and validates each
// resource with checkSpec (when non-nil) or CheckResourceMeta.
func ParseDocument(data []byte, checkSpec func(Kind, string, Spec) error) ([]Resource, error) {
	if checkSpec == nil {
		checkSpec = func(k Kind, name string, spec Spec) error {
			_, err := CheckResourceMeta(k, name, spec)
			return err
		}
	}
	var m managed
	if err := toml.Unmarshal(data, &m); err != nil {
		return nil, Problems{{Message: "the document holds auth.providers, client_policies, clusters, routes and site_sets alone: " + err.Error()}}
	}
	var out []Resource
	var problems Problems
	seen := map[Kind]map[string]bool{}
	for _, k := range Kinds {
		seen[k] = map[string]bool{}
		items := m.Routes
		switch k {
		case KindProvider:
			items = m.Auth.Providers
		case KindClientPolicy:
			items = m.ClientPolicies
		case KindSiteSet:
			items = m.SiteSets
		case KindCluster:
			items = m.Clusters
		}
		for i, item := range items {
			field := fmt.Sprintf("%s[%d]", k.ListKey(), i)
			spec, ok := item.(map[string]any)
			if !ok {
				problems = append(problems, Problem{Field: field, Message: "must be a table"})
				continue
			}
			name, _ := spec["name"].(string)
			if seen[k][name] {
				problems = append(problems, Problem{Field: field + ".name", Message: "is used twice"})
				continue
			}
			seen[k][name] = true
			if err := checkSpec(k, name, spec); err != nil {
				// The decoder repeats a value of the wrong type, which must
				// not be a secret written out.
				if found := Secrets(Resource{Kind: k, Name: name, Spec: spec}); len(found) > 0 {
					problems = append(problems, found...)
					continue
				}
				problems = append(problems, AsProblems(err, Problem{Field: field})...)
				continue
			}
			out = append(out, Resource{Kind: k, Name: name, Spec: spec})
		}
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return out, nil
}

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)

// CheckResourceMeta checks the domain invariants of a resource's kind, name,
// and TOML renderability, returning the rendered TOML bytes on success.
func CheckResourceMeta(k Kind, name string, spec Spec) ([]byte, error) {
	if !k.Valid() {
		return nil, Problems{{Message: fmt.Sprintf("unknown kind %q", k)}}
	}
	if !namePattern.MatchString(name) || len(name) > 128 {
		return nil, Problems{{Kind: k, Name: name, Field: "name", Message: "must be lower-case letters, digits, '.', '_' and '-', at most 128"}}
	}
	if got, _ := spec["name"].(string); got != name {
		return nil, Problems{{Kind: k, Name: name, Field: "name", Message: "must match the resource's name"}}
	}
	data, err := Render([]Resource{{Kind: k, Name: name, Spec: spec}})
	if err != nil {
		return nil, Problems{{Kind: k, Name: name, Message: strings.TrimPrefix(err.Error(), "toml: ")}}
	}
	return data, nil
}

// FromJSON turns a spec decoded from JSON with UseNumber into one that
// renders as TOML: whole numbers become integers, the rest floats.
func FromJSON(v any) (any, error) {
	switch v := v.(type) {
	case map[string]any:
		for k, item := range v {
			n, err := FromJSON(item)
			if err != nil {
				return nil, err
			}
			v[k] = n
		}
	case []any:
		for i, item := range v {
			n, err := FromJSON(item)
			if err != nil {
				return nil, err
			}
			v[i] = n
		}
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, nil
		}
		f, err := v.Float64()
		if err != nil {
			return nil, fmt.Errorf("number %s does not fit", v)
		}
		return f, nil
	case nil:
		return nil, errors.New("null has no TOML form; leave the key out")
	}
	return v, nil
}

// Digest is the SHA-256 of a document, in hex.
func Digest(document []byte) string {
	sum := sha256.Sum256(document)
	return hex.EncodeToString(sum[:])
}

var reference = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// Secrets reports secrets written literally into a provider instead of
// referred to via ${NAME}, including values that are not strings.
func Secrets(r Resource) []Problem {
	if r.Kind != KindProvider {
		return nil
	}
	var out []Problem
	check := func(field string, v any) {
		if s, ok := v.(string); v != nil && (!ok || s != "" && !reference.MatchString(s)) {
			out = append(out, Problem{Kind: r.Kind, Name: r.Name, Field: field,
				Message: "is a secret: write a ${NAME} reference that each gateway fills from its environment, or use the _file setting"})
		}
	}
	if h, ok := r.Spec["hmac"].(map[string]any); ok {
		keys, _ := h["keys"].([]any)
		for i, k := range keys {
			if k, ok := k.(map[string]any); ok {
				check(fmt.Sprintf("hmac.keys[%d].secret", i), k["secret"])
			}
		}
	}
	if a, ok := r.Spec["api_key"].(map[string]any); ok {
		if s, ok := a["store"].(map[string]any); ok {
			check("api_key.store.token", s["token"])
		}
	}
	return out
}

var itemField = regexp.MustCompile(`^(auth\.providers|client_policies|clusters|routes|site_sets)\[(\d+)\]\.?`)

// Locate maps a validation violation path on a rendered document back to the
// resource it belongs to.
func Locate(rs []Resource, field, message string) Problem {
	p := Problem{Field: field, Message: message}
	m := itemField.FindStringSubmatch(field)
	if m == nil {
		return p
	}
	i, _ := strconv.Atoi(m[2])
	for _, k := range Kinds {
		if k.ListKey() != m[1] {
			continue
		}
		for _, r := range rs {
			if r.Kind != k {
				continue
			}
			if i == 0 {
				return Problem{Kind: k, Name: r.Name, Field: field[len(m[0]):], Message: message}
			}
			i--
		}
	}
	return p
}
