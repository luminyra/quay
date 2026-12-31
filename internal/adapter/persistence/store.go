// Package persistence implements quay control plane's PostgreSQL store and
// transactional audit sink on top of github.com/luminyra/cask.
package persistence

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/cask"
	appcontrol "github.com/luminyra/quay/internal/application/control"
	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
	"github.com/luminyra/writ"
)

var _ appcontrol.Store = (*Store)(nil)

// Store keeps the control plane's data in PostgreSQL.
type Store struct {
	db  *cask.DB
	now func() time.Time
}

// NewStore returns a store on db.
func NewStore(db *cask.DB) *Store { return &Store{db: db, now: time.Now} }

// DB returns the underlying cask.DB (used by lifecycle checks and tests).
func (s *Store) DB() *cask.DB { return s.db }

// Transactor returns the writ.Transactor backed by s's database.
func (s *Store) Transactor() writ.Transactor { return s.db }

// SetClock overrides the clock used for timestamps (used by tests).
func (s *Store) SetClock(now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	s.now = now
}

// specJSON stores a spec as JSON, and reads whole numbers back as integers,
// which TOML tells apart from floats.
type specJSON struct{ V domain.Spec }

func (j specJSON) Value() (driver.Value, error) { return json.Marshal(j.V) }

func (j *specJSON) Scan(src any) error {
	v, err := scanJSON(src)
	if err == nil {
		j.V, _ = v.(map[string]any)
	}
	return err
}

// resourcesJSON stores resources as JSON, like specJSON.
type resourcesJSON struct{ V []domain.Resource }

func (j resourcesJSON) Value() (driver.Value, error) { return json.Marshal(j.V) }

func (j *resourcesJSON) Scan(src any) error {
	v, err := scanJSON(src)
	if err != nil {
		return err
	}
	list, _ := v.([]any)
	j.V = make([]domain.Resource, 0, len(list))
	for _, item := range list {
		m, _ := item.(map[string]any)
		kind, _ := m["kind"].(string)
		name, _ := m["name"].(string)
		spec, _ := m["spec"].(map[string]any)
		j.V = append(j.V, domain.Resource{Kind: domain.Kind(kind), Name: name, Spec: spec})
	}
	return nil
}

func scanJSON(src any) (any, error) {
	var data []byte
	switch src := src.(type) {
	case []byte:
		data = src
	case string:
		data = []byte(src)
	default:
		return nil, fmt.Errorf("cannot read %T as JSON", src)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return domain.FromJSON(v)
}

func (s *Store) stamp() time.Time { return s.now().UTC().Truncate(time.Microsecond) }

type itemRow struct {
	Kind      string    `db:"kind"`
	Name      string    `db:"name"`
	Spec      specJSON  `db:"spec"`
	Version   int64     `db:"version"`
	UpdatedBy string    `db:"updated_by"`
	UpdatedAt time.Time `db:"updated_at"`
}

func (r itemRow) item() domain.Item {
	return domain.Item{
		Kind: domain.Kind(r.Kind), Name: r.Name, Spec: r.Spec.V,
		Version:   r.Version,
		UpdatedBy: r.UpdatedBy,
		UpdatedAt: r.UpdatedAt,
	}
}

const itemColumns = "kind, name, spec, version, updated_by, updated_at"

// Draft returns every resource of the draft in document order.
func (s *Store) Draft(ctx context.Context) ([]domain.Item, error) {
	rows, err := s.db.List[itemRow](ctx, "SELECT "+itemColumns+" FROM quay_resources")
	if err != nil {
		return nil, err
	}
	items := make([]domain.Item, len(rows))
	for i, r := range rows {
		items[i] = r.item()
	}
	domain.SortItems(items)
	return items, nil
}

// Item returns one resource of the draft.
func (s *Store) Item(ctx context.Context, k domain.Kind, name string) (domain.Item, error) {
	r, err := s.db.Get[itemRow](ctx, "SELECT "+itemColumns+" FROM quay_resources WHERE kind = @kind AND name = @name",
		cask.Args{"kind": string(k), "name": name})
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Item{}, domain.AboutResource(domain.ErrResourceNotFound, k, name)
	}
	return r.item(), err
}

// SaveResource writes r to the draft: it inserts r at version 1 when r is
// new, or replaces the stored resource if it still has r's version.
func (s *Store) SaveResource(ctx context.Context, r *domain.DraftResource) (domain.Item, error) {
	args := cask.Args{"kind": string(r.Kind), "name": r.Name, "spec": specJSON{r.Spec}, "version": r.Version(),
		"actor": r.Actor(), "now": s.stamp()}
	var res itemRow
	var err error
	if r.Version() == 0 {
		res, err = s.db.Get[itemRow](ctx, `INSERT INTO quay_resources (kind, name, spec, version, updated_by, updated_at)
			VALUES (@kind, @name, @spec, 1, @actor, @now) ON CONFLICT DO NOTHING RETURNING `+itemColumns, args)
		if errors.Is(err, cask.ErrNotFound) {
			return domain.Item{}, domain.AboutResource(domain.ErrExists, r.Kind, r.Name)
		}
	} else {
		res, err = s.db.Get[itemRow](ctx, `UPDATE quay_resources SET spec = @spec, version = version + 1, updated_by = @actor, updated_at = @now
			WHERE kind = @kind AND name = @name AND version = @version RETURNING `+itemColumns, args)
		if errors.Is(err, cask.ErrNotFound) {
			return domain.Item{}, s.stale(ctx, r)
		}
	}
	if err != nil {
		return domain.Item{}, err
	}
	writ.Track(ctx, r)
	return res.item(), nil
}

// RemoveResource deletes r from the draft if it still has r's version.
func (s *Store) RemoveResource(ctx context.Context, r *domain.DraftResource) error {
	res, err := s.db.Exec(ctx, "DELETE FROM quay_resources WHERE kind = @kind AND name = @name AND version = @version",
		cask.Args{"kind": string(r.Kind), "name": r.Name, "version": r.Version()})
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.stale(ctx, r)
	}
	writ.Track(ctx, r)
	return nil
}

// stale explains why r matched no row: it is gone, or it changed.
func (s *Store) stale(ctx context.Context, r *domain.DraftResource) error {
	if _, err := s.Item(ctx, r.Kind, r.Name); err != nil {
		return err
	}
	return domain.RefusedAs{
		Refusal: domain.AboutResource(domain.ErrStale, r.Kind, r.Name),
		Cause:   writ.Conflict(string(r.Kind), r.Name, r.Version()),
	}
}

// LockDraft has others who write to the draft wait for the end of the
// transaction of ctx; who reads it does not wait.
func (s *Store) LockDraft(ctx context.Context) error {
	_, err := s.db.Exec(ctx, "LOCK TABLE quay_resources IN SHARE ROW EXCLUSIVE MODE")
	return err
}

// ReplaceDraft makes rs the whole draft, in the transaction of ctx. It locks
// the draft, so that two who replace it at once do so one after the other.
func (s *Store) ReplaceDraft(ctx context.Context, actor string, rs []domain.Resource) error {
	if err := s.LockDraft(ctx); err != nil {
		return err
	}
	old, err := s.Draft(ctx)
	if err != nil {
		return err
	}
	versions := map[[2]string]int64{}
	for _, it := range old {
		versions[[2]string{string(it.Kind), it.Name}] = it.Version
	}
	if _, err := s.db.Exec(ctx, "DELETE FROM quay_resources"); err != nil {
		return err
	}
	now := s.stamp()
	for _, r := range rs {
		// Versions keep rising, so that an editor who read the old resource
		// cannot overwrite the new one.
		_, err := s.db.Exec(ctx, `INSERT INTO quay_resources (kind, name, spec, version, updated_by, updated_at)
			VALUES (@kind, @name, @spec, @version, @actor, @now)`,
			cask.Args{"kind": string(r.Kind), "name": r.Name, "spec": specJSON{r.Spec},
				"version": versions[[2]string{string(r.Kind), r.Name}] + 1, "actor": actor, "now": now})
		if err != nil {
			return err
		}
	}
	return nil
}

type revisionRow struct {
	Number       int64         `db:"number"`
	Document     string        `db:"document"`
	Resources    resourcesJSON `db:"resources"`
	SHA256       string        `db:"sha256"`
	Message      string        `db:"message"`
	Author       string        `db:"author"`
	RestoredFrom *int64        `db:"restored_from"`
	CreatedAt    time.Time     `db:"created_at"`
}

func (r revisionRow) revision() domain.Revision {
	out := domain.Revision{Number: r.Number, Document: r.Document, Resources: r.Resources.V, SHA256: r.SHA256,
		Message: r.Message, Author: r.Author, CreatedAt: r.CreatedAt}
	if r.RestoredFrom != nil {
		out.RestoredFrom = *r.RestoredFrom
	}
	return out
}

const revisionColumns = "number, document, resources, sha256, message, author, restored_from, created_at"

type stateRow struct {
	Active *int64 `db:"active"`
	Epoch  int64  `db:"epoch"`
}

func (r stateRow) position() release.Position {
	p := release.Position{Epoch: r.Epoch}
	if r.Active != nil {
		p.Revision = *r.Active
	}
	return p
}

// Active returns the number of the revision that gateways run, 0 before the
// first is published.
func (s *Store) Active(ctx context.Context) (int64, error) {
	p, err := s.Position(ctx)
	return p.Revision, err
}

// Position returns the revision that gateways run, as Active does, with the
// epoch that it counts in.
func (s *Store) Position(ctx context.Context) (release.Position, error) {
	r, err := s.db.Get[stateRow](ctx, "SELECT active, epoch FROM quay_state")
	return r.position(), err
}

// NewEpoch begins an epoch later than the one before, at the active revision.
func (s *Store) NewEpoch(ctx context.Context) (release.Position, error) {
	r, err := s.db.Get[stateRow](ctx, "UPDATE quay_state SET epoch = GREATEST(epoch + 1, @now) RETURNING active, epoch",
		cask.Args{"now": s.stamp().UnixMilli()})
	return r.position(), err
}

// Revision returns a published revision.
func (s *Store) Revision(ctx context.Context, n int64) (domain.Revision, error) {
	r, err := s.db.Get[revisionRow](ctx, "SELECT "+revisionColumns+" FROM quay_revisions WHERE number = @n", cask.Args{"n": n})
	if errors.Is(err, cask.ErrNotFound) {
		return domain.Revision{}, domain.ErrRevisionNotFound.With(fmt.Sprintf("revision %d: not found", n), "revision", strconv.FormatInt(n, 10))
	}
	return r.revision(), err
}

// Revisions returns up to limit revisions older than before, newest first,
// without their documents. Before 0 starts at the newest.
func (s *Store) Revisions(ctx context.Context, before int64, limit int) ([]domain.Revision, error) {
	rows, err := s.db.List[revisionRow](ctx, `SELECT number, '' AS document, '[]'::jsonb AS resources, sha256, message, author, restored_from, created_at
		FROM quay_revisions WHERE @before = 0 OR number < @before ORDER BY number DESC LIMIT @limit`,
		cask.Args{"before": before, "limit": limit})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Revision, len(rows))
	for i, r := range rows {
		out[i] = r.revision()
		out[i].Resources = nil
	}
	return out, nil
}

// CredentialHistory returns the revisions from from to to, oldest first, with
// their providers alone, which are what holds credentials.
func (s *Store) CredentialHistory(ctx context.Context, from, to int64) ([]domain.Revision, error) {
	rows, err := s.db.List[revisionRow](ctx, `SELECT number, '' AS document, jsonb_path_query_array(resources, '$[*] ? (@.kind == "provider")') AS resources,
			sha256, message, author, restored_from, created_at
		FROM quay_revisions WHERE number BETWEEN @from AND @to ORDER BY number`, cask.Args{"from": from, "to": to})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Revision, len(rows))
	for i, r := range rows {
		out[i] = r.revision()
	}
	return out, nil
}

// LockState locks the state row for the transaction and returns the active
// revision.
func (s *Store) LockState(ctx context.Context) (int64, error) {
	r, err := s.db.Get[stateRow](ctx, "SELECT active, epoch FROM quay_state FOR UPDATE")
	return r.position().Revision, err
}

// InsertRevision adds the next revision, of rs and document, and makes it
// the active one, in the transaction of ctx. restored is the revision a
// rollback restores, or 0.
func (s *Store) InsertRevision(ctx context.Context, actor, message string, rs []domain.Resource, document []byte, restored int64) (domain.Revision, error) {
	type nextRow struct {
		N int64 `db:"n"`
	}
	r, err := s.db.Get[nextRow](ctx, "SELECT COALESCE(MAX(number), 0) + 1 AS n FROM quay_revisions")
	if err != nil {
		return domain.Revision{}, err
	}
	next := r.N
	if rs == nil {
		rs = []domain.Resource{}
	}
	var from *int64
	if restored != 0 {
		from = &restored
	}
	row, err := s.db.Get[revisionRow](ctx, `INSERT INTO quay_revisions (`+revisionColumns+`)
		VALUES (@number, @document, @resources, @sha256, @message, @author, @restored, @now) RETURNING `+revisionColumns,
		cask.Args{"number": next, "document": string(document), "resources": resourcesJSON{rs},
			"sha256": domain.Digest(document), "message": message, "author": actor, "restored": from, "now": s.stamp()})
	if err != nil {
		return domain.Revision{}, err
	}
	state, err := s.db.Get[stateRow](ctx, "UPDATE quay_state SET active = @n RETURNING active, epoch", cask.Args{"n": next})
	if err != nil {
		return domain.Revision{}, err
	}
	rev := row.revision()
	rev.Epoch = state.Epoch
	return rev, nil
}

type nodeRow struct {
	Name             string     `db:"name"`
	Address          string     `db:"address"`
	Version          string     `db:"quay_version"`
	Revision         int64      `db:"revision"`
	RejectedRevision int64      `db:"rejected_revision"`
	Error            string     `db:"error"`
	StartedAt        *time.Time `db:"started_at"`
	SeenAt           time.Time  `db:"seen_at"`
	Epoch            int64      `db:"epoch"`
}

// Report records what a gateway says about itself.
func (s *Store) Report(ctx context.Context, n domain.Node) error {
	_, err := s.db.Exec(ctx, `INSERT INTO quay_nodes (name, address, quay_version, revision, rejected_revision, error, started_at, seen_at, epoch)
		VALUES (@name, @address, @version, @revision, @rejected, @error, @started, @now, @epoch)
		ON CONFLICT (name) DO UPDATE SET address = EXCLUDED.address, quay_version = EXCLUDED.quay_version,
			revision = EXCLUDED.revision, rejected_revision = EXCLUDED.rejected_revision, error = EXCLUDED.error,
			started_at = EXCLUDED.started_at, seen_at = EXCLUDED.seen_at, epoch = EXCLUDED.epoch`,
		cask.Args{"name": n.Name, "address": n.Address, "version": n.Version, "revision": n.Revision,
			"rejected": n.RejectedRevision, "error": n.Error, "started": n.StartedAt, "now": s.stamp(), "epoch": n.Epoch})
	return err
}

// Seen records that a gateway asked for its configuration.
func (s *Store) Seen(ctx context.Context, name, address string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO quay_nodes (name, address, seen_at) VALUES (@name, @address, @now)
		ON CONFLICT (name) DO UPDATE SET address = EXCLUDED.address, seen_at = EXCLUDED.seen_at`,
		cask.Args{"name": name, "address": address, "now": s.stamp()})
	return err
}

// Nodes returns every gateway by name.
func (s *Store) Nodes(ctx context.Context) ([]domain.Node, error) {
	rows, err := s.db.List[nodeRow](ctx, "SELECT name, address, quay_version, revision, rejected_revision, error, started_at, seen_at, epoch FROM quay_nodes ORDER BY name")
	if err != nil {
		return nil, err
	}
	out := make([]domain.Node, len(rows))
	for i, r := range rows {
		out[i] = domain.Node(r)
	}
	return out, nil
}

// ForgetNode removes a gateway, which reappears if it reports again.
func (s *Store) ForgetNode(ctx context.Context, name string) error {
	res, err := s.db.Exec(ctx, "DELETE FROM quay_nodes WHERE name = @name", cask.Args{"name": name})
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrGatewayNotFound.With("gateway "+name+": not found", "name", name)
	}
	return nil
}

type entryRow struct {
	ID       int64                     `db:"id"`
	At       time.Time                 `db:"at"`
	Actor    string                    `db:"actor"`
	Action   string                    `db:"action"`
	Kind     string                    `db:"kind"`
	Name     string                    `db:"name"`
	Revision int64                     `db:"revision"`
	Detail   cask.JSON[map[string]any] `db:"detail"`
}

// WriteAudit inserts a single audit entry.
func (s *Store) WriteAudit(ctx context.Context, e domain.Entry) error {
	if e.Detail == nil {
		e.Detail = map[string]any{}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO quay_audit (at, actor, action, kind, name, revision, detail)
		VALUES (@at, @actor, @action, @kind, @name, @revision, @detail)`,
		cask.Args{"at": s.stamp(), "actor": e.Actor, "action": e.Action, "kind": string(e.Kind), "name": e.Name,
			"revision": e.Revision, "detail": cask.JSON[map[string]any]{V: e.Detail}})
	return err
}

// AuditSink writes the audit entry of each Audited domain event a command
// raised, in the command's transaction.
func (s *Store) AuditSink(ctx context.Context, events []writ.Event) error {
	for _, e := range events {
		if a, ok := e.(*domain.Audited); ok {
			if err := s.WriteAudit(ctx, a.Entry); err != nil {
				return err
			}
		}
	}
	return nil
}

// AuditWhere builds the SQL WHERE clause and arguments for f and before.
// It names only what f asks for, so that PostgreSQL finds the index that fits.
func AuditWhere(f domain.AuditFilter, before int64) (string, cask.Args) {
	conds, args := []string{"TRUE"}, cask.Args{}
	add := func(cond, name string, v any) {
		conds = append(conds, cond)
		args[name] = v
	}
	if before != 0 {
		add("id < @before", "before", before)
	}
	if f.Actor != "" {
		add("actor = @actor", "actor", f.Actor)
	}
	if f.Action != "" {
		add("action = @action", "action", f.Action)
	}
	if f.Kind != "" {
		add("kind = @kind", "kind", string(f.Kind))
	}
	if f.Name != "" {
		add("name = @name", "name", f.Name)
	}
	if !f.From.IsZero() {
		add("at >= @from", "from", f.From.UTC())
	}
	if !f.To.IsZero() {
		add("at < @to", "to", f.To.UTC())
	}
	return strings.Join(conds, " AND "), args
}

// Audit returns up to limit of the entries that f selects and that are older
// than before, newest first. Before 0 starts at the newest.
func (s *Store) Audit(ctx context.Context, f domain.AuditFilter, before int64, limit int) ([]domain.Entry, error) {
	where, args := AuditWhere(f, before)
	args["limit"] = limit
	rows, err := s.db.List[entryRow](ctx, `SELECT id, at, actor, action, kind, name, revision, detail FROM quay_audit
		WHERE `+where+` ORDER BY id DESC LIMIT @limit`, args)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Entry, len(rows))
	for i, r := range rows {
		out[i] = domain.Entry{ID: r.ID, At: r.At, Actor: r.Actor, Action: r.Action, Kind: domain.Kind(r.Kind), Name: r.Name, Revision: r.Revision, Detail: r.Detail.V}
		if len(out[i].Detail) == 0 {
			out[i].Detail = nil
		}
	}
	return out, nil
}

// Mirror returns the state of the Consul copy.
func (s *Store) Mirror(ctx context.Context) (domain.Mirror, error) {
	type row struct {
		Revision int64      `db:"consul_revision"`
		Error    string     `db:"consul_error"`
		At       *time.Time `db:"consul_at"`
	}
	r, err := s.db.Get[row](ctx, "SELECT consul_revision, consul_error, consul_at FROM quay_state")
	return domain.Mirror(r), err
}

// SetMirror records an attempt to copy revision n to Consul KV.
func (s *Store) SetMirror(ctx context.Context, n int64, failure error) error {
	msg := ""
	if failure != nil {
		msg = failure.Error()
	}
	_, err := s.db.Exec(ctx, `UPDATE quay_state SET consul_revision = CASE WHEN @error = '' THEN @n ELSE consul_revision END,
		consul_error = @error, consul_at = @now`, cask.Args{"n": n, "error": msg, "now": s.stamp()})
	return err
}
