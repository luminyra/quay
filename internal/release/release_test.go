package release

import (
	"errors"
	"testing"
)

func doc(epoch, revision int64) Document {
	return Document{Epoch: epoch, Revision: revision, Data: []byte("[[routes]]\n")}
}

func TestPositionAfter(t *testing.T) {
	for _, tc := range []struct {
		p, q Position
		want bool
	}{
		{Position{1, 2}, Position{1, 1}, true},
		{Position{1, 1}, Position{1, 1}, false},
		{Position{1, 1}, Position{1, 2}, false},
		{Position{2, 1}, Position{1, 9}, true}, // a restored database counts from lower again
		{Position{1, 9}, Position{2, 1}, false},
		{Position{0, 9}, Position{0, 8}, true}, // neither side knows of epochs
	} {
		if got := tc.p.After(tc.q); got != tc.want {
			t.Errorf("%v.After(%v) = %v", tc.p, tc.q, got)
		}
	}
}

func TestCacheFormat(t *testing.T) {
	for _, d := range []Document{doc(0, 3), doc(17, 3)} {
		got, err := Decode(Encode(d))
		if err != nil || got.Position != d.Position || string(got.Data) != string(d.Data) {
			t.Errorf("Decode(Encode(%v)) = %v, %v", d, got, err)
		}
	}
	// A gateway from before epochs wrote this, and reads the first line alone.
	if got := string(Encode(doc(0, 3))); got != "# quay control revision 3\n[[routes]]\n" {
		t.Errorf("without an epoch: %q", got)
	}
	if got := string(Encode(doc(17, 3))); got != "# quay control revision 3\n# quay control epoch 17\n[[routes]]\n" {
		t.Errorf("with an epoch: %q", got)
	}
	for _, bad := range []string{"", "[[routes]]\n", "# quay control revision x\n"} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Errorf("Decode(%q) passed", bad)
		}
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		revision, epoch string
		want            Position
		fails           bool
	}{
		{"3", "17", Position{17, 3}, false},
		{"3", "", Position{0, 3}, false},
		{"", "17", Position{}, true},
		{"0", "17", Position{}, true},
		{"3", "x", Position{}, true},
		{"3", "-1", Position{}, true},
	} {
		if got, err := Parse(tc.revision, tc.epoch); got != tc.want || (err != nil) != tc.fails {
			t.Errorf("Parse(%q, %q) = %v, %v", tc.revision, tc.epoch, got, err)
		}
	}
}

// load takes the next document and says how applying it went.
func load(t *testing.T, f *Follower, want int64, err error) {
	t.Helper()
	d, _ := f.Take()
	if d.Revision != want {
		t.Fatalf("took revision %d, want %d", d.Revision, want)
	}
	if err != nil {
		f.Refused(d.Position, err)
	} else {
		f.Applied(d.Position)
	}
}

func TestFollower(t *testing.T) {
	bad := errors.New("no such file")
	var f Follower
	if _, ok := f.Peek(); ok || f.CanFallBack() {
		t.Error("an empty follower has a document")
	}
	f.Keep(doc(1, 2))
	if f.Offer(doc(1, 2)) || f.Offer(doc(1, 1)) || f.Offer(doc(0, 9)) {
		t.Error("took a document that is no newer")
	}
	if !f.Offer(doc(1, 3)) {
		t.Fatal("refused a newer document")
	}

	// A refused document gives way to the last good one, and stays seen.
	load(t, &f, 3, bad)
	if !f.CanFallBack() {
		t.Error("cannot fall back")
	}
	if r := f.Report(); r.Rejected.Revision != 3 || r.Failure != "no such file" || r.Applied.Revision != 0 {
		t.Errorf("report = %+v", r)
	}
	load(t, &f, 2, nil)
	if f.CanFallBack() || f.Seen().Revision != 3 || f.Offer(doc(1, 3)) {
		t.Error("the refused document is news again")
	}
	if r := f.Report(); r.Rejected.Revision != 3 || r.Applied.Revision != 2 {
		t.Errorf("report on the last good one = %+v", r)
	}
	// A failure to load again what runs says nothing about a revision.
	f.Take()
	if f.Refused(Position{}, bad) {
		t.Error("refused the document that runs")
	}

	// It is tried again on request, and works once the file is there.
	f.Retry()
	load(t, &f, 3, nil)
	if r := f.Report(); r != (Report{Applied: Position{1, 3}}) {
		t.Errorf("report = %+v", r)
	}

	// A newer one takes the place of a refused one, also for Retry.
	f.Offer(doc(1, 4))
	load(t, &f, 4, bad)
	f.Offer(doc(1, 5))
	f.Retry()
	load(t, &f, 5, nil)
	if r := f.Report(); r.Failure != "" {
		t.Errorf("report = %+v", r)
	}

	// Lower numbers of a later history.
	if !f.Offer(doc(2, 1)) {
		t.Error("a new history was ignored")
	}
}
