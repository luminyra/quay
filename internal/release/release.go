// Package release holds what a gateway and its control plane agree on about
// published revisions: which of two is newer, how one is kept in a file, and
// which one a gateway runs, tries or has refused. It knows nothing of HTTP or
// of what a document says.
package release

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

// The headers that carry a [Position] beside a document. A control plane from
// before epochs sends the revision alone.
const (
	RevisionHeader = "Quay-Revision"
	EpochHeader    = "Quay-Epoch"
)

// Position is the place of a revision among all that were ever published.
// Revisions count up within an epoch, the history of one database. A database
// that was restored or made anew counts from lower numbers again, in a new
// epoch, which is a higher number than those before it. Epoch 0 is unknown.
type Position struct {
	Epoch    int64
	Revision int64
}

// After reports whether p is newer than q.
func (p Position) After(q Position) bool {
	if p.Epoch != q.Epoch {
		return p.Epoch > q.Epoch
	}
	return p.Revision > q.Revision
}

// Document is a published revision as a gateway gets it.
type Document struct {
	Position
	Data []byte
}

// The first lines of a cached document. A gateway from before epochs reads the
// first one, and the second as a comment of the document.
const (
	revisionLine = "# quay control revision "
	epochLine    = "# quay control epoch "
)

// Encode returns d as the cache file keeps it.
func Encode(d Document) []byte {
	head := revisionLine + strconv.FormatInt(d.Revision, 10) + "\n"
	if d.Epoch != 0 {
		head += epochLine + strconv.FormatInt(d.Epoch, 10) + "\n"
	}
	return append([]byte(head), d.Data...)
}

// Decode reads what [Encode] wrote, now or before there were epochs.
func Decode(data []byte) (Document, error) {
	var d Document
	revision, rest, ok := number(data, revisionLine)
	if !ok {
		return d, errors.New("not a revision that quay cached")
	}
	d.Revision, d.Data = revision, rest
	if epoch, rest, ok := number(rest, epochLine); ok {
		d.Epoch, d.Data = epoch, rest
	}
	return d, nil
}

// number reads a first line of prefix and a number, and returns what follows.
func number(data []byte, prefix string) (n int64, rest []byte, ok bool) {
	first, rest, _ := bytes.Cut(data, []byte("\n"))
	text, ok := bytes.CutPrefix(first, []byte(prefix))
	if !ok {
		return 0, nil, false
	}
	n, err := strconv.ParseInt(string(text), 10, 64)
	return n, rest, err == nil
}

// Parse reads a position from the values of [RevisionHeader] and
// [EpochHeader]; an empty epoch is unknown.
func Parse(revision, epoch string) (Position, error) {
	var p Position
	var err error
	if p.Revision, err = strconv.ParseInt(revision, 10, 64); err != nil || p.Revision <= 0 {
		return Position{}, fmt.Errorf("no %s", RevisionHeader)
	}
	if epoch != "" {
		if p.Epoch, err = strconv.ParseInt(epoch, 10, 64); err != nil || p.Epoch < 0 {
			return Position{}, fmt.Errorf("a malformed %s", EpochHeader)
		}
	}
	return p, nil
}
