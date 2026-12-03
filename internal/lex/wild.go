package lex

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Wild matches text against literal pieces with a run of characters between
// each two, ignoring case in the pieces: the matcher behind a configuration's
// `get$1Service` and the spelled names of interception points and templates,
// which a regular expression of QuoteMeta and a wildcard once matched.
//
// A run is made of whole characters that Accept takes, Least of them at the
// fewest, and the shortest that lets the rest match is taken first. EndAnchored
// makes the last piece end the text; otherwise what follows it is left alone.
type Wild struct {
	// Accept reports whether a character whose first byte is c may stand in a
	// run.
	Accept      func(c byte) bool
	Least       int // 0 or 1
	EndAnchored bool
}

// WildMemo remembers the (piece, position) pairs that failed, for one text: a
// piece that cannot be matched from a position cannot be from it by any other
// route either, so the search is bounded by pieces times positions where
// trying every split of the runs between many wildcards is exponential. Its
// zero value is ready, and it is only used for a pattern with two wildcards or
// more; the map is made on the first failure. One WildMemo serves every start
// of one text.
type WildMemo struct {
	failed  map[[2]int]bool
	noMatch map[int]int    // piece -> earliest offset where pieces[piece] does not occur
	deadRun map[int][2]int // piece -> [minEnd, runEnd] where no match of pieces[piece+1:] exists
}

func (m *WildMemo) has(piece, pos int) bool { return m != nil && m.failed[[2]int{piece, pos}] }

func (m *WildMemo) add(piece, pos int) {
	if m == nil {
		return
	}

	if m.failed == nil {
		m.failed = map[[2]int]bool{}
	}

	m.failed[[2]int{piece, pos}] = true
}

func (m *WildMemo) isAbsentFrom(piece, from int) bool {
	if m == nil || m.noMatch == nil {
		return false
	}

	at, ok := m.noMatch[piece]

	return ok && from >= at
}

func (m *WildMemo) markAbsentFrom(piece, from int) {
	if m == nil {
		return
	}

	if m.noMatch == nil {
		m.noMatch = map[int]int{}
	}

	if prev, ok := m.noMatch[piece]; !ok || from < prev {
		m.noMatch[piece] = from
	}
}

func (m *WildMemo) inDeadRun(piece, minEnd int) bool {
	if m == nil || m.deadRun == nil {
		return false
	}

	span, ok := m.deadRun[piece]

	return ok && minEnd >= span[0] && minEnd <= span[1]
}

func (m *WildMemo) markDeadRun(piece, minEnd, runEnd int) {
	if m == nil {
		return
	}

	if m.deadRun == nil {
		m.deadRun = map[int][2]int{}
	}

	m.deadRun[piece] = [2]int{minEnd, runEnd}
}

// MatchAt reports whether s matches pieces with pieces[0] at pos, and the runs
// the wildcards took as [start, end) offsets of s, when capture is set. memo
// is shared across the calls for one text; it may be nil.
func (w Wild) MatchAt(s string, pieces []string, pos int, memo *WildMemo, capture bool) (runs [][2]int, ok bool) {
	if len(pieces) <= 1 {
		memo = nil
	}

	return w.from(s, pieces, 0, pos, memo, capture, nil)
}

func (w Wild) from(s string, pieces []string, piece, pos int, memo *WildMemo, capture bool, runs [][2]int) ([][2]int, bool) {
	lit := pieces[piece]
	if pos+len(lit) > len(s) || !strings.EqualFold(s[pos:pos+len(lit)], lit) || memo.has(piece, pos) {
		return nil, false
	}

	end := pos + len(lit)
	if piece == len(pieces)-1 {
		return runs, !w.EndAnchored || end == len(s)
	}

	nextLit := pieces[piece+1]
	if nextLit != "" {
		if isASCII(nextLit) {
			return w.fromJumping(s, pieces, piece, pos, end, nextLit, memo, capture, runs)
		}
	} else if piece+1 == len(pieces)-1 {
		// Empty next piece: if it is also the last piece, we can resolve in one pass.
		return w.matchTrailingWild(s, piece, pos, end, memo, capture, runs)
	}

	for run := 0; ; {
		if run >= w.Least {
			next := runs
			if capture {
				next = slices.Concat(runs, [][2]int{{end, end + run}})
			}

			if got, ok := w.from(s, pieces, piece+1, end+run, memo, capture, next); ok {
				return got, true
			}
		}

		if end+run >= len(s) || !w.Accept(s[end+run]) {
			memo.add(piece, pos)

			return nil, false
		}

		_, width := utf8.DecodeRuneInString(s[end+run:])
		run += width
	}
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}

	return true
}

func (w Wild) matchTrailingWild(s string, piece, pos, end int, memo *WildMemo, capture bool, runs [][2]int) ([][2]int, bool) {
	run := 0
	for run < w.Least {
		if end+run >= len(s) || !w.Accept(s[end+run]) {
			memo.add(piece, pos)

			return nil, false
		}

		_, width := utf8.DecodeRuneInString(s[end+run:])
		run += width
	}

	if w.EndAnchored {
		for end+run < len(s) {
			if !w.Accept(s[end+run]) {
				memo.add(piece, pos)

				return nil, false
			}

			_, width := utf8.DecodeRuneInString(s[end+run:])
			run += width
		}
	}

	if capture {
		runs = slices.Concat(runs, [][2]int{{end, end + run}})
	}

	return runs, true
}

// fromJumping jumps directly to candidate occurrences of non-empty nextLit via
// IndexFoldFrom within the Accept-valid run starting at end, avoiding O(N^2)
// rune-by-rune retries on non-matching inputs.
func (w Wild) fromJumping(s string, pieces []string, piece, pos, end int, nextLit string, memo *WildMemo, capture bool, runs [][2]int) ([][2]int, bool) {
	minEnd := end
	for minEnd-end < w.Least {
		if minEnd >= len(s) || !w.Accept(s[minEnd]) {
			memo.add(piece, pos)

			return nil, false
		}

		_, width := utf8.DecodeRuneInString(s[minEnd:])
		minEnd += width
	}

	if memo.isAbsentFrom(piece+1, minEnd) || memo.inDeadRun(piece, minEnd) {
		memo.add(piece, pos)

		return nil, false
	}

	validEnd := minEnd
	searchFrom := minEnd

	for searchFrom+len(nextLit) <= len(s) {
		cand := IndexFoldFrom(s, nextLit, searchFrom)
		if cand < 0 {
			memo.markAbsentFrom(piece+1, searchFrom)

			break
		}

		// Verify all runes in [validEnd, cand) satisfy Accept and land on cand.
		for validEnd < cand {
			if !w.Accept(s[validEnd]) {
				memo.markDeadRun(piece, minEnd, validEnd)
				memo.add(piece, pos)

				return nil, false
			}

			_, width := utf8.DecodeRuneInString(s[validEnd:])
			validEnd += width
		}

		if validEnd == cand {
			next := runs
			if capture {
				next = slices.Concat(runs, [][2]int{{end, cand}})
			}

			if got, ok := w.from(s, pieces, piece+1, cand, memo, capture, next); ok {
				return got, true
			}
		}

		searchFrom = cand + 1
	}

	memo.markDeadRun(piece, minEnd, len(s))
	memo.add(piece, pos)

	return nil, false
}
