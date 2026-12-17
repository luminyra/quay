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
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/quay/internal/control/migrations"
)

// The store's errors. Each is reported with the HTTP status in brackets.
var (
	// ErrNotFound: no such resource, revision or gateway [404].
	ErrNotFound = errors.New("not found")
	// ErrExists: a resource of that kind and name exists already [409].
	ErrExists = errors.New("exists already")
	// ErrStale: the resource changed since the caller read it [409].
	ErrStale = errors.New("changed since it was read; read it again")
	// ErrNoChanges: the draft is the published revision [409].
	ErrNoChanges = errors.New("the draft has no changes to publish")
	// ErrDraftChanged: the draft is not the one the caller reviewed [409].
	ErrDraftChanged = errors.New("the draft changed since it was reviewed; review it again")
	// ErrDirty: rolling back would discard changes to the draft [409].
	ErrDirty = errors.New("the draft has unpublished changes; publish or discard them first")
)

// Store keeps the control plane's data in PostgreSQL.
type Store struct {
	db  *cask.DB
	now func() time.Time
}

// NewStore returns a store on db.
func NewStore(db *cask.DB) *Store { return &Store{db: db, now: time.Now} }

// Migrate creates or updates the schema.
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
		return Item{}, fmt.Errorf("%s %s: %w", k, name, ErrNotFound)
	}
	return r.item(), err
}

// Put writes a resource of the draft. Version 0 creates it; another version
// replaces it if that is still its version.
func (s *Store) Put(ctx context.Context, actor string, r Resource, version int64) (Item, error) {
	var out Item
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		now := s.stamp()
		args := cask.Args{"kind": string(r.Kind), "name": r.Name, "spec": specJSON{r.Spec}, "version": version, "actor": actor, "now": now}
		var res itemRow
		var err error
		if version == 0 {
			res, err = s.db.Get[itemRow](ctx, `INSERT INTO quay_resources (kind, name, spec, version, updated_by, updated_at)
				VALUES (@kind, @name, @spec, 1, @actor, @now) ON CONFLICT DO NOTHING RETURNING `+itemColumns, args)
			if errors.Is(err, cask.ErrNotFound) {
				return fmt.Errorf("%s %s: %w", r.Kind, r.Name, ErrExists)
			}
		} else {
			res, err = s.db.Get[itemRow](ctx, `UPDATE quay_resources SET spec = @spec, version = version + 1, updated_by = @actor, updated_at = @now
				WHERE kind = @kind AND name = @name AND version = @version RETURNING `+itemColumns, args)
			if errors.Is(err, cask.ErrNotFound) {
				if _, err := s.Item(ctx, r.Kind, r.Name); err != nil {
					return err
				}
				return fmt.Errorf("%s %s: %w", r.Kind, r.Name, ErrStale)
			}
		}
		if err != nil {
			return err
		}
		out = res.item()
		action := "update"
		if version == 0 {
			action = "create"
		}
		return s.audit(ctx, Entry{Actor: actor, Action: action, Kind: r.Kind, Name: r.Name})
	})
	return out, err
}

// Delete removes a resource from the draft if version is still its version.
func (s *Store) Delete(ctx context.Context, actor string, k Kind, name string, version int64) error {
	return s.db.Tx(ctx, func(ctx context.Context) error {
		res, err := s.db.Exec(ctx, "DELETE FROM quay_resources WHERE kind = @kind AND name = @name AND version = @version",
			cask.Args{"kind": string(k), "name": name, "version": version})
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			if _, err := s.Item(ctx, k, name); err != nil {
				return err
			}
			return fmt.Errorf("%s %s: %w", k, name, ErrStale)
		}
		return s.audit(ctx, Entry{Actor: actor, Action: "delete", Kind: k, Name: name})
	})
}

// ReplaceDraft makes rs the whole draft, as an import or a discard does.
func (s *Store) ReplaceDraft(ctx context.Context, actor, action string, rs []Resource, detail map[string]any) error {
	return s.db.Tx(ctx, func(ctx context.Context) error {
		return s.replaceDraft(ctx, actor, action, rs, detail)
	})
}

func (s *Store) replaceDraft(ctx context.Context, actor, action string, rs []Resource, detail map[string]any) error {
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
	return s.audit(ctx, Entry{Actor: actor, Action: action, Detail: detail})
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
		return Revision{}, fmt.Errorf("revision %d: %w", n, ErrNotFound)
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

// Publish makes the draft a new revision and the one gateways run. reviewed,
// when set, is the digest of the draft document the publisher reviewed.
// check validates the draft; its problems reject it.
func (s *Store) Publish(ctx context.Context, actor, message, reviewed string, check func([]Resource) Problems) (Revision, error) {
	var out Revision
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		active, err := s.lockState(ctx)
		if err != nil {
			return err
		}
		items, err := s.Draft(ctx)
		if err != nil {
			return err
		}
		rs := Resources(items)
		document, err := Render(rs)
		if err != nil {
			return err
		}
		if reviewed != "" && reviewed != Digest(document) {
			return ErrDraftChanged
		}
		if active != 0 {
			current, err := s.Revision(ctx, active)
			if err != nil {
				return err
			}
			if len(Changes(current.Resources, rs)) == 0 {
				return ErrNoChanges
			}
		}
		if problems := check(rs); len(problems) > 0 {
			return problems
		}
		out, err = s.insertRevision(ctx, actor, message, rs, document, 0)
		return err
	})
	return out, err
}

// Rollback publishes the content of revision n anew and makes the draft
// that content. Unless force is set, it refuses to discard a draft with
// unpublished changes.
func (s *Store) Rollback(ctx context.Context, actor string, n int64, message string, force bool) (Revision, error) {
	var out Revision
	err := s.db.Tx(ctx, func(ctx context.Context) error {
		active, err := s.lockState(ctx)
		if err != nil {
			return err
		}
		target, err := s.Revision(ctx, n)
		if err != nil {
			return err
		}
		if active == n {
			return fmt.Errorf("revision %d: %w", n, ErrNoChanges)
		}
		if !force {
			items, err := s.Draft(ctx)
			if err != nil {
				return err
			}
			var published []Resource
			if active != 0 {
				current, err := s.Revision(ctx, active)
				if err != nil {
					return err
				}
				published = current.Resources
			}
			if len(Changes(published, Resources(items))) > 0 {
				return ErrDirty
			}
		}
		if message == "" {
			message = fmt.Sprintf("Roll back to revision %d", n)
		}
		out, err = s.insertRevision(ctx, actor, message, target.Resources, []byte(target.Document), n)
		if err != nil {
			return err
		}
		return s.replaceDraft(ctx, actor, "reset_draft", target.Resources, map[string]any{"revision": out.Number})
	})
	return out, err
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
	action, detail := "publish", map[string]any{"message": message}
	if restored != 0 {
		action, detail["restored_from"] = "rollback", restored
	}
	if err := s.audit(ctx, Entry{Actor: actor, Action: action, Revision: next, Detail: detail}); err != nil {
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

// ForgetNode removes a gateway, which reappears if it reports again.
func (s *Store) ForgetNode(ctx context.Context, actor, name string) error {
	return s.db.Tx(ctx, func(ctx context.Context) error {
		res, err := s.db.Exec(ctx, "DELETE FROM quay_nodes WHERE name = @name", cask.Args{"name": name})
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("gateway %s: %w", name, ErrNotFound)
		}
		return s.audit(ctx, Entry{Actor: actor, Action: "forget_node", Name: name})
	})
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

// Audit returns up to limit entries older than before, newest first. Before
// 0 starts at the newest.
func (s *Store) Audit(ctx context.Context, before int64, limit int) ([]Entry, error) {
	rows, err := s.db.List[entryRow](ctx, `SELECT id, at, actor, action, kind, name, revision, detail FROM quay_audit
		WHERE @before = 0 OR id < @before ORDER BY id DESC LIMIT @limit`, cask.Args{"before": before, "limit": limit})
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
