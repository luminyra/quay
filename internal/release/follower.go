package release

import "sync"

// Follower keeps apart the revision that a gateway fetched and the one it
// applied, so that one it cannot apply is not in the way of the other. Its
// zero value has neither.
//
// A caller hands over what it fetched with Offer, takes the document to load
// with Take, and says how that went with Applied or Refused. After a refusal
// Take returns the last good document again.
type Follower struct {
	mu      sync.Mutex
	seen    Position // the newest known, whether it applies or not
	next    *Document
	refused *Document
	good    *Document // applied, or kept from the run before
	taken   *Document // by the last Take

	applied  Position
	rejected Position
	failure  string
}

// Report is what a gateway says about itself to the control plane.
type Report struct {
	Applied  Position
	Rejected Position // zero without one
	Failure  string   // why Rejected was
}

// Keep sets the document to fall back on before any is applied: the one that
// the run before applied.
func (f *Follower) Keep(d Document) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.good = &d
	if d.After(f.seen) {
		f.seen = d.Position
	}
}

// Offer takes a fetched document if it is newer than all before it, and
// reports whether it did.
func (f *Follower) Offer(d Document) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !d.After(f.seen) {
		return false
	}
	f.seen, f.next = d.Position, &d
	return true
}

// Seen is the newest position known: only a later one is news.
func (f *Follower) Seen() Position {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen
}

// Peek returns the document to load: the one offered, or else the last good
// one. It returns false when there is neither.
func (f *Follower) Peek() (Document, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peek()
}

func (f *Follower) peek() (Document, bool) {
	switch {
	case f.next != nil:
		return *f.next, true
	case f.good != nil:
		return *f.good, true
	}
	return Document{}, false
}

// Take is Peek for a load whose outcome Applied or Refused tells.
func (f *Follower) Take() (Document, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.peek()
	if ok {
		f.taken = &d
	}
	return d, ok
}

// Applied records that the gateway runs the document at p, which becomes the
// last good one. It returns that document, and whether the report changed.
func (f *Follower) Applied(p Position) (d Document, changed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// A newer one may have been offered since this one was taken.
	if f.taken != nil && f.taken.Position == p {
		f.good = f.taken
	}
	if f.next != nil && f.next.Position == p {
		f.next = nil
	}
	changed = f.applied != p
	f.applied = p
	if f.failure != "" && !f.rejected.After(p) {
		f.rejected, f.failure, f.refused = Position{}, "", nil
		changed = true
	}
	if f.good == nil || f.good.Position != p {
		return Document{}, changed
	}
	return *f.good, changed
}

// Refused records why the document at p was not applied; the zero position
// stands for the last one taken, for an error from before the document's
// position was known. It reports whether it is another than the one that the
// gateway runs, whose load can only fail for a reason that is not in the
// document.
func (f *Follower) Refused(p Position, err error) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p == (Position{}) && f.taken != nil {
		p = f.taken.Position
	}
	if p == (Position{}) || p == f.applied {
		return false
	}
	if f.next != nil && f.next.Position == p {
		f.refused, f.next = f.next, nil
	}
	f.rejected, f.failure = p, err.Error()
	return true
}

// Retry offers the refused document once more, unless a newer one is waiting:
// what it lacked, such as a file, may be there now.
func (f *Follower) Retry() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next == nil {
		f.next, f.refused = f.refused, nil
	}
}

// CanFallBack reports whether there is a good document other than the last
// one taken.
func (f *Follower) CanFallBack() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.good != nil && f.next == nil && f.taken != nil && f.good.Position != f.taken.Position
}

// Report returns what the gateway runs and what it refused last.
func (f *Follower) Report() Report {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Report{Applied: f.applied, Rejected: f.rejected, Failure: f.failure}
}
