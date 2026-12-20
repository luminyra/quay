package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/writ"
	"github.com/luminyra/writ/otelwrit"
	"github.com/luminyra/writ/writsql"
)

// Commands are the control plane's changes, each a command of
// github.com/luminyra/writ in a file of its own: an input with a Validate
// method and a handler that changes the store in the command's
// transaction. They share one chain, outermost first:
//
//	otelwrit.Middleware(ins)                 // trace and measure
//	writ.Log(logger, writ.RefusedWhen(refused)) // refusals at info, failures at error
//	requires(role)                           // the input's caller must have the role
//	writ.Validate()                          // the input's Validate, before any I/O
//	writsql.CommitTo(db, store.auditSink)    // one transaction, with its audit entries
//
// A handler reports each change it makes as an [audited] event, through
// [writ.Raise] or a [draftResource]'s Record; the commit layer writes their
// audit entries in the command's transaction, so a change and its entry
// commit or roll back together. Effects that must wait for the commit,
// such as telling waiting gateways about a new revision, are registered
// with the store's afterCommit.
type Commands struct {
	PutResource    writ.Command[PutResource, Item]
	DeleteResource writ.Command[DeleteResource, struct{}]
	DiscardDraft   writ.Command[DiscardDraft, struct{}]
	ImportDraft    writ.Command[ImportDraft, struct{}]
	Publish        writ.Command[Publish, Revision]
	Rollback       writ.Command[Rollback, Revision]
	ForgetNode     writ.Command[ForgetNode, struct{}]
}

// NewCommands builds the commands on store. check validates a draft before
// it is published, announce runs once a publication or rollback has
// committed, and ins, when set, traces and measures every command.
func NewCommands(store *Store, check func([]Resource) Problems, announce func(context.Context, Revision),
	logger *slog.Logger, ins *telemetry.Instruments) Commands {
	var trace writ.Layer
	if ins != nil {
		trace = otelwrit.Middleware(ins)
	}
	commit := writsql.CommitTo(store.db, store.auditSink)
	layers := func(role Role) []writ.Layer {
		return []writ.Layer{trace, writ.Log(logger, writ.RefusedWhen(refused)), requires(role), writ.Validate(), commit}
	}
	return Commands{
		PutResource:    writ.NewCommand("control.PutResource", putResource{store}, layers(RoleEditor)...),
		DeleteResource: writ.NewCommand("control.DeleteResource", deleteResource{store}, layers(RoleEditor)...),
		DiscardDraft:   writ.NewCommand("control.DiscardDraft", discardDraft{store}, layers(RoleEditor)...),
		ImportDraft:    writ.NewCommand("control.ImportDraft", importDraft{store}, layers(RoleEditor)...),
		Publish:        writ.NewCommand("control.Publish", publish{store, check, announce}, layers(RolePublisher)...),
		Rollback:       writ.NewCommand("control.Rollback", rollback{store, announce}, layers(RolePublisher)...),
		ForgetNode:     writ.NewCommand("control.ForgetNode", forgetNode{store}, layers(RolePublisher)...),
	}
}

// Acting is embedded in every command's input: who makes the change. The
// audit log records By.Name, and [requires] checks By.Role.
type Acting struct{ By Caller }

func (a Acting) acting() Caller { return a.By }

// requires refuses, with [writ.ErrForbidden], a command whose caller's role
// does not allow need. The API checks roles before it calls a command;
// this keeps the rule with the command for every other caller.
func requires(need Role) writ.Middleware {
	return func(ctx context.Context, call writ.Call, next func(context.Context) error) error {
		in, ok := call.Input.(interface{ acting() Caller })
		if !ok || !in.acting().Role.Allows(need) {
			return fmt.Errorf("this needs the %s role: %w", need, writ.ErrForbidden)
		}
		return next(ctx)
	}
}

// refused reports whether err is the caller's doing rather than a failure,
// for writ.Log: a rejected configuration or one of the store's conflicts.
// Errors with an HTTPStatus method, such as apiError, writ recognizes
// itself.
func refused(err error) bool {
	if _, ok := errors.AsType[Problems](err); ok {
		return true
	}
	for _, known := range []error{ErrNotFound, ErrExists, ErrStale, ErrNoChanges, ErrDraftChanged, ErrDirty} {
		if errors.Is(err, known) {
			return true
		}
	}
	return false
}

// audited is a change that a command made, as writ's event: the commit
// layer writes its entry to the audit log in the command's transaction.
type audited struct {
	writ.EventMeta
	Entry Entry
}

// change returns the event of the change that e describes, named
// "control.<action>".
func change(e Entry) *audited {
	return &audited{Name: "control." + e.Action, At: time.Now(), Entry: e}
}

// auditSink writes the audit entry of each change a command raised, in
// the command's transaction.
func (s *Store) auditSink(ctx context.Context, events []writ.Event) error {
	for _, e := range events {
		if a, ok := e.(*audited); ok {
			if err := s.audit(ctx, a.Entry); err != nil {
				return err
			}
		}
	}
	return nil
}
