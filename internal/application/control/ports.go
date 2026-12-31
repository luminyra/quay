// Package control implements quay control plane's CQS application layer:
// 8 writ.Command write handlers, pure read-only Queries, node synchronization,
// and outbound port interfaces.
package control

import (
	"context"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
	"github.com/luminyra/writ"
)

// Transactor runs a function inside a transaction carried in ctx.
type Transactor = writ.Transactor

// AuditSink writes domain events raised during a command in the same transaction.
type AuditSink = writ.Sink

// Store is the control plane's persistence outbound port. When called inside
// a command transaction (carried in ctx), operations join that transaction.
type Store interface {
	// Draft and resource reads
	Draft(ctx context.Context) ([]domain.Item, error)
	Item(ctx context.Context, k domain.Kind, name string) (domain.Item, error)

	// Revision reads
	Active(ctx context.Context) (int64, error)
	Position(ctx context.Context) (release.Position, error)
	Revision(ctx context.Context, n int64) (domain.Revision, error)
	Revisions(ctx context.Context, before int64, limit int) ([]domain.Revision, error)
	CredentialHistory(ctx context.Context, from, to int64) ([]domain.Revision, error)

	// Node, audit, and mirror reads
	Nodes(ctx context.Context) ([]domain.Node, error)
	Audit(ctx context.Context, f domain.AuditFilter, before int64, limit int) ([]domain.Entry, error)
	Mirror(ctx context.Context) (domain.Mirror, error)

	// Transactional command writes
	SaveResource(ctx context.Context, r *domain.DraftResource) (domain.Item, error)
	RemoveResource(ctx context.Context, r *domain.DraftResource) error
	// LockDraft holds the draft as it is until the transaction ends; it can still be read.
	LockDraft(ctx context.Context) error
	ReplaceDraft(ctx context.Context, actor string, rs []domain.Resource) error
	LockState(ctx context.Context) (int64, error)
	InsertRevision(ctx context.Context, actor, message string, rs []domain.Resource, document []byte, restored int64) (domain.Revision, error)
	ForgetNode(ctx context.Context, name string) error
	NewEpoch(ctx context.Context) (release.Position, error)

	// Gateway telemetry and mirror state writes
	Seen(ctx context.Context, name, address string) error
	Report(ctx context.Context, n domain.Node) error
	SetMirror(ctx context.Context, n int64, failure error) error
}

// Checker parses and validates gateway resources against the gateway
// configuration schema.
type Checker interface {
	Parse(data []byte) ([]domain.Resource, error)
	CheckSpec(k domain.Kind, name string, spec domain.Spec) error
	CheckDraft(rs []domain.Resource) domain.Problems
}

// Announcer notifies listeners (waiting gateways, mirror workers, logs) once a
// publication or rollback has committed.
type Announcer func(ctx context.Context, rev domain.Revision)

// KVStore reads and writes a mirrored configuration document in an external
// key-value store such as Consul KV.
type KVStore interface {
	Get(ctx context.Context) (string, error)
	Put(ctx context.Context, document string) error
}
