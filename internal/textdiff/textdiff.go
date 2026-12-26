// Package textdiff computes the minimal set of line replacements turning one
// sequence of lines into another.
//
// It exists for range formatting, which has to answer "which lines did the
// formatter actually change, and what did each become". The whole document is
// formatted — that is the only way the result can be guaranteed identical to
// what format-on-save would produce — and this then says which parts of the
// result belong to the lines the user selected.
package textdiff

// Hunk replaces A[AStart:AEnd] with B[BStart:BEnd]. Both ranges are half-open,
// and either may be empty: an empty A range is an insertion before AStart, an
// empty B range a deletion.
type Hunk struct {
	AStart, AEnd int
	BStart, BEnd int
}

// Hunks returns the replacements that turn a into b, in order, none of them
// overlapping and none of them empty on both sides.
//
// The comparison is by exact string equality, so a caller that wants two lines
// treated as "the same line" — range formatting keys lines by their trimmed
// text, since a reindented line is still that line — normalises before calling
// and keeps the raw text alongside.
func Hunks(a, b []string) []Hunk {
	d := differ{a: a, b: b}
	d.diff(0, len(a), 0, len(b))

	return d.hunks
}

// differ is Myers' greedy shortest-edit-script algorithm in its linear-space
// form: a search from both ends finds a point the path passes through, and each
// side of it is a smaller problem. The plain form keeps the frontier of every
// edit distance to walk the path back, and formatting changes thousands of
// lines of a large file: a 10,000-line component took 3.8GB.
type differ struct {
	a, b  []string
	hunks []Hunk
	// fwd and bwd are the frontiers of the two searches, by diagonal. Every
	// search writes what it reads first, so they are shared.
	fwd, bwd []int
}

// diff adds the hunks that turn a[aLo:aHi] into b[bLo:bHi].
func (d *differ) diff(aLo, aHi, bLo, bHi int) {
	// Formatting typically leaves the head and tail of a document alone, so
	// this keeps the search to the region that was edited.
	for aLo < aHi && bLo < bHi && d.a[aLo] == d.b[bLo] {
		aLo++
		bLo++
	}

	for aHi > aLo && bHi > bLo && d.a[aHi-1] == d.b[bHi-1] {
		aHi--
		bHi--
	}

	switch {
	case aLo == aHi && bLo == bHi:
	case aLo == aHi || bLo == bHi:
		d.add(Hunk{AStart: aLo, AEnd: aHi, BStart: bLo, BEnd: bHi})
	default:
		x, y := d.middle(d.a[aLo:aHi], d.b[bLo:bHi])
		if x+y == 0 || x+y == aHi-aLo+bHi-bLo {
			// Not expected, and splitting there would never end.
			d.add(Hunk{AStart: aLo, AEnd: aHi, BStart: bLo, BEnd: bHi})

			return
		}

		d.diff(aLo, aLo+x, bLo, bLo+y)
		d.diff(aLo+x, aHi, bLo+y, bHi)
	}
}

// add appends h, joined to the hunk before it if they touch.
func (d *differ) add(h Hunk) {
	if len(d.hunks) > 0 {
		last := &d.hunks[len(d.hunks)-1]
		if last.AEnd == h.AStart && last.BEnd == h.BStart {
			last.AEnd, last.BEnd = h.AEnd, h.BEnd

			return
		}
	}

	d.hunks = append(d.hunks, h)
}

// middle returns a point on a shortest path from a to b, which are neither
// empty nor alike at either end. Two edits at least separate them, so the point
// is neither the start nor the end and both sides of it are smaller.
func (d *differ) middle(a, b []string) (x, y int) {
	n, m := len(a), len(b)
	delta := n - m
	offset := (n+m+1)/2 + 1

	if need := 2*offset + 1; len(d.fwd) < need {
		d.fwd, d.bwd = make([]int, need), make([]int, need)
	}

	// The backward search counts from the end: bwd[k] is how much of a is
	// consumed on the diagonal k away from the last one.
	fwd, bwd := d.fwd, d.bwd
	fwd[offset+1], bwd[offset+1] = 0, 0

	for dist := range offset {
		// Diagonals that do not cross the grid are left out.
		lo, hi := -dist+2*max(0, dist-m), dist-2*max(0, dist-n)

		for k := lo; k <= hi; k += 2 {
			x = furthest(fwd, offset, k, dist, n, m)

			y = x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}

			fwd[offset+k] = x

			// The searches meet here when the distance is odd. The backward
			// one has done one step fewer.
			back, was := delta-k, dist-1
			if delta%2 != 0 && back >= -min(was, m) && back <= min(was, n) && x+bwd[offset+back] >= n {
				return x, y
			}
		}

		for k := lo; k <= hi; k += 2 {
			x = furthest(bwd, offset, k, dist, n, m)

			y = x - k
			for x < n && y < m && a[n-1-x] == b[m-1-y] {
				x++
				y++
			}

			bwd[offset+k] = x

			ahead := delta - k
			if delta%2 == 0 && ahead >= lo && ahead <= hi && x+fwd[offset+ahead] >= n {
				return n - x, m - y
			}
		}
	}

	// Unreachable: the searches meet within half of n+m edits.
	return n, 0
}

// furthest is where a search at the given distance arrives on diagonal k, one
// edit on from the better of its two neighbours, and inside the n by m grid.
func furthest(frontier []int, offset, k, dist, n, m int) int {
	var x int

	switch {
	case k == -dist || k == -m:
		x = frontier[offset+k+1] // an insertion from b
	case k == dist || k == n || frontier[offset+k-1] >= frontier[offset+k+1]:
		x = frontier[offset+k-1] + 1 // a deletion from a
	default:
		x = frontier[offset+k+1]
	}

	return min(x, n, m+k)
}
