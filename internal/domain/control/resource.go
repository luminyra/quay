package control

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/luminyra/quay/internal/release"
)

// Kind is the kind of a resource.
type Kind string

// The kinds of resource, in the order a document lists them.
const (
	KindProvider     Kind = "provider"
	KindClientPolicy Kind = "client_policy"
	KindCluster      Kind = "cluster"
	KindRoute        Kind = "route"
	KindSiteSet      Kind = "site_set"
)

// Kinds lists every kind in document order.
var Kinds = []Kind{KindProvider, KindClientPolicy, KindCluster, KindRoute, KindSiteSet}

// Valid reports whether k is a kind of resource.
func (k Kind) Valid() bool { return slices.Contains(Kinds, k) }

// ListKey is the key of the document's array that holds resources of kind k.
func (k Kind) ListKey() string {
	switch k {
	case KindProvider:
		return "auth.providers"
	case KindClientPolicy:
		return "client_policies"
	case KindSiteSet:
		return "site_sets"
	case KindCluster:
		return "clusters"
	}
	return "routes"
}

// Spec is one resource as the configuration file writes it: its keys are the
// file's keys and durations are strings such as "5s".
type Spec = map[string]any

// Resource is one provider, client policy, cluster, route or site set.
type Resource struct {
	Kind Kind   `json:"kind"`
	Name string `json:"name"`
	Spec Spec   `json:"spec"`
}

// Item is a resource of the draft.
type Item struct {
	Resource
	Version   int64     `json:"version"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Revision is a published document.
type Revision struct {
	Number       int64      `json:"number"`
	Document     string     `json:"document,omitempty"`
	Resources    []Resource `json:"resources,omitempty"`
	SHA256       string     `json:"sha256"`
	Message      string     `json:"message"`
	Author       string     `json:"author"`
	RestoredFrom int64      `json:"restored_from,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	// KeptOut are the credentials of RestoredFrom that were revoked since and
	// are not in this revision. Only the answer to the rollback has them.
	KeptOut []Credential `json:"kept_out,omitempty"`
	// Epoch is the history that Number counts in, set on a new revision.
	Epoch int64 `json:"-"`
}

// Summary returns a copy of r without its Document or Resources, or nil if r is nil.
func (r *Revision) Summary() *Revision {
	if r == nil {
		return nil
	}
	out := *r
	out.Document, out.Resources = "", nil
	return &out
}

// ResourcesOf returns rev's resources, or nil when rev is nil.
func ResourcesOf(rev *Revision) []Resource {
	if rev == nil {
		return nil
	}
	return rev.Resources
}

// Node is a gateway as it last reported.
type Node struct {
	Name             string     `json:"name"`
	Address          string     `json:"address"`
	Version          string     `json:"quay_version"`
	Revision         int64      `json:"revision"`
	RejectedRevision int64      `json:"rejected_revision,omitempty"`
	Error            string     `json:"error,omitempty"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	SeenAt           time.Time  `json:"seen_at"`
	// Epoch is the history that Revision counts in, 0 from a gateway that
	// does not say.
	Epoch int64 `json:"epoch,omitempty"`
}

// NodeState is how a gateway stands with the active revision.
type NodeState string

// The states of a gateway.
const (
	NodeCurrent NodeState = "current" // runs the active revision
	NodeBehind  NodeState = "behind"  // runs an older one, and has not rejected the active one
	NodeFailing NodeState = "failing" // rejected the active revision
	NodeOffline NodeState = "offline" // has not asked for a while
)

// NodeView pairs a gateway node with its computed state against the active revision.
type NodeView struct {
	Node
	State NodeState `json:"state"`
}

// ClassifyNode computes a gateway's state against the active revision and offline cutoff.
func ClassifyNode(n Node, active release.Position, offlineBefore time.Time) NodeState {
	switch {
	case n.SeenAt.Before(offlineBefore):
		return NodeOffline
	case n.Revision == active.Revision && (n.Epoch == 0 || n.Epoch == active.Epoch):
		return NodeCurrent
	case n.RejectedRevision == active.Revision && active.Revision != 0:
		return NodeFailing
	default:
		return NodeBehind
	}
}

var nodeNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidNodeName reports whether name is an acceptable gateway identifier.
func ValidNodeName(name string) bool { return nodeNamePattern.MatchString(name) }

// ClipText prepares s for storage in a bounded UTF-8 text column: removes NUL
// bytes and truncates to at most n bytes without splitting a rune.
func ClipText(s string, n int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
}

// ResourceView pairs a draft item with how it differs from the active revision.
type ResourceView struct {
	Item
	// Change says how the draft differs from the active revision; a removed
	// resource shows the published spec and has version 0.
	Change Change `json:"change,omitempty"`
}

// DraftView is the draft against the active revision.
type DraftView struct {
	// Base is the active revision, 0 before the first.
	Base int64 `json:"base"`
	// SHA256 is the digest of the draft's document, which publishing takes
	// to make sure that what is published is what was reviewed.
	SHA256   string    `json:"sha256"`
	Changes  []Changed `json:"changes"`
	Diff     string    `json:"diff"`
	Problems Problems  `json:"problems"`
}

// Entry is one line of the audit log.
type Entry struct {
	ID       int64          `json:"id"`
	At       time.Time      `json:"at"`
	Actor    string         `json:"actor"`
	Action   string         `json:"action"`
	Kind     Kind           `json:"kind,omitempty"`
	Name     string         `json:"name,omitempty"`
	Revision int64          `json:"revision,omitempty"`
	Detail   map[string]any `json:"detail,omitempty"`
}

// AuditFilter selects entries of the audit log; its zero value selects all.
type AuditFilter struct {
	Actor, Action string
	// Kind and Name are of what was changed. A gateway has a name alone.
	Kind Kind
	Name string
	// From is included, To is not; a zero time is no bound.
	From, To time.Time
}

// Mirror is how far the copy in Consul KV got.
type Mirror struct {
	Revision int64      `json:"revision"`
	Error    string     `json:"error,omitempty"`
	At       *time.Time `json:"at,omitempty"`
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

// Resources returns the resources of items.
func Resources(items []Item) []Resource {
	rs := make([]Resource, len(items))
	for i, it := range items {
		rs[i] = it.Resource
	}
	return rs
}

// Sort orders resources as documents list them: by kind, then by name.
func Sort(rs []Resource) { slices.SortFunc(rs, Compare) }

// SortItems orders draft items as documents list them: by kind, then by name.
func SortItems(items []Item) {
	slices.SortFunc(items, func(a, b Item) int { return Compare(a.Resource, b.Resource) })
}

// Compare orders two resources by kind in document order, then by name.
func Compare(a, b Resource) int {
	return cmp.Or(cmp.Compare(slices.Index(Kinds, a.Kind), slices.Index(Kinds, b.Kind)), strings.Compare(a.Name, b.Name))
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
