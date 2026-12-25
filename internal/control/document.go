// Package control is quay's control plane: it keeps the routes, clusters,
// client policies and authentication providers of a fleet of gateways in
// PostgreSQL, publishes them as numbered revisions, and hands each revision to
// the gateways that ask for it.
package control

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/codec/toml"
	"github.com/luminyra/conf"
	"github.com/luminyra/disc"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/veto"
)

// Kind is the kind of a resource.
type Kind string

// The kinds of resource, in the order a document lists them.
const (
	KindProvider     Kind = "provider"
	KindClientPolicy Kind = "client_policy"
	KindCluster      Kind = "cluster"
	KindRoute        Kind = "route"
)

// Kinds lists every kind in document order.
var Kinds = []Kind{KindProvider, KindClientPolicy, KindCluster, KindRoute}

// Valid reports whether k is a kind of resource.
func (k Kind) Valid() bool { return slices.Contains(Kinds, k) }

// list is the key of the document's array that holds resources of kind k.
func (k Kind) list() string {
	switch k {
	case KindProvider:
		return "auth.providers"
	case KindClientPolicy:
		return "client_policies"
	case KindCluster:
		return "clusters"
	}
	return "routes"
}

// Spec is one resource as the configuration file writes it: its keys are the
// file's keys and durations are strings such as "5s".
type Spec = map[string]any

// Resource is one provider, client policy, cluster or route.
type Resource struct {
	Kind Kind   `json:"kind"`
	Name string `json:"name"`
	Spec Spec   `json:"spec"`
}

// Problem is one reason a document or resource is rejected. Kind and Name
// say which resource it is about, when it is about one; Field is the key in
// the resource, or in the document otherwise.
type Problem struct {
	Kind    Kind   `json:"kind,omitempty"`
	Name    string `json:"name,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	var b strings.Builder
	if p.Kind != "" {
		fmt.Fprintf(&b, "%s %s: ", p.Kind, p.Name)
	}
	if p.Field != "" {
		b.WriteString(p.Field + " ")
	}
	b.WriteString(p.Message)
	return b.String()
}

// Problems is a list of problems as an error.
type Problems []Problem

func (ps Problems) Error() string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.String()
	}
	return strings.Join(parts, "; ")
}

// managed is the part of quay's configuration that the control plane holds.
type managed struct {
	Auth struct {
		Providers []any `toml:"providers"`
	} `toml:"auth"`
	ClientPolicies []any `toml:"client_policies"`
	Clusters       []any `toml:"clusters"`
	Routes         []any `toml:"routes"`
}

// Parse reads a document that holds [[auth.providers]], [[client_policies]],
// [[clusters]] and [[routes]] alone, as a gateway's configuration file writes
// them, and returns its resources, each checked as the file would be.
func Parse(data []byte) ([]Resource, error) {
	var m managed
	if err := toml.Unmarshal(data, &m); err != nil {
		return nil, Problems{{Message: "the document holds auth.providers, client_policies, clusters and routes alone: " + withoutValue(err)}}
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
		case KindCluster:
			items = m.Clusters
		}
		for i, item := range items {
			field := fmt.Sprintf("%s[%d]", k.list(), i)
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
			if err := CheckSpec(k, name, spec); err != nil {
				// The decoder repeats a value of the wrong type, which must
				// not be a secret written out.
				if found := secrets(Resource{Kind: k, Name: name, Spec: spec}); len(found) > 0 {
					problems = append(problems, found...)
					continue
				}
				problems = append(problems, asProblems(err, Problem{Field: field})...)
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

// tomlValue is a value that a TOML syntax error repeats, such as an unquoted
// string.
var tomlValue = regexp.MustCompile(`(invalid [a-z -]+|integer|float) (?:"(?:[^"\\]|\\.)*"|\S+ (out of range))`)

// withoutValue is a syntax error without the value it is about, which may be
// a secret; the error names the line.
func withoutValue(err error) string {
	return strings.TrimSpace(tomlValue.ReplaceAllString(err.Error(), "$1 $2"))
}

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)

// CheckSpec decodes spec strictly as a resource of kind k named name, the
// way the configuration file would be decoded.
func CheckSpec(k Kind, name string, spec Spec) error {
	if !k.Valid() {
		return Problems{{Message: fmt.Sprintf("unknown kind %q", k)}}
	}
	if !namePattern.MatchString(name) || len(name) > 128 {
		return Problems{{Kind: k, Name: name, Field: "name", Message: "must be lower-case letters, digits, '.', '_' and '-', at most 128"}}
	}
	if got, _ := spec["name"].(string); got != name {
		return Problems{{Kind: k, Name: name, Field: "name", Message: "must match the resource's name"}}
	}
	data, err := Render([]Resource{{Kind: k, Name: name, Spec: spec}})
	if err == nil {
		var c config.Config
		err = config.Decode(data, &c)
	}
	if err != nil {
		return Problems{{Kind: k, Name: name, Message: strings.TrimPrefix(err.Error(), "toml: ")}}
	}
	return nil
}

func asProblems(err error, at Problem) []Problem {
	ps, ok := errors.AsType[Problems](err)
	if !ok {
		return []Problem{{Field: at.Field, Message: err.Error()}}
	}
	out := slices.Clone(ps)
	for i := range out {
		if out[i].Kind == "" && at.Field != "" {
			out[i].Field = strings.TrimPrefix(at.Field+"."+out[i].Field, ".")
		}
	}
	return out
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

// Sort orders resources as documents list them: by kind, then by name.
func Sort(rs []Resource) { slices.SortFunc(rs, compare) }

func compare(a, b Resource) int {
	return cmp.Or(cmp.Compare(slices.Index(Kinds, a.Kind), slices.Index(Kinds, b.Kind)), strings.Compare(a.Name, b.Name))
}

// Validation describes what the gateways have beyond the document, so that
// the control plane checks a document as they would.
type Validation struct {
	// Discovery names the discovery entries of the gateways' files, which
	// clusters may name.
	Discovery []string `toml:"discovery"`
	// SharedStore says that the gateways have a shared_store, which shared
	// rate limits need.
	SharedStore bool `toml:"shared_store"`
	// SharedMaxWindow is its max_window; the default is 1h.
	SharedMaxWindow time.Duration `toml:"shared_max_window"`
}

var reference = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// placeholder stands for ${NAME} while the control plane validates: the
// base64 of 32 zero bytes, which is a valid identity or HMAC secret.
const placeholder = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// Validate checks a whole document as a gateway would, apart from the files
// it names, which only the gateways can read. Secrets must be ${NAME}
// references, which each gateway fills from its environment.
func Validate(rs []Resource, v Validation) Problems {
	var problems Problems
	for _, r := range rs {
		problems = append(problems, secrets(r)...)
	}
	rs = slices.Clone(rs)
	Sort(rs)
	data, err := Render(rs)
	if err != nil {
		return append(problems, Problem{Message: err.Error()})
	}
	c := config.Config{Listeners: []config.Listener{{Name: "control", Address: "127.0.0.1:0"}}, Admin: config.Admin{Disabled: true}}
	if len(v.Discovery) > 0 {
		c.Discovery = map[string]config.Discoverer{}
		for _, name := range v.Discovery {
			c.Discovery[name] = config.Discoverer{DNS: &config.DNS{DNSConfig: disc.DNSConfig{}}}
		}
	}
	if v.SharedStore {
		c.SharedStore = &config.SharedStore{NATS: &config.NATSStore{URL: "nats://control", MaxWindow: v.SharedMaxWindow}}
	}
	if len(data) > 0 {
		decode := conf.Expand(config.Decode, func(string) (string, bool) { return placeholder, true })
		if err := decode(data, &c); err != nil {
			return append(problems, Problem{Message: err.Error()})
		}
	}
	err = c.Validate()
	if err == nil {
		return problems
	}
	verr, ok := errors.AsType[*veto.Error](err)
	if !ok {
		return append(problems, Problem{Message: err.Error()})
	}
	for _, viol := range verr.Violations {
		problems = append(problems, locate(rs, viol))
	}
	if verr.Omitted > 0 {
		problems = append(problems, Problem{Message: fmt.Sprintf("%d more problems are not listed", verr.Omitted)})
	}
	return problems
}

var itemField = regexp.MustCompile(`^(auth\.providers|client_policies|clusters|routes)\[(\d+)\]\.?`)

// locate names the resource that a violation of the rendered document is
// about.
func locate(rs []Resource, v veto.Violation) Problem {
	p := Problem{Field: v.Field, Message: v.Message}
	m := itemField.FindStringSubmatch(v.Field)
	if m == nil {
		return p
	}
	i, _ := strconv.Atoi(m[2])
	for _, k := range Kinds {
		if k.list() != m[1] {
			continue
		}
		for _, r := range rs {
			if r.Kind != k {
				continue
			}
			if i == 0 {
				return Problem{Kind: k, Name: r.Name, Field: v.Field[len(m[0]):], Message: v.Message}
			}
			i--
		}
	}
	return p
}

// secrets reports secrets written into a provider instead of referred to,
// also those that are not even strings.
func secrets(r Resource) []Problem {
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

// Index returns the resources by kind and name.
func Index(rs []Resource) map[Kind]map[string]Resource {
	out := map[Kind]map[string]Resource{}
	for _, k := range Kinds {
		out[k] = map[string]Resource{}
	}
	for _, r := range rs {
		out[r.Kind][r.Name] = r
	}
	return out
}

// Change is how a resource of the draft differs from the published one.
type Change string

// The changes.
const (
	Added    Change = "added"
	Modified Change = "modified"
	Removed  Change = "removed"
)

// Changed is one resource that differs between two documents.
type Changed struct {
	Kind   Kind   `json:"kind"`
	Name   string `json:"name"`
	Change Change `json:"change"`
}

// Changes lists what differs from base to next, in document order.
func Changes(base, next []Resource) []Changed {
	from, to := Index(base), Index(next)
	var out []Changed
	for _, k := range Kinds {
		names := slices.Sorted(maps.Keys(from[k]))
		for n := range maps.Keys(to[k]) {
			if _, ok := from[k][n]; !ok {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		for _, n := range names {
			a, inBase := from[k][n]
			b, inNext := to[k][n]
			switch {
			case !inBase:
				out = append(out, Changed{k, n, Added})
			case !inNext:
				out = append(out, Changed{k, n, Removed})
			case !sameSpec(a.Spec, b.Spec):
				out = append(out, Changed{k, n, Modified})
			}
		}
	}
	return out
}

func sameSpec(a, b Spec) bool {
	x, errA := Render([]Resource{{Kind: KindRoute, Name: "", Spec: a}})
	y, errB := Render([]Resource{{Kind: KindRoute, Name: "", Spec: b}})
	return errA == nil && errB == nil && string(x) == string(y)
}
