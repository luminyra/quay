package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	appcontrol "github.com/luminyra/quay/internal/application/control"
	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
	"github.com/luminyra/seal"
	"github.com/luminyra/trans"
)

// MaxBody bounds request bodies, documents included.
const MaxBody = 1 << 20

// ServerConfig configures the inbound HTTP control-plane API.
type ServerConfig struct {
	CORSOrigins []string
	Ward        *Ward
	Keys        []Key
}

// Server serves the control plane's HTTP API, delegating writes to Commands,
// reads to Queries, and gateway polling/reporting to NodeSync.
type Server struct {
	queries *appcontrol.Queries
	cmd     appcontrol.Commands
	nodes   *appcontrol.NodeSync
	checker appcontrol.Checker
	cfg     ServerConfig
	auth    *Authenticator
	logger  *slog.Logger
}

// NewServer constructs the inbound HTTP control-plane Server.
func NewServer(cfg ServerConfig, queries *appcontrol.Queries, cmd appcontrol.Commands, nodes *appcontrol.NodeSync,
	checker appcontrol.Checker, logger *slog.Logger) (*Server, error) {
	a, err := NewAuthenticator(cfg.Keys, cfg.Ward)
	if err != nil {
		return nil, err
	}
	return &Server{
		queries: queries,
		cmd:     cmd,
		nodes:   nodes,
		checker: checker,
		cfg:     cfg,
		auth:    a,
		logger:  logger,
	}, nil
}

// Handler returns the control plane's HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, need domain.Role, h func(http.ResponseWriter, *http.Request) error) {
		mux.Handle(pattern, s.guard(need, h))
	}
	mux.HandleFunc("GET /v1/login", s.login)

	handle("GET /v1/me", domain.RoleViewer, s.me)
	handle("GET /v1/overview", domain.RoleViewer, s.overview)
	handle("GET /v1/resources", domain.RoleViewer, s.listResources)
	handle("GET /v1/resources/{kind}/{name}", domain.RoleViewer, s.getResource)
	handle("PUT /v1/resources/{kind}/{name}", domain.RoleEditor, s.putResource)
	handle("DELETE /v1/resources/{kind}/{name}", domain.RoleEditor, s.deleteResource)
	handle("GET /v1/draft", domain.RoleViewer, s.draft)
	handle("POST /v1/draft/discard", domain.RoleEditor, s.discard)
	handle("POST /v1/draft/import", domain.RoleEditor, s.importDraft)
	handle("GET /v1/export", domain.RoleViewer, s.export)
	handle("POST /v1/revisions", domain.RolePublisher, s.publish)
	handle("GET /v1/revisions", domain.RoleViewer, s.revisions)
	handle("GET /v1/revisions/{n}", domain.RoleViewer, s.revision)
	handle("GET /v1/revisions/{n}/diff", domain.RoleViewer, s.revisionDiff)
	handle("POST /v1/revisions/{n}/rollback", domain.RolePublisher, s.rollback)
	handle("POST /v1/history", domain.RolePublisher, s.newHistory)
	handle("GET /v1/nodes", domain.RoleViewer, s.nodesList)
	handle("DELETE /v1/nodes/{name}", domain.RolePublisher, s.forgetNode)
	handle("GET /v1/audit", domain.RoleViewer, s.auditLog)

	handle("GET /v1/node/config", domain.RoleNode, s.nodeConfig)
	handle("POST /v1/node/report", domain.RoleNode, s.nodeReport)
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
			Fail(w, r, domain.ErrEndpointNotFound)
			return
		}
		allow := answer.header.Get("Allow")
		w.Header().Set("Allow", allow)
		Fail(w, r, domain.ErrMethodNotAllowed.With("the endpoint takes "+allow+", not "+r.Method, "allow", allow))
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
func (s *Server) guard(need domain.Role, h func(http.ResponseWriter, *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := s.auth.Authenticate(r)
		switch {
		case errors.Is(err, seal.ErrKeysUnavailable):
			s.logger.Warn("cannot fetch ward's keys", slog.Any("error", err))
			Fail(w, r, domain.ErrKeysUnavailable)
			return
		case errors.Is(err, domain.ErrNoRole):
			Fail(w, r, domain.ErrNoRole)
			return
		case err != nil:
			w.Header().Set("WWW-Authenticate", "Bearer")
			Fail(w, r, domain.ErrUnauthenticated)
			return
		case !c.Role.Allows(need):
			Fail(w, r, domain.RoleRequired(need, c.Role))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxBody)
		if err := h(w, r.WithContext(WithCaller(r.Context(), c))); err != nil {
			s.Failure(w, r, err)
		}
	})
}

// cors lets the console, served from its own origin, call the API.
func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && slices.Contains(s.cfg.CORSOrigins, origin) {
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

// Failure answers with err: a refusal says why, and anything else is logged
// here and answered as an internal error that says nothing about it.
func (s *Server) Failure(w http.ResponseWriter, r *http.Request, err error) {
	if problems, ok := errors.AsType[domain.Problems](err); ok {
		Fail(w, r, problems)
		return
	}
	if e, ok := errors.AsType[*domain.Error](err); ok {
		Fail(w, r, e)
		return
	}
	if mbe, ok := errors.AsType[*http.MaxBytesError](err); ok {
		limit := strconv.FormatInt(mbe.Limit, 10)
		Fail(w, r, domain.ErrBodyTooLarge.With("the body is larger than "+limit+" bytes", "limit", limit))
		return
	}
	if r.Context().Err() != nil {
		return
	}
	s.logger.Error("request failed", slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("error", err))
	Fail(w, r, errInternal)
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

// Decode decodes a single JSON object from r.Body, rejecting unknown fields
// and trailing data without echoing body values.
func Decode(r *http.Request, v any) error {
	body := trans.JSONBody{DisallowUnknownFields: true, UseNumber: true}
	if err := body.Decode(r.Body, v); err != nil {
		if errors.Is(err, trans.ErrTrailingJSON) {
			return domain.ErrInvalidBody.With(domain.ErrInvalidBody.Message + ": more follows the value")
		}
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return err
		}
		return domain.ErrInvalidBody.With(domain.ErrInvalidBody.Message + ": " + decodeProblem(err))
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

func acting(r *http.Request) appcontrol.Acting {
	return appcontrol.Acting{By: CallerOf(r.Context())}
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	return reply(w, http.StatusOK, CallerOf(r.Context()))
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) error {
	out, err := s.queries.Overview(r.Context())
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, out)
}

func (s *Server) listResources(w http.ResponseWriter, r *http.Request) error {
	kind := domain.Kind(r.URL.Query().Get("kind"))
	items, err := s.queries.ListResources(r.Context(), kind)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, map[string]any{"items": items})
}

func pathKind(r *http.Request) (domain.Kind, string, error) {
	k, name := domain.Kind(r.PathValue("kind")), r.PathValue("name")
	if !k.Valid() {
		return "", "", domain.ErrUnknownKind
	}
	return k, name, nil
}

func (s *Server) getResource(w http.ResponseWriter, r *http.Request) error {
	k, name, err := pathKind(r)
	if err != nil {
		return err
	}
	it, err := s.queries.GetResource(r.Context(), k, name)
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
	if err := Decode(r, &in); err != nil {
		return err
	}
	if in.Spec == nil {
		return domain.ErrSpecRequired
	}
	spec, err := domain.FromJSON(in.Spec)
	if err != nil {
		return domain.Problems{{Kind: k, Name: name, Field: "spec", Message: err.Error()}}
	}
	it, err := s.cmd.PutResource.Handle(r.Context(), appcontrol.PutResource{
		Acting:   acting(r),
		Resource: domain.Resource{Kind: k, Name: name, Spec: spec.(map[string]any)},
		Version:  in.Version,
	})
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
	if _, err := s.cmd.DeleteResource.Handle(r.Context(), appcontrol.DeleteResource{
		Acting:  acting(r),
		Kind:    k,
		Name:    name,
		Version: version,
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) draft(w http.ResponseWriter, r *http.Request) error {
	v, err := s.queries.Draft(r.Context())
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, v)
}

func (s *Server) discard(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.cmd.DiscardDraft.Handle(r.Context(), appcontrol.DiscardDraft{Acting: acting(r), Reviewed: r.URL.Query().Get("draft_sha256")}); err != nil {
		return err
	}
	return s.draft(w, r)
}

func (s *Server) importDraft(w http.ResponseWriter, r *http.Request) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	rs, err := s.checker.Parse(data)
	if err != nil {
		return err
	}
	if _, err := s.cmd.ImportDraft.Handle(r.Context(), appcontrol.ImportDraft{Acting: acting(r), Resources: rs, Reviewed: r.URL.Query().Get("draft_sha256")}); err != nil {
		return err
	}
	return s.draft(w, r)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var document []byte
	var err error
	if q := r.URL.Query().Get("revision"); q != "" {
		n, parseErr := strconv.ParseInt(q, 10, 64)
		if parseErr != nil {
			return domain.InvalidParameter("revision", "must be a number")
		}
		document, err = s.queries.ExportRevision(ctx, n)
		if err != nil {
			return err
		}
		w.Header().Set("Quay-Revision", q)
	} else {
		document, err = s.queries.ExportDraft(ctx)
		if err != nil {
			return err
		}
	}
	w.Header().Set("Content-Type", "application/toml")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(document)
	return nil
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Message string `json:"message"`
		SHA256  string `json:"draft_sha256"`
	}
	if err := Decode(r, &in); err != nil {
		return err
	}
	rev, err := s.cmd.Publish.Handle(r.Context(), appcontrol.Publish{
		Acting:   acting(r),
		Message:  in.Message,
		Reviewed: in.SHA256,
	})
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, rev.Summary())
}

func pathRevision(r *http.Request) (int64, error) {
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 64)
	if err != nil || n <= 0 {
		return 0, domain.ErrRevisionNotFound.With("no such revision", "revision", r.PathValue("n"))
	}
	return n, nil
}

func page(r *http.Request) (before int64, limit int, err error) {
	q := r.URL.Query()
	if v := q.Get("before"); v != "" {
		if before, err = strconv.ParseInt(v, 10, 64); err != nil {
			return 0, 0, domain.InvalidParameter("before", "must be a number")
		}
	}
	limit = 50
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 200 {
			return 0, 0, domain.InvalidParameter("limit", "must be between 1 and 200")
		}
	}
	return before, limit, nil
}

func (s *Server) revisions(w http.ResponseWriter, r *http.Request) error {
	before, limit, err := page(r)
	if err != nil {
		return err
	}
	out, err := s.queries.ListRevisions(r.Context(), before, limit)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, out)
}

func (s *Server) revision(w http.ResponseWriter, r *http.Request) error {
	n, err := pathRevision(r)
	if err != nil {
		return err
	}
	rev, err := s.queries.GetRevision(r.Context(), n)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, rev)
}

func (s *Server) revisionDiff(w http.ResponseWriter, r *http.Request) error {
	n, err := pathRevision(r)
	if err != nil {
		return err
	}
	against := n - 1
	if q := r.URL.Query().Get("against"); q != "" {
		if against, err = strconv.ParseInt(q, 10, 64); err != nil || against < 0 {
			return domain.InvalidParameter("against", "must be a revision number")
		}
	}
	out, err := s.queries.RevisionDiff(r.Context(), n, against)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, out)
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) error {
	n, err := pathRevision(r)
	if err != nil {
		return err
	}
	var in struct {
		Message string `json:"message"`
		Force   bool   `json:"force"`
	}
	if err := Decode(r, &in); err != nil {
		return err
	}
	// In the query, as control planes from before it refuse unknown fields.
	var active int64
	if q := r.URL.Query().Get("active"); q != "" {
		if active, err = strconv.ParseInt(q, 10, 64); err != nil || active <= 0 {
			return domain.InvalidParameter("active", "must be a revision number")
		}
	}
	rev, err := s.cmd.Rollback.Handle(r.Context(), appcontrol.Rollback{
		Acting:  acting(r),
		Number:  n,
		Message: in.Message,
		Force:   in.Force,
		Active:  active,
	})
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, rev.Summary())
}

// newHistory begins a new epoch, after which the gateways take the active
// revision whatever its number.
func (s *Server) newHistory(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Message string `json:"message"`
	}
	if err := Decode(r, &in); err != nil {
		return err
	}
	p, err := s.cmd.NewHistory.Handle(r.Context(), appcontrol.NewHistory{Acting: acting(r), Message: strings.TrimSpace(in.Message)})
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, map[string]int64{"epoch": p.Epoch, "revision": p.Revision})
}

func (s *Server) nodesList(w http.ResponseWriter, r *http.Request) error {
	out, err := s.queries.ListNodes(r.Context())
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, out)
}

func (s *Server) forgetNode(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.cmd.ForgetNode.Handle(r.Context(), appcontrol.ForgetNode{
		Acting: acting(r),
		Name:   r.PathValue("name"),
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// auditFilter reads which entries of the audit log a request asks for.
func auditFilter(r *http.Request) (domain.AuditFilter, error) {
	q := r.URL.Query()
	f := domain.AuditFilter{Actor: q.Get("actor"), Action: q.Get("action"), Kind: domain.Kind(q.Get("kind")), Name: q.Get("name")}
	if f.Kind != "" && !f.Kind.Valid() {
		return f, domain.InvalidParameter("kind", "must be provider, client_policy, cluster, route or site_set")
	}
	// PostgreSQL takes no NUL in a text, which no entry has either.
	for _, name := range []string{"actor", "action", "name"} {
		if v := q.Get(name); strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			return f, domain.InvalidParameter(name, "must be text")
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
	return time.Time{}, domain.InvalidParameter(name, "must be RFC 3339 or YYYY-MM-DD")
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
	out, err := s.queries.ListAudit(r.Context(), f, before, limit)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, out)
}

// nodeConfig answers a gateway with the active revision once it is newer than
// the one that the gateway has, or 304 Not Modified after the long poll.
func (s *Server) nodeConfig(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	name := q.Get("node")
	have, _ := strconv.ParseInt(q.Get("revision"), 10, 64)
	var epoch *int64 // a gateway from before epochs sends none
	if q.Has("epoch") {
		n, err := strconv.ParseInt(q.Get("epoch"), 10, 64)
		if err != nil || n < 0 {
			return domain.InvalidParameter("epoch", "must be the Quay-Epoch of the revision, or 0")
		}
		epoch = &n
	}
	wait := s.nodes.LongPoll()
	if v := q.Get("wait"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return domain.InvalidParameter("wait", "must be a duration such as 30s")
		}
		wait = d
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	res, err := s.nodes.PollConfig(r.Context(), name, host, have, epoch, wait)
	if err != nil {
		return err
	}
	if r.Context().Err() != nil {
		return nil
	}
	w.Header().Set(release.RevisionHeader, strconv.FormatInt(res.Revision, 10))
	w.Header().Set(release.EpochHeader, strconv.FormatInt(res.Epoch, 10))
	if res.NotModified {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	w.Header().Set("Content-Type", "application/toml")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", strconv.Quote(res.Document.SHA256))
	_, _ = io.Copy(w, bytes.NewReader([]byte(res.Document.Document)))
	return nil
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
	if err := Decode(r, &in); err != nil {
		return err
	}
	// Beside the body, as the gateways send it for the sake of a control
	// plane from before epochs.
	epoch, _ := strconv.ParseInt(r.URL.Query().Get("epoch"), 10, 64)
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	err := s.nodes.ReportNode(r.Context(), domain.Node{
		Name:             in.Node,
		Address:          host,
		Version:          in.Version,
		Revision:         in.Revision,
		RejectedRevision: in.RejectedRevision,
		Error:            in.Error,
		StartedAt:        in.StartedAt,
		Epoch:            max(epoch, 0),
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
