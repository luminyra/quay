package control

import (
	"fmt"
	"slices"
	"strings"
)

// Diff returns a unified diff from a to b, line by line, with three lines of
// context, or "" when they are equal. The headers name the two sides.
func Diff(nameA, nameB string, a, b []byte) string {
	x, y := lines(a), lines(b)
	ops := edits(x, y)
	const context = 3
	var out strings.Builder
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(i-context, 0)
		end := i
		// Extend the hunk while changes are no more than two contexts apart.
		for j := i; j < len(ops); j++ {
			if ops[j].kind != ' ' {
				end = j
				continue
			}
			if j-end > 2*context {
				break
			}
		}
		end = min(end+context+1, len(ops))
		if out.Len() == 0 {
			fmt.Fprintf(&out, "--- %s\n+++ %s\n", nameA, nameB)
		}
		ax, bx, an, bn := ops[start].a, ops[start].b, 0, 0
		for _, op := range ops[start:end] {
			if op.kind != '+' {
				an++
			}
			if op.kind != '-' {
				bn++
			}
		}
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", span(ax, an), span(bx, bn))
		for _, op := range ops[start:end] {
			out.WriteByte(op.kind)
			out.WriteString(op.line)
			out.WriteByte('\n')
		}
		i = end
	}
	return out.String()
}

func span(start, n int) string {
	if n == 0 {
		return fmt.Sprintf("%d,0", start)
	}
	return fmt.Sprintf("%d,%d", start+1, n)
}

func lines(data []byte) []string {
	s := strings.TrimSuffix(string(data), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

type edit struct {
	kind byte // ' ', '-' or '+'
	line string
	a, b int // lines of a and b before this one
}

// maxEdits bounds the search: two documents further apart are shown as one
// replaced the other.
const maxEdits = 2000

// edits is Myers' shortest edit script from x to y.
func edits(x, y []string) []edit {
	n, m := len(x), len(y)
	if n+m == 0 {
		return nil
	}
	limit := n + m
	v := make([]int, 2*limit+2)
	// trace[d] keeps v[k] for -d-1 <= k <= d+1, before round d.
	var trace [][]int
	for d := 0; d <= min(limit, maxEdits); d++ {
		lo, hi := max(limit-d-1, 0), min(limit+d+2, len(v))
		trace = append(trace, append([]int(nil), v[lo:hi]...))
		for k := -d; k <= d; k += 2 {
			var i int
			if k == -d || k != d && v[limit+k-1] < v[limit+k+1] {
				i = v[limit+k+1]
			} else {
				i = v[limit+k-1] + 1
			}
			j := i - k
			for i < n && j < m && x[i] == y[j] {
				i, j = i+1, j+1
			}
			v[limit+k] = i
			if i >= n && j >= m {
				return backtrack(x, y, trace, limit)
			}
		}
	}
	out := make([]edit, 0, n+m)
	for i, l := range x {
		out = append(out, edit{'-', l, i, 0})
	}
	for j, l := range y {
		out = append(out, edit{'+', l, n, j})
	}
	return out
}

func backtrack(x, y []string, trace [][]int, limit int) []edit {
	i, j := len(x), len(y)
	var out []edit
	for d, t := range slices.Backward(trace) {
		lo := max(limit-d-1, 0)
		at := func(k int) int { return t[limit+k-lo] }
		k := i - j
		var pk int
		if k == -d || k != d && at(k-1) < at(k+1) {
			pk = k + 1
		} else {
			pk = k - 1
		}
		pi := at(pk)
		pj := pi - pk
		if d == 0 {
			pi, pj = 0, 0
		}
		for i > pi && j > pj {
			i, j = i-1, j-1
			out = append(out, edit{' ', x[i], i, j})
		}
		if d == 0 {
			break
		}
		if i == pi {
			j--
			out = append(out, edit{'+', y[j], i, j})
		} else {
			i--
			out = append(out, edit{'-', x[i], i, j})
		}
		i, j = pi, pj
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}
