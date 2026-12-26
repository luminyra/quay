package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/quay/internal/control/migrations"
	"github.com/luminyra/writ"
)

// Store keeps the control plane's data in PostgreSQL.
type Store struct {
	db  *cask.DB
	now func() time.Time
}

// NewStore returns a store on db.
func NewStore(db *cask.DB) *Store { return &Store{db: db, now: time.Now} }

// specJSON stores a spec as JSON, and reads whole numbers back as integers,
// which TOML tells apart from floats.
type specJSON struct{ V Spec }

func (j specJSON) Value() (driver.Value, error) { return json.Marshal(j.V) }

func (j *specJSON) Scan(src any) error {
	v, err := scanJSON(src)
	if err == nil {
		j.V, _ = v.(map[string]any)
	}
	return err
}

// resourcesJSON stores resources as JSON, like specJSON.
type resourcesJSON struct{ V []Resource }

func (j resourcesJSON) Value() (driver.Value, error) { return json.Marshal(j.V) }

func (j *resourcesJSON) Scan(src any) error {
	v, err := scanJSON(src)
	if err != nil {
		return err
	}
	list, _ := v.([]any)
	j.V = make([]Resource, 0, len(list))
	for _, item := range list {
		m, _ := item.(map[string]any)
		kind, _ := m["kind"].(string)
		name, _ := m["name"].(string)
		spec, _ := m["spec"].(map[string]any)
		j.V = append(j.V, Resource{Kind: Kind(kind), Name: name, Spec: spec})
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
	return FromJSON(v)
}

// Migrate creates or updates the schema.
func (s *Store) Migrate(ctx context.Context) error { return s.db.Migrate(ctx, migrations.FS) }

func (s *Store) stamp() time.Time { return s.now().UTC().Truncate(time.Microsecond) }

// Item is a resource of the draft.
type Item struct {
	Resource
	Version   int64     `json:"version"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

type itemRow struct {
	Kind      string    `db:"kind"`
	Name      string    `db:"name"`
	Spec      specJSON  `db:"spec"`
	Version   int64     `db:"version"`
	UpdatedBy string    `db:"updated_by"`
	UpdatedAt time.Time `db:"updated_at"`
}

func (r itemRow) item() Item {
	return Item{Kind: Kind(r.Kind), Name: r.Name, Spec: r.Spec.V, Version: r.Version, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt}
}

const itemColumns = "kind, name, spec, version, updated_by, updated_at"

// Draft returns every resource of the draft in document order.
func (s *Store) Draft(ctx context.Context) ([]Item, error) {
	rows, err := s.db.List[itemRow](ctx, "SELECT "+itemColumns+" FROM quay_resources")
	if err != nil {
		return nil, err
	}
	items := make([]Item, len(rows))
	for i, r := range rows {
		items[i] = r.item()
	}
	sortItems(items)
	return items, nil
}

func sortItems(items []Item) {
	slices.SortFunc(items, func(a, b Item) int { return compare(a.Resource, b.Resource) })
}

// Resources returns the resources of items.
func Resources(items []Item) []Resource {
	rs := make([]Resource, len(items))
	for i, it := range items {
		rs[i] = it.Resource
	}
	return rs
}

// Item returns one resource of the draft.
func (s *Store) Item(ctx context.Context, k Kind, name string) (Item, error) {
	r, err := s.db.Get[itemRow](ctx, "SELECT "+itemColumns+" FROM quay_resources WHERE kind = @kind AND name = @name",
		cask.Args{"kind": string(k), "name": name})
	if errors.Is(err, cask.ErrNotFound) {
		return Item{}, aboutResource(ErrResourceNotFound, k, name)
	}
	return r.item(), err
}

// saveResource writes r to the draft: it inserts r at version 1 when r is
// new, or replaces the stored resource if it still has r's version.
func (s *Store) saveResource(ctx context.Context, r *draftResource) (Item, error) {
	args := cask.Args{"kind": string(r.Kind), "name": r.Name, "spec": specJSON{r.Spec}, "version": r.Version(),
		"actor": r.actor, "now": s.stamp()}
	var res itemRow
	var err error
	if r.Version() == 0 {
		res, err = s.db.Get[itemRow](ctx, `INSERT INTO quay_resources (kind, name, spec, version, updated_by, updated_at)
			VALUES (@kind, @name, @spec, 1, @actor, @now) ON CONFLICT DO NOTHING RETURNING `+itemColumns, args)
		if errors.Is(err, cask.ErrNotFound) {
			return Item{}, aboutResource(ErrExists, r.Kind, r.Name)
		}
	} else {
		res, err = s.db.Get[itemRow](ctx, `UPDATE quay_resources SET spec = @spec, version = version + 1, updated_by = @actor, updated_at = @now
			WHERE kind = @kind AND name = @name AND version = @version RETURNING `+itemColumns, args)
		if errors.Is(err, cask.ErrNotFound) {
			return Item{}, s.stale(ctx, r)
		}
	}
	if err != nil {
		return Item{}, err
	}
	writ.Track(ctx, r)
	return res.item(), nil
}

// removeResource deletes r from the draft if it still has r's version.
func (s *Store) removeResource(ctx context.Context, r *draftResource) error {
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
func (s *Store) stale(ctx context.Context, r *draftResource) error {
	if _, err := s.Item(ctx, r.Kind, r.Name); err != nil {
		return err
	}
	return refusedAs{aboutResource(ErrStale, r.Kind, r.Name), writ.Conflict(string(r.Kind), r.Name, r.Version())}
}

// replaceDraft makes rs the whole draft, in the transaction of ctx. Others
// who write to the draft wait for its end, so that two who replace it at once
// do so one after the other; who reads it does not wait.
func (s *Store) replaceDraft(ctx context.Context, actor string, rs []Resource) error {
	if _, err := s.db.Exec(ctx, "LOCK TABLE quay_resources IN SHARE ROW EXCLUSIVE MODE"); err != nil {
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

func (r revisionRow) revision() Revision {
	out := Revision{Number: r.Number, Document: r.Document, Resources: r.Resources.V, SHA256: r.SHA256,
		Message: r.Message, Author: r.Author, CreatedAt: r.CreatedAt}
	if r.RestoredFrom != nil {
		out.RestoredFrom = *r.RestoredFrom
	}
	return out
}

const revisionColumns = "number, document, resources, sha256, message, author, restored_from, created_at"

// Active returns the number of the revision that gateways run, 0 before the
// first is published.
func (s *Store) Active(ctx context.Context) (int64, error) {
	r, err := s.db.Get[stateRow](ctx, "SELECT active FROM quay_state")
	if err != nil || r.Active == nil {
		return 0, err
	}
	return *r.Active, nil
}

type stateRow struct {
	Active *int64 `db:"active"`
}

// Revision returns a published revision.
func (s *Store) Revision(ctx context.Context, n int64) (Revision, error) {
	r, err := s.db.Get[revisionRow](ctx, "SELECT "+revisionColumns+" FROM quay_revisions WHERE number = @n", cask.Args{"n": n})
	if errors.Is(err, cask.ErrNotFound) {
		return Revision{}, ErrRevisionNotFound.with(fmt.Sprintf("revision %d: not found", n), "revision", strconv.FormatInt(n, 10))
	}
	return r.revision(), err
}

// Revisions returns up to limit revisions older than before, newest first,
// without their documents. Before 0 starts at the newest.
func (s *Store) Revisions(ctx context.Context, before int64, limit int) ([]Revision, error) {
	rows, err := s.db.List[revisionRow](ctx, `SELECT number, '' AS document, '[]'::jsonb AS resources, sha256, message, author, restored_from, created_at
		FROM quay_revisions WHERE @before = 0 OR number < @before ORDER BY number DESC LIMIT @limit`,
		cask.Args{"before": before, "limit": limit})
	if err != nil {
		return nil, err
	}
	out := make([]Revision, len(rows))
	for i, r := range rows {
		out[i] = r.revision()
		out[i].Resources = nil
	}
	return out, nil
}

// Digest is the SHA-256 of a document, in hex.
func Digest(document []byte) string {
	sum := sha256.Sum256(document)
	return hex.EncodeToString(sum[:])
}

// lockState locks the state row for the transaction and returns the active
// revision.
func (s *Store) lockState(ctx context.Context) (int64, error) {
	r, err := s.db.Get[stateRow](ctx, "SELECT active FROM quay_state FOR UPDATE")
	if err != nil || r.Active == nil {
		return 0, err
	}
	return *r.Active, nil
}

// insertRevision adds the next revision, of rs and document, and makes it
// the active one, in the transaction of ctx. restored is the revision a
// rollback restores, or 0.
func (s *Store) insertRevision(ctx context.Context, actor, message string, rs []Resource, document []byte, restored int64) (Revision, error) {
	type nextRow struct {
		N int64 `db:"n"`
	}
	r, err := s.db.Get[nextRow](ctx, "SELECT COALESCE(MAX(number), 0) + 1 AS n FROM quay_revisions")
	if err != nil {
		return Revision{}, err
	}
	next := r.N
	if rs == nil {
		rs = []Resource{}
	}
	var from *int64
	if restored != 0 {
		from = &restored
	}
	row, err := s.db.Get[revisionRow](ctx, `INSERT INTO quay_revisions (`+revisionColumns+`)
		VALUES (@number, @document, @resources, @sha256, @message, @author, @restored, @now) RETURNING `+revisionColumns,
		cask.Args{"number": next, "document": string(document), "resources": resourcesJSON{rs},
			"sha256": Digest(document), "message": message, "author": actor, "restored": from, "now": s.stamp()})
	if err != nil {
		return Revision{}, err
	}
	if _, err := s.db.Exec(ctx, "UPDATE quay_state SET active = @n", cask.Args{"n": next}); err != nil {
		return Revision{}, err
	}
	return row.revision(), nil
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
}

// Report records what a gateway says about itself.
func (s *Store) Report(ctx context.Context, n Node) error {
	_, err := s.db.Exec(ctx, `INSERT INTO quay_nodes (name, address, quay_version, revision, rejected_revision, error, started_at, seen_at)
		VALUES (@name, @address, @version, @revision, @rejected, @error, @started, @now)
		ON CONFLICT (name) DO UPDATE SET address = EXCLUDED.address, quay_version = EXCLUDED.quay_version,
			revision = EXCLUDED.revision, rejected_revision = EXCLUDED.rejected_revision, error = EXCLUDED.error,
			started_at = EXCLUDED.started_at, seen_at = EXCLUDED.seen_at`,
		cask.Args{"name": n.Name, "address": n.Address, "version": n.Version, "revision": n.Revision,
			"rejected": n.RejectedRevision, "error": n.Error, "started": n.StartedAt, "now": s.stamp()})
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
func (s *Store) Nodes(ctx context.Context) ([]Node, error) {
	rows, err := s.db.List[nodeRow](ctx, "SELECT name, address, quay_version, revision, rejected_revision, error, started_at, seen_at FROM quay_nodes ORDER BY name")
	if err != nil {
		return nil, err
	}
	out := make([]Node, len(rows))
	for i, r := range rows {
		out[i] = Node(r)
	}
	return out, nil
}

// forgetNode removes a gateway, which reappears if it reports again.
func (s *Store) forgetNode(ctx context.Context, name string) error {
	res, err := s.db.Exec(ctx, "DELETE FROM quay_nodes WHERE name = @name", cask.Args{"name": name})
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrGatewayNotFound.with("gateway "+name+": not found", "name", name)
	}
	return nil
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

func (s *Store) audit(ctx context.Context, e Entry) error {
	if e.Detail == nil {
		e.Detail = map[string]any{}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO quay_audit (at, actor, action, kind, name, revision, detail)
		VALUES (@at, @actor, @action, @kind, @name, @revision, @detail)`,
		cask.Args{"at": s.stamp(), "actor": e.Actor, "action": e.Action, "kind": string(e.Kind), "name": e.Name,
			"revision": e.Revision, "detail": cask.JSON[map[string]any]{V: e.Detail}})
	return err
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

// where is the condition of f and its arguments. It names only what f asks
// for, so that PostgreSQL finds the index that fits.
func (f AuditFilter) where(before int64) (string, cask.Args) {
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
func (s *Store) Audit(ctx context.Context, f AuditFilter, before int64, limit int) ([]Entry, error) {
	where, args := f.where(before)
	args["limit"] = limit
	rows, err := s.db.List[entryRow](ctx, `SELECT id, at, actor, action, kind, name, revision, detail FROM quay_audit
		WHERE `+where+` ORDER BY id DESC LIMIT @limit`, args)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, len(rows))
	for i, r := range rows {
		out[i] = Entry{ID: r.ID, At: r.At, Actor: r.Actor, Action: r.Action, Kind: Kind(r.Kind), Name: r.Name, Revision: r.Revision, Detail: r.Detail.V}
		if len(out[i].Detail) == 0 {
			out[i].Detail = nil
		}
	}
	return out, nil
}

// Mirror is how far the copy in Consul KV got.
type Mirror struct {
	Revision int64      `json:"revision"`
	Error    string     `json:"error,omitempty"`
	At       *time.Time `json:"at,omitempty"`
}

// Mirror returns the state of the Consul copy.
func (s *Store) Mirror(ctx context.Context) (Mirror, error) {
	type row struct {
		Revision int64      `db:"consul_revision"`
		Error    string     `db:"consul_error"`
		At       *time.Time `db:"consul_at"`
	}
	r, err := s.db.Get[row](ctx, "SELECT consul_revision, consul_error, consul_at FROM quay_state")
	return Mirror(r), err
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
