package quay

import "time"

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

// Resource is one provider, client policy, cluster, route or site set.
type Resource struct {
	Kind Kind           `json:"kind"`
	Name string         `json:"name"`
	Spec map[string]any `json:"spec"`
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
}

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
	Problems []Problem `json:"problems"`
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

// Role is what a caller may do. Each human role may do what the ones before
// it may; gateways may only fetch their configuration and report.
type Role string

// The roles.
const (
	RoleNode      Role = "node"
	RoleViewer    Role = "viewer"
	RoleEditor    Role = "editor"
	RolePublisher Role = "publisher"
)

// Caller is who sent a request.
type Caller struct {
	// Subject is the ward user's ID or the key's ID.
	Subject string `json:"subject"`
	// Name is what the audit log calls the caller: the ward user's name or
	// email, or key:<name>.
	Name string `json:"name"`
	Role Role   `json:"role"`
	// Via is "ward" or "key".
	Via string `json:"via"`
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

// Overview is the summary returned by GET /v1/overview.
type Overview struct {
	Active    *Revision       `json:"active"`
	Draft     DraftSummary    `json:"draft"`
	Resources map[string]int  `json:"resources"`
	Nodes     NodeSummary     `json:"nodes"`
	Consul    *ConsulOverview `json:"consul"`
}

// DraftSummary counts pending draft changes.
type DraftSummary struct {
	Changes int `json:"changes"`
}

// NodeSummary counts gateways by state.
type NodeSummary struct {
	Total  int               `json:"total"`
	States map[NodeState]int `json:"states"`
}

// ConsulOverview reports Consul KV mirror status.
type ConsulOverview struct {
	Key      string     `json:"key"`
	Revision int64      `json:"revision"`
	Error    string     `json:"error"`
	At       *time.Time `json:"at"`
}

// RevisionPage is a page of published revisions.
type RevisionPage struct {
	Items  []Revision `json:"items"`
	Active int64      `json:"active"`
	Next   *int64     `json:"next"`
}

// RevisionDiff is the difference between two published revisions.
type RevisionDiff struct {
	Revision int64     `json:"revision"`
	Against  int64     `json:"against"`
	Changes  []Changed `json:"changes"`
	Diff     string    `json:"diff"`
}

// NodeList lists all known gateways with their computed states.
type NodeList struct {
	Items  []NodeView `json:"items"`
	Active int64      `json:"active"`
}

// AuditPage is a page of audit log entries.
type AuditPage struct {
	Items []Entry `json:"items"`
	Next  *int64  `json:"next"`
}

// NodeReport is what a gateway reports about itself.
type NodeReport struct {
	Node             string     `json:"node"`
	Version          string     `json:"quay_version"`
	Revision         int64      `json:"revision"`
	RejectedRevision int64      `json:"rejected_revision"`
	Error            string     `json:"error"`
	StartedAt        *time.Time `json:"started_at"`
}
