package control

import (
	"fmt"
	"strings"
	"testing"

	domain "github.com/luminyra/quay/internal/domain/control"
)

func TestDiff(t *testing.T) {
	if got := Diff("a", "b", []byte("x\ny\n"), []byte("x\ny\n")); got != "" {
		t.Errorf("equal documents differ: %q", got)
	}
	if got := Diff("a", "b", nil, nil); got != "" {
		t.Errorf("empty documents differ: %q", got)
	}
	got := Diff("a", "b", nil, []byte("one\ntwo\n"))
	if want := "--- a\n+++ b\n@@ -0,0 +1,2 @@\n+one\n+two\n"; got != want {
		t.Errorf("added:\n%s\nwant:\n%s", got, want)
	}
	got = Diff("a", "b", []byte("one\ntwo\n"), nil)
	if want := "--- a\n+++ b\n@@ -1,2 +0,0 @@\n-one\n-two\n"; got != want {
		t.Errorf("removed:\n%s\nwant:\n%s", got, want)
	}
	var a, b []string
	for i := range 30 {
		a = append(a, fmt.Sprint("line ", i))
	}
	b = append(b, a...)
	b[2] = "changed 2"
	b[25] = "changed 25"
	b = append(b[:10], b[11:]...)
	got = Diff("a", "b", []byte(strings.Join(a, "\n")), []byte(strings.Join(b, "\n")))
	want := `--- a
+++ b
@@ -1,6 +1,6 @@
 line 0
 line 1
-line 2
+changed 2
 line 3
 line 4
 line 5
@@ -8,7 +8,6 @@
 line 7
 line 8
 line 9
-line 10
 line 11
 line 12
 line 13
@@ -23,7 +22,7 @@
 line 22
 line 23
 line 24
-line 25
+changed 25
 line 26
 line 27
 line 28
`
	if got != want {
		t.Errorf("hunks:\n%s\nwant:\n%s", got, want)
	}
}

func TestDiffFarApart(t *testing.T) {
	var a, b []string
	for i := range domain.MaxEdits {
		a = append(a, fmt.Sprint("a", i))
		b = append(b, fmt.Sprint("b", i))
	}
	got := Diff("a", "b", []byte(strings.Join(a, "\n")), []byte(strings.Join(b, "\n")))
	if strings.Count(got, "\n-a") != domain.MaxEdits || strings.Count(got, "\n+b") != domain.MaxEdits {
		t.Errorf("far-apart documents are not one replaced by the other")
	}
}
