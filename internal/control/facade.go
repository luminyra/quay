// Package control is the composition root and compatibility facade for quay's
// control plane, wiring internal/domain/control, internal/application/control,
// internal/adapter/*, and internal/port/control together.
package control

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/luminyra/obs/telemetry"
	adapterconsul "github.com/luminyra/quay/internal/adapter/consul"
	"github.com/luminyra/quay/internal/adapter/persistence"
	"github.com/luminyra/quay/internal/adapter/validator"
	appcontrol "github.com/luminyra/quay/internal/application/control"
	domain "github.com/luminyra/quay/internal/domain/control"
	portcontrol "github.com/luminyra/quay/internal/port/control"
	"github.com/luminyra/quay/internal/release"
)

// Domain type aliases re-exported for callers and tests.
type (
	Caller       = domain.Caller
	Kind         = domain.Kind
	Spec         = domain.Spec
	Resource     = domain.Resource
	Item         = domain.Item
	Revision     = domain.Revision
	Credential   = domain.Credential
	Node         = domain.Node
	NodeState    = domain.NodeState
	NodeView     = domain.NodeView
	ResourceView = domain.ResourceView
	DraftView    = domain.DraftView
	Entry        = domain.Entry
	AuditFilter  = domain.AuditFilter
	Mirror       = domain.Mirror
	Change       = domain.Change
	Changed      = domain.Changed
	Problem      = domain.Problem
	Problems     = domain.Problems
	Error        = domain.Error
)

// Domain constants and slices.
const (
	KindProvider     = domain.KindProvider
	KindClientPolicy = domain.KindClientPolicy
	KindSiteSet      = domain.KindSiteSet
	KindCluster      = domain.KindCluster
	KindRoute        = domain.KindRoute

	NodeCurrent = domain.NodeCurrent
	NodeBehind  = domain.NodeBehind
	NodeFailing = domain.NodeFailing
	NodeOffline = domain.NodeOffline

	Added    = domain.Added
	Modified = domain.Modified
	Removed  = domain.Removed
)

// Kinds lists every resource kind in document order.
var Kinds = domain.Kinds

// Transport-ready sentinel errors wrapping domain refusals so callers (such as
// trans.WriteError in internal/app/control_test.go) render RFC 9457 problems
// directly while errors.Is matches domain errors in both directions.
var (
	ErrInvalidBody      = portcontrol.WrapError(domain.ErrInvalidBody)
	ErrInvalidParameter = portcontrol.WrapError(domain.ErrInvalidParameter)
	ErrSpecRequired     = portcontrol.WrapError(domain.ErrSpecRequired)
	ErrVersionRequired  = portcontrol.WrapError(domain.ErrVersionRequired)
	ErrMessageRequired  = portcontrol.WrapError(domain.ErrMessageRequired)

	ErrUnauthenticated = portcontrol.WrapError(domain.ErrUnauthenticated)
	ErrNoRole          = portcontrol.WrapError(domain.ErrNoRole)
	ErrRoleRequired    = portcontrol.WrapError(domain.ErrRoleRequired)

	ErrEndpointNotFound = portcontrol.WrapError(domain.ErrEndpointNotFound)
	ErrUnknownKind      = portcontrol.WrapError(domain.ErrUnknownKind)
	ErrResourceNotFound = portcontrol.WrapError(domain.ErrResourceNotFound)
	ErrRevisionNotFound = portcontrol.WrapError(domain.ErrRevisionNotFound)
	ErrGatewayNotFound  = portcontrol.WrapError(domain.ErrGatewayNotFound)
	ErrNothingPublished = portcontrol.WrapError(domain.ErrNothingPublished)
	ErrMethodNotAllowed = portcontrol.WrapError(domain.ErrMethodNotAllowed)

	ErrExists        = portcontrol.WrapError(domain.ErrExists)
	ErrStale         = portcontrol.WrapError(domain.ErrStale)
	ErrNoChanges     = portcontrol.WrapError(domain.ErrNoChanges)
	ErrDraftChanged  = portcontrol.WrapError(domain.ErrDraftChanged)
	ErrActiveChanged = portcontrol.WrapError(domain.ErrActiveChanged)
	ErrDirty         = portcontrol.WrapError(domain.ErrDirty)

	ErrBodyTooLarge    = portcontrol.WrapError(domain.ErrBodyTooLarge)
	ErrRejected        = portcontrol.WrapError(domain.ErrRejected)
	ErrKeysUnavailable = portcontrol.WrapError(domain.ErrKeysUnavailable)
)

// Application command and port type aliases.
type (
	Commands       = appcontrol.Commands
	Queries        = appcontrol.Queries
	Acting         = appcontrol.Acting
	PutResource    = appcontrol.PutResource
	DeleteResource = appcontrol.DeleteResource
	DiscardDraft   = appcontrol.DiscardDraft
	ImportDraft    = appcontrol.ImportDraft
	Publish        = appcontrol.Publish
	Rollback       = appcontrol.Rollback
	ForgetNode     = appcontrol.ForgetNode
	NewHistory     = appcontrol.NewHistory

	Store      = persistence.Store
	CLI        = portcontrol.CLI
	NodeReport = portcontrol.NodeReport
)

// Re-exported helpers.
var (
	NewStore  = persistence.NewStore
	Parse     = validator.Parse
	CheckSpec = validator.CheckSpec
	Validate  = validator.Validate
	Render    = domain.Render
	Diff      = domain.Diff
	Digest    = domain.Digest
	Sort      = domain.Sort
	Index     = domain.Index
	Changes   = domain.Changes
	Resources = domain.Resources
	FromJSON  = domain.FromJSON
)

// NewCommands builds the 8 write commands on store.
func NewCommands(store *Store, check func([]Resource) Problems, announce func(context.Context, Revision),
	logger *slog.Logger, ins *telemetry.Instruments) Commands {
	checker := validator.NewFuncChecker(check)
	return appcontrol.NewCommands(store, store.Transactor(), store.AuditSink, checker, announce, logger, ins)
}

// Server composes the HTTP API server, revision hub, and optional Consul mirror worker.
type Server struct {
	http   *portcontrol.Server
	hub    *appcontrol.Hub
	store  *Store
	cfg    Config
	logger *slog.Logger
}

// NewServer wires the control plane's 4 layers on store. ins, when set,
// traces and measures its commands.
func NewServer(cfg Config, store *Store, logger *slog.Logger, ins *telemetry.Instruments) (*Server, error) {
	checker := validator.NewChecker(cfg.Validation)
	hub := appcontrol.NewHub(store, logger)
	consulKey := ""
	if cfg.Consul != nil {
		consulKey = cfg.Consul.Key
	}
	queries := appcontrol.NewQueries(store, checker, appcontrol.QueryOptions{
		LongPoll:      cfg.HTTP.LongPoll,
		ConsulEnabled: cfg.Consul != nil,
		ConsulKey:     consulKey,
	})
	nodes := appcontrol.NewNodeSync(store, hub, cfg.HTTP.LongPoll)
	s := &Server{hub: hub, store: store, cfg: cfg, logger: logger}
	cmd := appcontrol.NewCommands(store, store.Transactor(), store.AuditSink, checker, s.announce, logger, ins)
	httpServer, err := portcontrol.NewServer(portcontrol.ServerConfig{
		CORSOrigins: cfg.HTTP.CORSOrigins,
		Ward:        cfg.Ward,
		Keys:        cfg.Keys,
	}, queries, cmd, nodes, checker, logger)
	if err != nil {
		return nil, err
	}
	s.http = httpServer
	return s, nil
}

// announce tells waiting gateways, and the Consul mirror, about a revision
// that was just published.
func (s *Server) announce(ctx context.Context, rev Revision) {
	s.hub.Set(release.Position{Epoch: rev.Epoch, Revision: rev.Number})
	if rev.RestoredFrom != 0 {
		s.logger.InfoContext(ctx, "rolled back", slog.Int64("revision", rev.Number), slog.Int64("restored_from", rev.RestoredFrom), slog.String("author", rev.Author))
		return
	}
	s.logger.InfoContext(ctx, "revision published", slog.Int64("revision", rev.Number), slog.String("author", rev.Author))
}

// Handler returns the control plane's HTTP API handler.
func (s *Server) Handler() http.Handler { return s.http.Handler() }

// Workers returns the background workers: following the active revision and
// copying it to Consul when configured.
func (s *Server) Workers() map[string]func(context.Context) error {
	w := map[string]func(context.Context) error{"revisions": s.hub.Run}
	if s.cfg.Consul != nil {
		kv := adapterconsul.NewKV(s.cfg.Consul.Addr, s.cfg.Consul.Key, s.cfg.Consul.Token)
		w["consul"] = appcontrol.NewMirror(s.cfg.Consul.Key, s.cfg.Consul.Interval, s.store, s.hub, kv, s.logger).Run
	}
	return w
}
