package control

import (
	"cmp"
	"context"
	"time"

	domain "github.com/luminyra/quay/internal/domain/control"
)

// NodeSync coordinates gateway long-poll configuration delivery and gateway
// status telemetry reporting.
type NodeSync struct {
	store    Store
	hub      *Hub
	longPoll time.Duration
}

// NewNodeSync constructs a NodeSync coordinator.
func NewNodeSync(store Store, hub *Hub, longPoll time.Duration) *NodeSync {
	return &NodeSync{
		store:    store,
		hub:      hub,
		longPoll: cmp.Or(longPoll, 30*time.Second),
	}
}

// PollResult is the outcome of a gateway's config poll.
type PollResult struct {
	Revision    int64
	NotModified bool
	Document    domain.Revision
}

// PollConfig records that gateway name polled from remoteHost, waits up to
// min(wait, longPoll) for an active revision differing from have, and returns
// either NotModified, the new revision, or domain.ErrNothingPublished.
func (s *NodeSync) PollConfig(ctx context.Context, name, remoteHost string, have int64, wait time.Duration) (PollResult, error) {
	if !domain.ValidNodeName(name) {
		return PollResult{}, domain.InvalidParameter("node", "must name the gateway: letters, digits, '.', '_', ':' and '-'")
	}
	if wait < 0 {
		return PollResult{}, domain.InvalidParameter("wait", "must be a duration such as 30s")
	}
	if wait == 0 {
		wait = 0
	} else {
		wait = min(wait, s.longPoll)
	}
	if err := s.store.Seen(ctx, name, remoteHost); err != nil {
		return PollResult{}, err
	}
	// Learn the active revision before the wait can end.
	if _, _, err := s.hub.Current(ctx); err != nil {
		return PollResult{}, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	n, err := s.hub.Wait(waitCtx, have)
	if err != nil {
		return PollResult{}, err
	}
	if ctx.Err() != nil {
		return PollResult{}, nil
	}
	if n == 0 {
		return PollResult{}, domain.ErrNothingPublished
	}
	if n == have {
		return PollResult{Revision: n, NotModified: true}, nil
	}
	rev, err := s.store.Revision(ctx, n)
	if err != nil {
		return PollResult{}, err
	}
	return PollResult{Revision: n, Document: rev}, nil
}

// LongPoll returns the configured maximum long-poll duration.
func (s *NodeSync) LongPoll() time.Duration { return s.longPoll }

// ReportNode validates, clips, and persists a gateway status report.
func (s *NodeSync) ReportNode(ctx context.Context, n domain.Node) error {
	if !domain.ValidNodeName(n.Name) {
		return domain.InvalidParameter("node", "must name the gateway")
	}
	n.Error = domain.ClipText(n.Error, 4096)
	n.Version = domain.ClipText(n.Version, 128)
	return s.store.Report(ctx, n)
}
