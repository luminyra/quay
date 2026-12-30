package control

import (
	"context"
	"log/slog"

	"github.com/luminyra/obs/telemetry"
	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
	"github.com/luminyra/writ"
	"github.com/luminyra/writ/otelwrit"
)

// Commands are the control plane's state-changing operations (CQS write side),
// each a writ.Command in a file of its own. They share one middleware chain,
// outermost first:
//
//	otelwrit.Middleware(ins, otelwrit.RefusedWhen(domain.IsRefused)) // trace and measure
//	writ.Log(logger, writ.RefusedWhen(domain.IsRefused)) // refusals at info, failures at error
//	Requires(role)                                      // the input's caller must have the role
//	writ.OnSuccess(announce)                            // publish and rollback: once committed
//	writ.Validate()                                     // the input's Validate, before any I/O
//	checkSpec(checker)                                  // PutResource: gateway schema check before tx
//	writ.CommitTo(tx, auditSink)                        // one transaction, with its audit entries
//
// Reads are not commands: they live in [Queries] with no writ.Query.
type Commands struct {
	PutResource    writ.Command[PutResource, domain.Item]
	DeleteResource writ.Command[DeleteResource, struct{}]
	DiscardDraft   writ.Command[DiscardDraft, struct{}]
	ImportDraft    writ.Command[ImportDraft, struct{}]
	Publish        writ.Command[Publish, domain.Revision]
	Rollback       writ.Command[Rollback, domain.Revision]
	ForgetNode     writ.Command[ForgetNode, struct{}]
	NewHistory     writ.Command[NewHistory, release.Position]
}

// NewCommands builds the 8 write commands on store, tx, and auditSink.
// checker validates specs and drafts before publication, announce runs once a
// publication or rollback has committed, and ins, when set, traces and
// measures every command.
func NewCommands(store Store, tx Transactor, auditSink AuditSink, checker Checker, announce Announcer,
	logger *slog.Logger, ins *telemetry.Instruments) Commands {
	observe := otelwrit.Middleware(ins, otelwrit.RefusedWhen(domain.IsRefused))
	log := writ.Log(logger, writ.RefusedWhen(domain.IsRefused))
	commit := writ.CommitTo(tx, auditSink)
	layers := func(role domain.Role, extra ...writ.Layer) []writ.Layer {
		l := []writ.Layer{observe, log, Requires(role)}
		return append(append(l, extra...), writ.Validate(), commit)
	}
	onAnnounce := func(ctx context.Context, rev domain.Revision) {
		if announce != nil {
			announce(ctx, rev)
		}
	}
	// PutResource also runs the gateway schema check before opening a transaction.
	putLayers := []writ.Layer{
		observe,
		log,
		Requires(domain.RoleEditor),
		writ.Validate(),
		checkSpecLayer(checker),
		commit,
	}
	return Commands{
		PutResource:    writ.NewCommand("control.PutResource", putResource{store}, putLayers...),
		DeleteResource: writ.NewCommand("control.DeleteResource", deleteResource{store}, layers(domain.RoleEditor)...),
		DiscardDraft:   writ.NewCommand("control.DiscardDraft", discardDraft{store}, layers(domain.RoleEditor)...),
		ImportDraft:    writ.NewCommand("control.ImportDraft", importDraft{store}, layers(domain.RoleEditor)...),
		Publish: writ.NewCommand("control.Publish", publish{store, checker},
			layers(domain.RolePublisher, writ.OnSuccess(func(ctx context.Context, _ Publish, rev domain.Revision) { onAnnounce(ctx, rev) }))...),
		Rollback: writ.NewCommand("control.Rollback", rollback{store, checker},
			layers(domain.RolePublisher, writ.OnSuccess(func(ctx context.Context, _ Rollback, rev domain.Revision) { onAnnounce(ctx, rev) }))...),
		NewHistory: writ.NewCommand("control.NewHistory", newHistory{store}, layers(domain.RolePublisher)...),
		ForgetNode: writ.NewCommand("control.ForgetNode", forgetNode{store}, layers(domain.RolePublisher)...),
	}
}

// Acting is embedded in every command's input: who makes the change. The
// audit log records By.Name, and [Requires] checks By.Role.
type Acting struct{ By domain.Caller }

func (a Acting) acting() domain.Caller { return a.By }

// Requires refuses, with [writ.ErrForbidden], a command whose caller's role
// does not allow need. The API checks roles before it calls a command;
// this keeps the rule with the command for every other caller.
func Requires(need domain.Role) writ.Middleware {
	return func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
		in, ok := call.Input.(interface{ acting() domain.Caller })
		if !ok {
			return domain.RefusedAs{Refusal: domain.RoleRequired(need, ""), Cause: writ.ErrForbidden}
		}
		if have := in.acting().Role; !have.Allows(need) {
			return domain.RefusedAs{Refusal: domain.RoleRequired(need, have), Cause: writ.ErrForbidden}
		}
		return next(ctx)
	}
}

func checkSpecLayer(checker Checker) writ.Middleware {
	return func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
		if checker != nil {
			if c, ok := call.Input.(PutResource); ok {
				if err := checker.CheckSpec(c.Resource.Kind, c.Resource.Name, c.Resource.Spec); err != nil {
					return err
				}
			}
		}
		return next(ctx)
	}
}
