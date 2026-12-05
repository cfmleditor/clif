package cfdebug

import (
	"slices"
	"sort"
	"strconv"
	"strings"
)

// smap is the part of a JSR-45 source map (a class's SourceDebugExtension)
// the debugger needs: the primary source file and how its lines map to the
// class's Java lines.
type smap struct {
	files   map[int]string
	primary string
	lines   []smapLine
	maxEnd  []int64 // prefix max of exclusive output line end for O(log S) overlapping search
	pfile   int
	sorted  bool
}

// smapLine is one *L entry: input lines in..in+rep-1 of file map to output
// lines starting at out, inc output lines each.
type smapLine struct{ file, in, rep, out, inc int }

func parseSMAP(text string) *smap {
	sm := &smap{files: map[int]string{}}
	rows := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	section := ""
	curFile := 0

	for i := 0; i < len(rows); i++ {
		r := strings.TrimSpace(rows[i])

		if strings.HasPrefix(r, "*") {
			section = strings.Fields(r)[0]

			continue
		}

		switch section {
		case "*F":
			i = sm.parseFile(rows, i)
		case "*L":
			if ln, ok := parseSMAPLine(r, curFile); ok {
				curFile = ln.file
				sm.lines = append(sm.lines, ln)
			}
		}
	}

	if len(sm.lines) == 0 {
		return nil
	}

	sm.pfile = sm.lines[0].file
	sm.primary = sm.files[sm.pfile]

	// Retain only primary-file entries with positive repeat counts and sort by
	// output line so inputLine can binary-search in O(log S).
	primary := sm.lines[:0]
	for _, l := range sm.lines {
		if l.file == sm.pfile && l.rep > 0 {
			primary = append(primary, l)
		}
	}

	slices.SortStableFunc(primary, func(a, b smapLine) int {
		if a.out != b.out {
			return a.out - b.out
		}

		return 0
	})

	sm.lines = primary
	sm.maxEnd = make([]int64, len(primary))

	var hi int64

	for i, l := range primary {
		end := int64(l.out) + 1
		if l.inc > 0 {
			end = int64(l.out) + int64(l.rep)*int64(l.inc)
		}

		if end > hi {
			hi = end
		}

		sm.maxEnd[i] = hi
	}

	sm.sorted = true

	return sm
}

// parseFile reads a "*F" entry, "id name" or "+ id name" followed by the
// file's path, and returns the index of the last row it used.
func (sm *smap) parseFile(rows []string, i int) int {
	r := strings.TrimSpace(rows[i])
	withPath := strings.HasPrefix(r, "+")

	f := strings.Fields(strings.TrimPrefix(r, "+"))
	if len(f) < 2 {
		return i
	}

	id, err := strconv.Atoi(f[0])
	if err != nil {
		return i
	}

	name := strings.Join(f[1:], " ")

	if withPath && i+1 < len(rows) {
		i++
		name = strings.TrimSpace(rows[i])
	}

	sm.files[id] = name

	return i
}

// parseSMAPLine reads "in[#file][,rep]:out[,inc]".
func parseSMAPLine(r string, curFile int) (smapLine, bool) {
	in, out, ok := strings.Cut(r, ":")
	if !ok {
		return smapLine{}, false
	}

	ln := smapLine{file: curFile, rep: 1, inc: 1}

	if start, rest, found := strings.Cut(in, "#"); found {
		fid, rep, hasRep := strings.Cut(rest, ",")
		ln.file, _ = strconv.Atoi(fid)

		in = start
		if hasRep {
			in += "," + rep
		}
	}

	first, rep, hasRep := strings.Cut(in, ",")
	ln.in, _ = strconv.Atoi(first)

	if hasRep {
		ln.rep, _ = strconv.Atoi(rep)
	}

	start, inc, hasInc := strings.Cut(out, ",")
	ln.out, _ = strconv.Atoi(start)

	if hasInc {
		ln.inc, _ = strconv.Atoi(inc)
	}

	return ln, ln.in > 0 && ln.out > 0
}

// inputLine maps an output (Java) line back to a line of the primary file.
func (sm *smap) inputLine(out int) int {
	if !sm.sorted {
		for _, l := range sm.lines {
			if l.file != sm.pfile || l.rep <= 0 {
				continue
			}

			if line := matchSMAPLine(l, out); line > 0 {
				return line
			}
		}

		return 0
	}

	// Binary search for the last entry with l.out <= out.
	idx := sort.Search(len(sm.lines), func(i int) bool {
		return sm.lines[i].out > out
	})

	// Walk backwards from idx-1 while any earlier range could still cover out.
	for i := idx - 1; i >= 0; i-- {
		if sm.maxEnd[i] <= int64(out) {
			break
		}

		if line := matchSMAPLine(sm.lines[i], out); line > 0 {
			return line
		}
	}

	return 0
}

func matchSMAPLine(l smapLine, out int) int {
	if l.inc <= 0 {
		if out == l.out {
			return l.in
		}

		return 0
	}

	if out >= l.out && int64(out-l.out) < int64(l.rep)*int64(l.inc) {
		return l.in + (out-l.out)/l.inc
	}

	return 0
}
