package control

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
)

// A gateway is only ever sent a revision newer than its own, whichever
// replica answers and however old what that replica knows is.
func TestPollConfigPosition(t *testing.T) {
	epoch := func(n int64) *int64 { return &n }
	for _, tc := range []struct {
		name     string
		revision int64
		epoch    *int64
		stored   int64 // what the database has once the hub knows revision 5
		want     int64 // 0 for not modified
		warns    bool
	}{
		{"no revision yet", 0, epoch(0), 5, 5, false},
		{"an older one", 4, epoch(100), 5, 5, false},
		{"the same", 5, epoch(100), 5, 0, false},
		{"one that this replica has not seen", 6, epoch(100), 6, 0, false},
		{"one that this replica has not seen and is not the last", 6, epoch(100), 7, 7, false},
		{"one that the database lost", 9, epoch(100), 5, 0, true},
		{"one of the history before", 9, epoch(99), 5, 5, false},
		{"a gateway from before epochs, older", 4, nil, 5, 5, false},
		{"a gateway from before epochs, the same", 5, nil, 5, 0, false},
		{"a gateway from before epochs, newer", 6, nil, 5, 0, true},
		{"the epoch unknown", 9, epoch(0), 5, 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{active: 5, epoch: 100, revisions: map[int64]domain.Revision{}}
			for n := range int64(9) {
				store.revisions[n+1] = domain.Revision{Number: n + 1}
			}
			var log bytes.Buffer
			hub := NewHub(store, slog.New(slog.NewTextHandler(&log, nil)))
			if _, _, err := hub.Current(t.Context()); err != nil {
				t.Fatal(err)
			}
			store.active = tc.stored
			got, err := NewNodeSync(store, hub, time.Second).PollConfig(t.Context(), "gw-1", "", tc.revision, tc.epoch, time.Millisecond)
			if err != nil || got.NotModified != (tc.want == 0) || got.Document.Number != tc.want {
				t.Errorf("poll = %+v, %v, want revision %d", got, err, tc.want)
			}
			if got.Epoch != 100 {
				t.Errorf("epoch = %d", got.Epoch)
			}
			if warned := strings.Contains(log.String(), "quay ctl new-history"); warned != tc.warns {
				t.Errorf("warned = %v: %s", warned, log.String())
			}
		})
	}
}

// A new epoch wakes the gateways that wait for a revision with a higher
// number than the restored database has.
func TestNewEpochWakesWaiters(t *testing.T) {
	hub := NewHub(&fakeStore{active: 9, epoch: 100}, slog.New(slog.DiscardHandler))
	if _, _, err := hub.Current(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := make(chan release.Position, 1)
	go func() {
		p, _ := hub.Wait(t.Context(), release.Position{Epoch: 100, Revision: 9})
		got <- p
	}()
	want := release.Position{Epoch: 200, Revision: 3}
	hub.Set(want)
	select {
	case p := <-got:
		if p != want {
			t.Errorf("got %+v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter was not told")
	}
}
