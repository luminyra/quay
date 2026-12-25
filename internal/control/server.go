package control

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/seal"
	"github.com/luminyra/trans"
)

// Server serves the control plane's API.
type Server struct {
	store    *Store
	cmd      Commands
	cfg      Config
	auth     *authenticator
	hub      *hub
	logger   *slog.Logger
	longPoll time.Duration
}

// NewServer returns the API of the control plane on store. ins, when set,
// traces and measures its commands.
func NewServer(cfg Config, store *Store, logger *slog.Logger, ins *telemetry.Instruments) (*Server, error) {
	a, err := newAuthenticator(cfg)
	if err != nil {
		return nil, err
	}
	s := &Server{store: store, cfg: cfg, auth: a, hub: newHub(store, logger), logger: logger,
		longPoll: cmp.Or(cfg.HTTP.LongPoll, 30*time.Second)}
	s.cmd = NewCommands(store, func(rs []Resource) Problems { return Validate(rs, cfg.Validation) }, s.announce, logger, ins)
	return s, nil
}

// announce tells waiting gateways, and the Consul mirror, about a revision
// that was just published.
func (s *Server) announce(ctx context.Context, rev Revision) {
	s.hub.set(rev.Number)
	if rev.RestoredFrom != 0 {
		s.logger.InfoContext(ctx, "rolled back", slog.Int64("revision", rev.Number), slog.Int64("restored_from", rev.RestoredFrom), slog.String("author", rev.Author))
		return
	}
	s.logger.InfoContext(ctx, "revision published", slog.Int64("revision", rev.Number), slog.String("author", rev.Author))
}

// Workers are what the server runs beside its handler: following the active
// revision, and copying it to Consul when configured.
func (s *Server) Workers() map[string]func(context.Context) error {
	w := map[string]func(context.Context) error{"revisions": s.hub.run}
	if s.cfg.Consul != nil {
		w["consul"] = newMirror(*s.cfg.Consul, s.store, s.hub, s.logger).run
	}
	return w
}

// maxBody bounds request bodies, documents included.
const maxBody = 1 << 20

// Handler returns the API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, need Role, h func(http.ResponseWriter, *http.Request) error) {
		mux.Handle(pattern, s.guard(need, h))
	}
	mux.HandleFunc("GET /v1/login", s.login)

	handle("GET /v1/me", RoleViewer, s.me)
	handle("GET /v1/overview", RoleViewer, s.overview)
	handle("GET /v1/resources", RoleViewer, s.listResources)
	handle("GET /v1/resources/{kind}/{name}", RoleViewer, s.getResource)
	handle("PUT /v1/resources/{kind}/{name}", RoleEditor, s.putResource)
	handle("DELETE /v1/resources/{kind}/{name}", RoleEditor, s.deleteResource)
	handle("GET /v1/draft", RoleViewer, s.draft)
	handle("POST /v1/draft/discard", RoleEditor, s.discard)
	handle("POST /v1/draft/import", RoleEditor, s.importDraft)
	handle("GET /v1/export", RoleViewer, s.export)
	handle("POST /v1/revisions", RolePublisher, s.publish)
	handle("GET /v1/revisions", RoleViewer, s.revisions)
	handle("GET /v1/revisions/{n}", RoleViewer, s.revision)
	handle("GET /v1/revisions/{n}/diff", RoleViewer, s.revisionDiff)
	handle("POST /v1/revisions/{n}/rollback", RolePublisher, s.rollback)
	handle("GET /v1/nodes", RoleViewer, s.nodes)
	handle("DELETE /v1/nodes/{name}", RolePublisher, s.forgetNode)
	handle("GET /v1/audit", RoleViewer, s.auditLog)

	handle("GET /v1/node/config", RoleNode, s.nodeConfig)
	handle("POST /v1/node/report", RoleNode, s.nodeReport)
	return s.cors(trans.Recover(s.logger)(routed(mux)))
}

// routed answers what mux has no pattern for as a problem too: 404, or 405
// with the methods that the path does take.
func routed(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		answer := discarded{header: http.Header{}}
		h.ServeHTTP(&answer, r)
		if answer.status != http.StatusMethodNotAllowed {
			fail(w, r, ErrEndpointNotFound)
			return
		}
		allow := answer.header.Get("Allow")
		w.Header().Set("Allow", allow)
		fail(w, r, ErrMethodNotAllowed.with("the endpoint takes "+allow+", not "+r.Method, "allow", allow))
	})
}

// discarded keeps the status and header of a response without its body.
type discarded struct {
	header http.Header
	status int
}

func (d *discarded) Header() http.Header         { return d.header }
func (d *discarded) WriteHeader(status int)      { d.status = status }
func (d *discarded) Write(p []byte) (int, error) { return len(p), nil }

// guard admits callers whose role allows need.
func (s *Server) guard(need Role, h func(http.ResponseWriter, *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := s.auth.authenticate(r)
		switch {
		case errors.Is(err, seal.ErrKeysUnavailable):
			s.logger.Warn("cannot fetch ward's keys", slog.Any("error", err))
			fail(w, r, ErrKeysUnavailable)
			return
		case errors.Is(err, ErrNoRole):
			fail(w, r, ErrNoRole)
			return
		case err != nil:
			w.Header().Set("WWW-Authenticate", "Bearer")
			fail(w, r, ErrUnauthenticated)
			return
		case !c.Role.Allows(need):
			fail(w, r, roleRequired(need, c.Role))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if err := h(w, r.WithContext(withCaller(r.Context(), c))); err != nil {
			s.failure(w, r, err)
		}
	})
}

// cors lets the console, served from its own origin, call the API.
func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && slices.Contains(s.cfg.HTTP.CORSOrigins, origin) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Add("Vary", "Origin")
			h.Set("Access-Control-Expose-Headers", "Quay-Revision")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// errInternal is what a caller sees of a failure: trans answers an error that
// says nothing about itself with 500 and the code INTERNAL.
var errInternal = errors.New("internal error")

// failure answers with err: a refusal says why, and anything else is logged
// here and answered as an internal error that says nothing about it.
func (s *Server) failure(w http.ResponseWriter, r *http.Request, err error) {
	if problems, ok := errors.AsType[Problems](err); ok {
		fail(w, r, problems)
		return
	}
	if e, ok := errors.AsType[*Error](err); ok {
		fail(w, r, e)
		return
	}
	if mbe, ok := errors.AsType[*http.MaxBytesError](err); ok {
		limit := strconv.FormatInt(mbe.Limit, 10)
		fail(w, r, ErrBodyTooLarge.with("the body is larger than "+limit+" bytes", "limit", limit))
		return
	}
	if r.Context().Err() != nil {
		return
	}
	s.logger.Error("request failed", slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("error", err))
	fail(w, r, errInternal)
}

func reply(w http.ResponseWriter, status int, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
	return nil
}

func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return err
		}
		return ErrInvalidBody.with(ErrInvalidBody.Message + ": " + decodeProblem(err))
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrInvalidBody.with(ErrInvalidBody.Message + ": more follows the value")
	}
	return nil
}

// decodeProblem says what is wrong with a body without repeating its values,
// one of which may be a secret.
func decodeProblem(err error) string {
	if e, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		if e.Field == "" {
			return "it is not an object"
		}
		return e.Field + " has the wrong type"
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return "unknown field " + name
	}
	return "it is not valid JSON"
}

func (s *Server) login(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{"ward": nil}
	if w8 := s.cfg.Ward; w8 != nil {
		out["ward"] = map[string]string{"issuer": w8.Issuer, "client_id": w8.App}
	}
	_ = reply(w, http.StatusOK, out)
}

// acting is the caller of r, as the input of a command.
func acting(r *http.Request) Acting { return Acting{By: callerOf(r.Context())} }

func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	return reply(w, http.StatusOK, callerOf(r.Context()))
}

// published returns the active revision, nil before the first.
func (s *Server) published(ctx context.Context) (*Revision, error) {
	n, err := s.store.Active(ctx)
	if err != nil || n == 0 {
		return nil, err
	}
	rev, err := s.store.Revision(ctx, n)
	return &rev, err
}

func resourcesOf(rev *Revision) []Resource {
	if rev == nil {
		return nil
	}
	return rev.Resources
}

func summary(rev *Revision) *Revision {
	if rev == nil {
		return nil
	}
	out := *rev
	out.Document, out.Resources = "", nil
	return &out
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

type nodeView struct {
	Node
	State NodeState `json:"state"`
}

func (s *Server) nodeViews(ctx context.Context, active int64) ([]nodeView, error) {
	nodes, err := s.store.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	offline := time.Now().Add(-2*s.longPoll - 30*time.Second)
	out := make([]nodeView, len(nodes))
	for i, n := range nodes {
		v := nodeView{Node: n}
		switch {
		case n.SeenAt.Before(offline):
			v.State = NodeOffline
		case n.Revision == active:
			v.State = NodeCurrent
		case n.RejectedRevision == active && active != 0:
			v.State = NodeFailing
		default:
			v.State = NodeBehind
		}
		out[i] = v
	}
	return out, nil
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	rev, err := s.published(ctx)
	if err != nil {
		return err
	}
	items, err := s.store.Draft(ctx)
	if err != nil {
		return err
	}
	var active int64
	if rev != nil {
		active = rev.Number
	}
	nodes, err := s.nodeViews(ctx, active)
	if err != nil {
		return err
	}
	states := map[NodeState]int{NodeCurrent: 0, NodeBehind: 0, NodeFailing: 0, NodeOffline: 0}
	for _, n := range nodes {
		states[n.State]++
	}
	counts := map[Kind]int{}
	for _, it := range items {
		counts[it.Kind]++
	}
	out := map[string]any{
		"active":    summary(rev),
		"draft":     map[string]any{"changes": len(Changes(resourcesOf(rev), Resources(items)))},
		"resources": map[string]int{"providers": counts[KindProvider], "client_policies": counts[KindClientPolicy], "clusters": counts[KindCluster], "routes": counts[KindRoute]},
		"nodes":     map[string]any{"total": len(nodes), "states": states},
		"consul":    nil,
	}
	if s.cfg.Consul != nil {
		m, err := s.store.Mirror(ctx)
		if err != nil {
			return err
		}
		out["consul"] = map[string]any{"key": s.cfg.Consul.Key, "revision": m.Revision, "error": m.Error, "at": m.At}
	}
	return reply(w, http.StatusOK, out)
}

type resourceView struct {
	Item
	// Change says how the draft differs from the active revision; a removed
	// resource shows the published spec and has version 0.
	Change Change `json:"change,omitempty"`
}

func (s *Server) listResources(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	kind := Kind(r.URL.Query().Get("kind"))
	if kind != "" && !kind.Valid() {
		return invalidParameter("kind", "must be provider, client_policy, cluster or route")
	}
	rev, err := s.published(ctx)
	if err != nil {
		return err
	}
	items, err := s.store.Draft(ctx)
	if err != nil {
		return err
	}
	changes := map[[2]string]Change{}
	for _, c := range Changes(resourcesOf(rev), Resources(items)) {
		changes[[2]string{string(c.Kind), c.Name}] = c.Change
	}
	out := []resourceView{}
	for _, it := range items {
		if kind == "" || it.Kind == kind {
			out = append(out, resourceView{Item: it, Change: changes[[2]string{string(it.Kind), it.Name}]})
		}
	}
	for _, p := range resourcesOf(rev) {
		if changes[[2]string{string(p.Kind), p.Name}] == Removed && (kind == "" || p.Kind == kind) {
			out = append(out, resourceView{Resource: p, Change: Removed})
		}
	}
	slices.SortFunc(out, func(a, b resourceView) int { return compare(a.Resource, b.Resource) })
	return reply(w, http.StatusOK, map[string]any{"items": out})
}

func pathKind(r *http.Request) (Kind, string, error) {
	k, name := Kind(r.PathValue("kind")), r.PathValue("name")
	if !k.Valid() {
		return "", "", ErrUnknownKind
	}
	return k, name, nil
}

func (s *Server) getResource(w http.ResponseWriter, r *http.Request) error {
	k, name, err := pathKind(r)
	if err != nil {
		return err
	}
	it, err := s.store.Item(r.Context(), k, name)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, it)
}

func (s *Server) putResource(w http.ResponseWriter, r *http.Request) error {
	k, name, err := pathKind(r)
	if err != nil {
		return err
	}
	var in struct {
		Spec    map[string]any `json:"spec"`
		Version int64          `json:"version"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Spec == nil {
		return ErrSpecRequired
	}
	spec, err := FromJSON(in.Spec)
	if err != nil {
		return Problems{{Kind: k, Name: name, Field: "spec", Message: err.Error()}}
	}
	it, err := s.cmd.PutResource.Handle(r.Context(), PutResource{Acting: acting(r),
		Resource: Resource{Kind: k, Name: name, Spec: spec.(map[string]any)}, Version: in.Version})
	if err != nil {
		return err
	}
	status := http.StatusOK
	if in.Version == 0 {
		status = http.StatusCreated
	}
	return reply(w, status, it)
}

func (s *Server) deleteResource(w http.ResponseWriter, r *http.Request) error {
	k, name, err := pathKind(r)
	if err != nil {
		return err
	}
	// A missing or malformed version is 0, which the command refuses.
	version, _ := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	if _, err := s.cmd.DeleteResource.Handle(r.Context(), DeleteResource{Acting: acting(r), Kind: k, Name: name, Version: version}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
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

func (s *Server) draftView(ctx context.Context) (DraftView, error) {
	rev, err := s.published(ctx)
	if err != nil {
		return DraftView{}, err
	}
	items, err := s.store.Draft(ctx)
	if err != nil {
		return DraftView{}, err
	}
	rs := Resources(items)
	document, err := Render(rs)
	if err != nil {
		return DraftView{}, err
	}
	out := DraftView{SHA256: Digest(document), Changes: Changes(resourcesOf(rev), rs), Problems: Validate(rs, s.cfg.Validation)}
	var base []byte
	from := "published (none)"
	if rev != nil {
		out.Base, base, from = rev.Number, []byte(rev.Document), fmt.Sprintf("revision %d", rev.Number)
	}
	out.Diff = Diff(from, "draft", base, document)
	if out.Changes == nil {
		out.Changes = []Changed{}
	}
	if out.Problems == nil {
		out.Problems = Problems{}
	}
	return out, nil
}

func (s *Server) draft(w http.ResponseWriter, r *http.Request) error {
	v, err := s.draftView(r.Context())
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, v)
}

func (s *Server) discard(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.cmd.DiscardDraft.Handle(r.Context(), DiscardDraft{Acting: acting(r)}); err != nil {
		return err
	}
	return s.draft(w, r)
}

func (s *Server) importDraft(w http.ResponseWriter, r *http.Request) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	rs, err := Parse(data)
	if err != nil {
		return err
	}
	if _, err := s.cmd.ImportDraft.Handle(r.Context(), ImportDraft{Acting: acting(r), Resources: rs}); err != nil {
		return err
	}
	return s.draft(w, r)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var document []byte
	if q := r.URL.Query().Get("revision"); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil {
			return invalidParameter("revision", "must be a number")
		}
		rev, err := s.store.Revision(ctx, n)
		if err != nil {
			return err
		}
		document = []byte(rev.Document)
		w.Header().Set("Quay-Revision", q)
	} else {
		items, err := s.store.Draft(ctx)
		if err != nil {
			return err
		}
		if document, err = Render(Resources(items)); err != nil {
			return err
		}
	}
	w.Header().Set("Content-Type", "application/toml")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(document)
	return nil
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct {
		Message string `json:"message"`
		SHA256  string `json:"draft_sha256"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	rev, err := s.cmd.Publish.Handle(ctx, Publish{Acting: acting(r), Message: in.Message, Reviewed: in.SHA256})
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, summary(&rev))
}

func pathRevision(r *http.Request) (int64, error) {
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 64)
	if err != nil || n <= 0 {
		return 0, ErrRevisionNotFound.with("no such revision", "revision", r.PathValue("n"))
	}
	return n, nil
}

func page(r *http.Request) (before int64, limit int, err error) {
	q := r.URL.Query()
	if v := q.Get("before"); v != "" {
		if before, err = strconv.ParseInt(v, 10, 64); err != nil {
			return 0, 0, invalidParameter("before", "must be a number")
		}
	}
	limit = 50
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 200 {
			return 0, 0, invalidParameter("limit", "must be between 1 and 200")
		}
	}
	return before, limit, nil
}

func (s *Server) revisions(w http.ResponseWriter, r *http.Request) error {
	before, limit, err := page(r)
	if err != nil {
		return err
	}
	revs, err := s.store.Revisions(r.Context(), before, limit)
	if err != nil {
		return err
	}
	active, err := s.store.Active(r.Context())
	if err != nil {
		return err
	}
	out := map[string]any{"items": revs, "active": active, "next": nil}
	if len(revs) == limit {
		out["next"] = revs[len(revs)-1].Number
	}
	return reply(w, http.StatusOK, out)
}

func (s *Server) revision(w http.ResponseWriter, r *http.Request) error {
	n, err := pathRevision(r)
	if err != nil {
		return err
	}
	rev, err := s.store.Revision(r.Context(), n)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, rev)
}

func (s *Server) revisionDiff(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	n, err := pathRevision(r)
	if err != nil {
		return err
	}
	against := n - 1
	if q := r.URL.Query().Get("against"); q != "" {
		if against, err = strconv.ParseInt(q, 10, 64); err != nil || against < 0 {
			return invalidParameter("against", "must be a revision number")
		}
	}
	rev, err := s.store.Revision(ctx, n)
	if err != nil {
		return err
	}
	var base Revision
	if against > 0 {
		if base, err = s.store.Revision(ctx, against); err != nil {
			return err
		}
	}
	changes := Changes(base.Resources, rev.Resources)
	if changes == nil {
		changes = []Changed{}
	}
	return reply(w, http.StatusOK, map[string]any{
		"revision": n, "against": against, "changes": changes,
		"diff": Diff(fmt.Sprintf("revision %d", against), fmt.Sprintf("revision %d", n), []byte(base.Document), []byte(rev.Document)),
	})
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	n, err := pathRevision(r)
	if err != nil {
		return err
	}
	var in struct {
		Message string `json:"message"`
		Force   bool   `json:"force"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	rev, err := s.cmd.Rollback.Handle(ctx, Rollback{Acting: acting(r), Number: n, Message: in.Message, Force: in.Force})
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, summary(&rev))
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) error {
	active, err := s.store.Active(r.Context())
	if err != nil {
		return err
	}
	nodes, err := s.nodeViews(r.Context(), active)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, map[string]any{"items": nodes, "active": active})
}

func (s *Server) forgetNode(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.cmd.ForgetNode.Handle(r.Context(), ForgetNode{Acting: acting(r), Name: r.PathValue("name")}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// auditFilter reads which entries of the audit log a request asks for.
func auditFilter(r *http.Request) (AuditFilter, error) {
	q := r.URL.Query()
	f := AuditFilter{Actor: q.Get("actor"), Action: q.Get("action"), Kind: Kind(q.Get("kind")), Name: q.Get("name")}
	if f.Kind != "" && !f.Kind.Valid() {
		return f, invalidParameter("kind", "must be provider, client_policy, cluster or route")
	}
	// PostgreSQL takes no NUL in a text, which no entry has either.
	for _, name := range []string{"actor", "action", "name"} {
		if v := q.Get(name); strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			return f, invalidParameter(name, "must be text")
		}
	}
	var err error
	if f.From, err = moment(q, "from"); err != nil {
		return f, err
	}
	f.To, err = moment(q, "to")
	return f, err
}

// moment reads a time, or a day in UTC as its first moment; zero when the
// query has none.
func moment(q url.Values, name string) (time.Time, error) {
	v := q.Get(name)
	if v == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, nil
		}
	}
	return time.Time{}, invalidParameter(name, "must be RFC 3339 or YYYY-MM-DD")
}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) error {
	before, limit, err := page(r)
	if err != nil {
		return err
	}
	f, err := auditFilter(r)
	if err != nil {
		return err
	}
	entries, err := s.store.Audit(r.Context(), f, before, limit)
	if err != nil {
		return err
	}
	out := map[string]any{"items": entries, "next": nil}
	if len(entries) == limit {
		out["next"] = entries[len(entries)-1].ID
	}
	return reply(w, http.StatusOK, out)
}

var nodeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// nodeConfig answers a gateway with the active revision once it differs from
// the revision the gateway has, or 304 Not Modified after the long poll.
func (s *Server) nodeConfig(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	name := q.Get("node")
	if !nodeName.MatchString(name) {
		return invalidParameter("node", "must name the gateway: letters, digits, '.', '_', ':' and '-'")
	}
	have, _ := strconv.ParseInt(q.Get("revision"), 10, 64)
	wait := s.longPoll
	if v := q.Get("wait"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return invalidParameter("wait", "must be a duration such as 30s")
		}
		wait = min(d, s.longPoll)
	}
	ctx := r.Context()
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if err := s.store.Seen(ctx, name, host); err != nil {
		return err
	}
	// Learn the active revision before the wait can end.
	if _, _, err := s.hub.current(ctx); err != nil {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	n, err := s.hub.wait(waitCtx, have)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	if n == 0 {
		return ErrNothingPublished
	}
	w.Header().Set("Quay-Revision", strconv.FormatInt(n, 10))
	if n == have {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	rev, err := s.store.Revision(ctx, n)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/toml")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", strconv.Quote(rev.SHA256))
	_, _ = io.Copy(w, bytes.NewReader([]byte(rev.Document)))
	return nil
}

// clip prepares s for a text column: PostgreSQL rejects NUL, and cutting
// it to at most n bytes must not split a character.
func clip(s string, n int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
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

func (s *Server) nodeReport(w http.ResponseWriter, r *http.Request) error {
	var in NodeReport
	if err := decode(r, &in); err != nil {
		return err
	}
	if !nodeName.MatchString(in.Node) {
		return invalidParameter("node", "must name the gateway")
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	in.Error, in.Version = clip(in.Error, 4096), clip(in.Version, 128)
	err := s.store.Report(r.Context(), Node{Name: in.Node, Address: host, Version: in.Version, Revision: in.Revision,
		RejectedRevision: in.RejectedRevision, Error: in.Error, StartedAt: in.StartedAt})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
