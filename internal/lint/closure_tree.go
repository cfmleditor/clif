package lint

import (
	"cmp"
	"slices"
	"sort"
)

// closureTree is the closures of a file and how they nest. A name declared in
// a callback is the callback's own: the function it is written in and that
// function's other callbacks do not see it, and the callbacks inside it do.
//
// A closure is named by its index; -1 is outside every one of them.
type closureTree struct {
	bodies  [][2]int // by where they start
	parents []int
}

// newClosureTree reads the bodies of a file's closures, which nest or lie
// apart but never cross.
func newClosureTree(bodies [][2]int) *closureTree {
	t := &closureTree{bodies: slices.Clone(bodies), parents: make([]int, len(bodies))}
	slices.SortFunc(t.bodies, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })

	for i := range t.bodies {
		p := i - 1
		for p >= 0 && t.bodies[p][1] < t.bodies[i][0] {
			p = t.parents[p]
		}

		t.parents[i] = p
	}

	return t
}

// at is the innermost closure holding offset. A nil tree has none.
func (t *closureTree) at(offset int) int {
	if t == nil {
		return -1
	}

	i := sort.Search(len(t.bodies), func(i int) bool { return t.bodies[i][0] >= offset }) - 1
	for i >= 0 && t.bodies[i][1] <= offset {
		i = t.parents[i]
	}

	return i
}

type scopedName struct {
	name    string
	closure int
}

// scopedNames is a set of lowercased names, each in the closure it belongs to.
// One set holds declarations (declare, declaredAt) or uses (use, usedIn).
type scopedNames struct {
	closures *closureTree
	names    map[scopedName]bool
}

func newScopedNames(closures *closureTree) scopedNames {
	return scopedNames{closures: closures, names: map[scopedName]bool{}}
}

// declare records that name is declared at offset.
func (s *scopedNames) declare(name string, offset int) {
	s.names[scopedName{name, s.closures.at(offset)}] = true
}

// declaredAt reports whether a declaration of name is in sight at offset: in
// the closure there, or one around it, or the function itself.
func (s *scopedNames) declaredAt(name string, offset int) bool {
	for c := s.closures.at(offset); c >= 0; c = s.closures.parents[c] {
		if s.names[scopedName{name, c}] {
			return true
		}
	}

	return s.names[scopedName{name, -1}]
}

// use records a use of name at offset, in the closure there and all those
// around it.
func (s *scopedNames) use(name string, offset int) {
	for c := s.closures.at(offset); c >= 0; c = s.closures.parents[c] {
		s.names[scopedName{name, c}] = true
	}

	s.names[scopedName{name, -1}] = true
}

// usedIn reports whether name is used where a declaration of it at offset is
// in sight.
func (s *scopedNames) usedIn(name string, offset int) bool {
	return s.names[scopedName{name, s.closures.at(offset)}]
}

// anywhere reports whether name is used at all.
func (s *scopedNames) anywhere(name string) bool {
	return s.names[scopedName{name, -1}]
}
