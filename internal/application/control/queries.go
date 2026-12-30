package control

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
)

// QueryOptions configures read-side projections.
type QueryOptions struct {
	LongPoll      time.Duration
	ConsulEnabled bool
	ConsulKey     string
	Now           func() time.Time
}

// Queries serves the control plane's pure read paths (CQS read side).
// None of these methods mutate state or use writ.Query.
type Queries struct {
	store         Store
	checker       Checker
	longPoll      time.Duration
	consulEnabled bool
	consulKey     string
	now           func() time.Time
}

// NewQueries builds the read-side Queries on store and checker.
func NewQueries(store Store, checker Checker, opts QueryOptions) *Queries {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Queries{
		store:         store,
		checker:       checker,
		longPoll:      cmp.Or(opts.LongPoll, 30*time.Second),
		consulEnabled: opts.ConsulEnabled,
		consulKey:     opts.ConsulKey,
		now:           now,
	}
}

// Overview is the summary returned by GET /v1/overview.
type Overview struct {
	Active    *domain.Revision `json:"active"`
	Draft     DraftSummary     `json:"draft"`
	Resources map[string]int   `json:"resources"`
	Nodes     NodeSummary      `json:"nodes"`
	Consul    *ConsulOverview  `json:"consul"`
}

// DraftSummary counts pending draft changes.
type DraftSummary struct {
	Changes int `json:"changes"`
}

// NodeSummary counts gateways by state.
type NodeSummary struct {
	Total  int                      `json:"total"`
	States map[domain.NodeState]int `json:"states"`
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
	Items  []domain.Revision `json:"items"`
	Active int64             `json:"active"`
	Next   *int64            `json:"next"`
}

// RevisionDiff is the difference between two published revisions.
type RevisionDiff struct {
	Revision int64            `json:"revision"`
	Against  int64            `json:"against"`
	Changes  []domain.Changed `json:"changes"`
	Diff     string           `json:"diff"`
}

// NodeList lists all known gateways with their computed states.
type NodeList struct {
	Items  []domain.NodeView `json:"items"`
	Active int64             `json:"active"`
}

// AuditPage is a page of audit log entries.
type AuditPage struct {
	Items []domain.Entry `json:"items"`
	Next  *int64         `json:"next"`
}

// Published returns the active revision, or nil before the first publication.
func (q *Queries) Published(ctx context.Context) (*domain.Revision, error) {
	n, err := q.store.Active(ctx)
	if err != nil || n == 0 {
		return nil, err
	}
	rev, err := q.store.Revision(ctx, n)
	return &rev, err
}

// Overview returns the active revision summary, draft change count, resource
// counts, gateway states, and optional Consul mirror status.
func (q *Queries) Overview(ctx context.Context) (Overview, error) {
	rev, err := q.Published(ctx)
	if err != nil {
		return Overview{}, err
	}
	items, err := q.store.Draft(ctx)
	if err != nil {
		return Overview{}, err
	}
	active, err := q.store.Position(ctx)
	if err != nil {
		return Overview{}, err
	}
	nodes, err := q.nodeViews(ctx, active)
	if err != nil {
		return Overview{}, err
	}
	states := map[domain.NodeState]int{
		domain.NodeCurrent: 0,
		domain.NodeBehind:  0,
		domain.NodeFailing: 0,
		domain.NodeOffline: 0,
	}
	for _, n := range nodes {
		states[n.State]++
	}
	counts := map[domain.Kind]int{}
	for _, it := range items {
		counts[it.Kind]++
	}
	out := Overview{
		Active: rev.Summary(),
		Draft:  DraftSummary{Changes: len(domain.Changes(domain.ResourcesOf(rev), domain.Resources(items)))},
		Resources: map[string]int{
			"providers":       counts[domain.KindProvider],
			"client_policies": counts[domain.KindClientPolicy],
			"site_sets":       counts[domain.KindSiteSet],
			"clusters":        counts[domain.KindCluster],
			"routes":          counts[domain.KindRoute],
		},
		Nodes: NodeSummary{Total: len(nodes), States: states},
	}
	if q.consulEnabled {
		m, err := q.store.Mirror(ctx)
		if err != nil {
			return Overview{}, err
		}
		out.Consul = &ConsulOverview{Key: q.consulKey, Revision: m.Revision, Error: m.Error, At: m.At}
	}
	return out, nil
}

// ListResources returns draft resources merged with removed published
// resources, optionally filtered by kind, in document order.
func (q *Queries) ListResources(ctx context.Context, kind domain.Kind) ([]domain.ResourceView, error) {
	if kind != "" && !kind.Valid() {
		return nil, domain.InvalidParameter("kind", "must be provider, client_policy, cluster, route or site_set")
	}
	rev, err := q.Published(ctx)
	if err != nil {
		return nil, err
	}
	items, err := q.store.Draft(ctx)
	if err != nil {
		return nil, err
	}
	changes := map[[2]string]domain.Change{}
	for _, c := range domain.Changes(domain.ResourcesOf(rev), domain.Resources(items)) {
		changes[[2]string{string(c.Kind), c.Name}] = c.Change
	}
	out := []domain.ResourceView{}
	for _, it := range items {
		if kind == "" || it.Kind == kind {
			out = append(out, domain.ResourceView{Item: it, Change: changes[[2]string{string(it.Kind), it.Name}]})
		}
	}
	for _, p := range domain.ResourcesOf(rev) {
		if changes[[2]string{string(p.Kind), p.Name}] == domain.Removed && (kind == "" || p.Kind == kind) {
			out = append(out, domain.ResourceView{Resource: p, Change: domain.Removed})
		}
	}
	slices.SortFunc(out, func(a, b domain.ResourceView) int { return domain.Compare(a.Resource, b.Resource) })
	return out, nil
}

// GetResource returns one resource of the draft.
func (q *Queries) GetResource(ctx context.Context, k domain.Kind, name string) (domain.Item, error) {
	if !k.Valid() {
		return domain.Item{}, domain.ErrUnknownKind
	}
	return q.store.Item(ctx, k, name)
}

// Draft computes the draft's diff, digest, changes, and validation problems
// against the active revision.
func (q *Queries) Draft(ctx context.Context) (domain.DraftView, error) {
	rev, err := q.Published(ctx)
	if err != nil {
		return domain.DraftView{}, err
	}
	items, err := q.store.Draft(ctx)
	if err != nil {
		return domain.DraftView{}, err
	}
	rs := domain.Resources(items)
	document, err := domain.Render(rs)
	if err != nil {
		return domain.DraftView{}, err
	}
	var problems domain.Problems
	if q.checker != nil {
		problems = q.checker.CheckDraft(rs)
	}
	out := domain.DraftView{
		SHA256:   domain.Digest(document),
		Changes:  domain.Changes(domain.ResourcesOf(rev), rs),
		Problems: problems,
	}
	var base []byte
	from := "published (none)"
	if rev != nil {
		out.Base, base, from = rev.Number, []byte(rev.Document), fmt.Sprintf("revision %d", rev.Number)
	}
	out.Diff = domain.Diff(from, "draft", base, document)
	if out.Changes == nil {
		out.Changes = []domain.Changed{}
	}
	if out.Problems == nil {
		out.Problems = domain.Problems{}
	}
	return out, nil
}

// ExportDraft renders the current draft as TOML.
func (q *Queries) ExportDraft(ctx context.Context) ([]byte, error) {
	items, err := q.store.Draft(ctx)
	if err != nil {
		return nil, err
	}
	return domain.Render(domain.Resources(items))
}

// ExportRevision returns the TOML document of published revision n.
func (q *Queries) ExportRevision(ctx context.Context, n int64) ([]byte, error) {
	rev, err := q.store.Revision(ctx, n)
	if err != nil {
		return nil, err
	}
	return []byte(rev.Document), nil
}

// ListRevisions returns a page of revisions older than before, newest first.
func (q *Queries) ListRevisions(ctx context.Context, before int64, limit int) (RevisionPage, error) {
	revs, err := q.store.Revisions(ctx, before, limit)
	if err != nil {
		return RevisionPage{}, err
	}
	active, err := q.store.Active(ctx)
	if err != nil {
		return RevisionPage{}, err
	}
	out := RevisionPage{Items: revs, Active: active}
	if len(revs) == limit && limit > 0 {
		n := revs[len(revs)-1].Number
		out.Next = &n
	}
	return out, nil
}

// GetRevision returns a published revision by number.
func (q *Queries) GetRevision(ctx context.Context, n int64) (domain.Revision, error) {
	return q.store.Revision(ctx, n)
}

// RevisionDiff returns the changes and unified diff between against and n.
// When against == 0, it diffs against an empty base.
func (q *Queries) RevisionDiff(ctx context.Context, n, against int64) (RevisionDiff, error) {
	rev, err := q.store.Revision(ctx, n)
	if err != nil {
		return RevisionDiff{}, err
	}
	var base domain.Revision
	if against > 0 {
		if base, err = q.store.Revision(ctx, against); err != nil {
			return RevisionDiff{}, err
		}
	}
	changes := domain.Changes(base.Resources, rev.Resources)
	if changes == nil {
		changes = []domain.Changed{}
	}
	return RevisionDiff{
		Revision: n,
		Against:  against,
		Changes:  changes,
		Diff:     domain.Diff(fmt.Sprintf("revision %d", against), fmt.Sprintf("revision %d", n), []byte(base.Document), []byte(rev.Document)),
	}, nil
}

// ListNodes returns every known gateway with its state against the active revision.
func (q *Queries) ListNodes(ctx context.Context) (NodeList, error) {
	active, err := q.store.Position(ctx)
	if err != nil {
		return NodeList{}, err
	}
	nodes, err := q.nodeViews(ctx, active)
	if err != nil {
		return NodeList{}, err
	}
	return NodeList{Items: nodes, Active: active.Revision}, nil
}

func (q *Queries) nodeViews(ctx context.Context, active release.Position) ([]domain.NodeView, error) {
	nodes, err := q.store.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	offline := q.now().Add(-2*q.longPoll - 30*time.Second)
	out := make([]domain.NodeView, len(nodes))
	for i, n := range nodes {
		out[i] = domain.NodeView{Node: n, State: domain.ClassifyNode(n, active, offline)}
	}
	return out, nil
}

// ListAudit returns a filtered page of audit log entries, newest first.
func (q *Queries) ListAudit(ctx context.Context, f domain.AuditFilter, before int64, limit int) (AuditPage, error) {
	entries, err := q.store.Audit(ctx, f, before, limit)
	if err != nil {
		return AuditPage{}, err
	}
	out := AuditPage{Items: entries}
	if len(entries) == limit && limit > 0 {
		id := entries[len(entries)-1].ID
		out.Next = &id
	}
	return out, nil
}
