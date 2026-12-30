package control

import (
	"context"
	"log/slog"
	"testing"
	"time"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
)

type fakeStore struct {
	Store
	active    int64
	epoch     int64
	revisions map[int64]domain.Revision
	draft     []domain.Item
	nodes     []domain.Node
	audit     []domain.Entry
	mirror    domain.Mirror
	seen      []string
	reported  []domain.Node
}

func (f *fakeStore) Active(context.Context) (int64, error) { return f.active, nil }
func (f *fakeStore) Position(context.Context) (release.Position, error) {
	return release.Position{Epoch: f.epoch, Revision: f.active}, nil
}
func (f *fakeStore) Draft(context.Context) ([]domain.Item, error) {
	return f.draft, nil
}
func (f *fakeStore) Item(_ context.Context, k domain.Kind, name string) (domain.Item, error) {
	for _, it := range f.draft {
		if it.Kind == k && it.Name == name {
			return it, nil
		}
	}
	return domain.Item{}, domain.AboutResource(domain.ErrResourceNotFound, k, name)
}
func (f *fakeStore) Revision(_ context.Context, n int64) (domain.Revision, error) {
	rev, ok := f.revisions[n]
	if !ok {
		return domain.Revision{}, domain.ErrRevisionNotFound
	}
	return rev, nil
}
func (f *fakeStore) Revisions(_ context.Context, _ int64, limit int) ([]domain.Revision, error) {
	var out []domain.Revision
	for n := f.active; n >= 1 && len(out) < limit; n-- {
		if rev, ok := f.revisions[n]; ok {
			rev.Document, rev.Resources = "", nil
			out = append(out, rev)
		}
	}
	return out, nil
}
func (f *fakeStore) Nodes(context.Context) ([]domain.Node, error) { return f.nodes, nil }
func (f *fakeStore) Audit(_ context.Context, _ domain.AuditFilter, _ int64, limit int) ([]domain.Entry, error) {
	if len(f.audit) > limit {
		return f.audit[:limit], nil
	}
	return f.audit, nil
}
func (f *fakeStore) Mirror(context.Context) (domain.Mirror, error) { return f.mirror, nil }
func (f *fakeStore) Seen(_ context.Context, name, _ string) error {
	f.seen = append(f.seen, name)
	return nil
}
func (f *fakeStore) Report(_ context.Context, n domain.Node) error {
	f.reported = append(f.reported, n)
	return nil
}

type noopChecker struct{}

func (noopChecker) Parse(data []byte) ([]domain.Resource, error) {
	return domain.ParseDocument(data, nil)
}
func (noopChecker) CheckSpec(k domain.Kind, name string, spec domain.Spec) error {
	_, err := domain.CheckResourceMeta(k, name, spec)
	return err
}
func (noopChecker) CheckDraft([]domain.Resource) domain.Problems { return nil }

func TestQueriesReadPaths(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	route := domain.Resource{Kind: domain.KindRoute, Name: "echo", Spec: domain.Spec{"name": "echo", "cluster": "echo"}}
	doc, err := domain.Render([]domain.Resource{route})
	if err != nil {
		t.Fatal(err)
	}
	cluster := domain.Resource{Kind: domain.KindCluster, Name: "echo", Spec: domain.Spec{"name": "echo"}}
	store := &fakeStore{
		active: 1,
		revisions: map[int64]domain.Revision{
			1: {Number: 1, Document: string(doc), Resources: []domain.Resource{route}, SHA256: domain.Digest(doc), Message: "init", Author: "pat"},
		},
		draft: []domain.Item{
			{Resource: cluster, Version: 1, UpdatedBy: "ed", UpdatedAt: now},
		},
		nodes: []domain.Node{
			{Name: "gw-1", Revision: 1, SeenAt: now},
			{Name: "gw-2", Revision: 0, RejectedRevision: 1, SeenAt: now},
		},
		audit:  []domain.Entry{{ID: 5, Action: "publish", Actor: "pat"}},
		mirror: domain.Mirror{Revision: 1},
	}

	q := NewQueries(store, noopChecker{}, QueryOptions{
		LongPoll:      30 * time.Second,
		ConsulEnabled: true,
		ConsulKey:     "quay/config.toml",
		Now:           func() time.Time { return now },
	})

	ov, err := q.Overview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if ov.Active == nil || ov.Active.Number != 1 || ov.Draft.Changes != 2 || ov.Nodes.States[domain.NodeCurrent] != 1 || ov.Nodes.States[domain.NodeFailing] != 1 || ov.Consul == nil || ov.Consul.Key != "quay/config.toml" {
		t.Fatalf("overview = %+v", ov)
	}

	list, err := q.ListResources(t.Context(), "")
	if err != nil || len(list) != 2 || list[0].Change != domain.Added || list[1].Change != domain.Removed {
		t.Fatalf("list = %+v, %v", list, err)
	}

	dv, err := q.Draft(t.Context())
	if err != nil || dv.Base != 1 || len(dv.Changes) != 2 || dv.Diff == "" {
		t.Fatalf("draft = %+v, %v", dv, err)
	}

	exported, err := q.ExportRevision(t.Context(), 1)
	if err != nil || string(exported) != string(doc) {
		t.Fatalf("export rev 1 = %q, %v", exported, err)
	}

	diff, err := q.RevisionDiff(t.Context(), 1, 0)
	if err != nil || len(diff.Changes) != 1 {
		t.Fatalf("revision diff = %+v, %v", diff, err)
	}

	revs, err := q.ListRevisions(t.Context(), 0, 1)
	if err != nil || len(revs.Items) != 1 || revs.Next == nil || *revs.Next != 1 {
		t.Fatalf("revisions = %+v, %v", revs, err)
	}

	auditPage, err := q.ListAudit(t.Context(), domain.AuditFilter{}, 0, 10)
	if err != nil || len(auditPage.Items) != 1 || auditPage.Next != nil {
		t.Fatalf("audit = %+v, %v", auditPage, err)
	}

	hub := NewHub(store, slog.New(slog.DiscardHandler))
	ns := NewNodeSync(store, hub, 30*time.Second)
	poll, err := ns.PollConfig(t.Context(), "gw-1", "10.0.0.1", 0, nil, 0)
	if err != nil || poll.Revision != 1 || poll.NotModified || poll.Document.Document != string(doc) {
		t.Fatalf("poll = %+v, %v", poll, err)
	}
	if err := ns.ReportNode(t.Context(), domain.Node{Name: "gw-1", Version: "v1\x00", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if len(store.reported) != 1 || store.reported[0].Version != "v1" {
		t.Fatalf("reported = %+v", store.reported)
	}
}
