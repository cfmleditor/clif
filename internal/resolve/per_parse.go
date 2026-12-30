package resolve

import (
	"iter"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/parser"
)

// What is here is asked for at every call site of a file. Worked out from the
// top each time, it made a report quadratic in the length of one function: a
// 6,000-line function of calls took ten times as long as one of 1,500 lines.
// Each is worked out once per parse instead (parser.ParseResult.Memo).

// assignmentsNaming are the positions in pr.Assignments, in order, of those
// that write name, bare or after local. or variables., whether as their target
// or as the literal of a tag's attribute (name="x"). It is every assignment a
// reader of the name can want, and each reader still applies its own rule.
func assignmentsNaming(pr *parser.ParseResult, name string) []int {
	index, _ := pr.Memo("resolve.assignmentNames", func() any {
		as := pr.Assignments()
		index := map[string][]int{}

		for i := range as {
			a := &as[i]
			target := assignmentKey(a.Target)
			index[target] = append(index[target], i)

			if a.Op == parser.AssignAttribute && a.HasLiteral {
				if literal := assignmentKey(a.Literal); literal != target {
					index[literal] = append(index[literal], i)
				}
			}
		}

		return index
	}).(map[string][]int)

	return index[strings.ToLower(name)]
}

// assignmentKey is target in lower case, without a local. or variables. scope.
func assignmentKey(target string) string {
	if scope, rest, ok := strings.Cut(target, "."); ok && (strings.EqualFold(scope, "local") || strings.EqualFold(scope, "variables")) {
		target = rest
	}

	return strings.ToLower(target)
}

// lastAssignmentNamed is lastAssignmentTo over pr's own assignments, reading
// only those that write name.
func lastAssignmentNamed(pr *parser.ParseResult, name string, start, header int) (*parser.Assignment, string, bool) {
	start = max(start, 0)
	as := pr.Assignments()
	before := sort.Search(len(as), func(i int) bool { return as[i].Line >= header })

	naming := assignmentsNaming(pr, name)
	n, _ := slices.BinarySearch(naming, before)

	for _, i := range slices.Backward(naming[:n]) {
		a := &as[i]
		if a.Line < start {
			break
		}

		if assignsName(a, pr.Content, name) {
			return assignmentValue(a, pr.Content, header)
		}
	}

	return nil, "", false
}

// followsStatement reports whether what stands before offset at of pr's
// content, comments aside, ends a statement, reading from offset
// start: whether a statement there is not the body of a condition that has no
// braces.
func followsStatement(pr *parser.ParseResult, start, at int) bool {
	trail, _ := pr.Memo("resolve.tokenTrail."+strconv.Itoa(start), func() any {
		return &tokenTrail{sc: parser.NewScriptScanner(pr.Content[start:])}
	}).(*tokenTrail)

	return trail.follows(at - start)
}

// tokenTrail is the tokens of a text, read only as far as has been asked.
type tokenTrail struct {
	mu     sync.Mutex
	sc     *parser.Scanner
	tokens []parser.Token
	done   bool
}

// follows reports whether a statement ends just before the token at offset at:
// at a brace, a semicolon, or a line break.
func (t *tokenTrail) follows(at int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	for !t.done && (len(t.tokens) == 0 || t.tokens[len(t.tokens)-1].Offset < at) {
		next := t.sc.NextSkipComments()
		if next.Kind == parser.TokEOF {
			t.done = true

			break
		}

		t.tokens = append(t.tokens, next)
	}

	i, _ := slices.BinarySearchFunc(t.tokens, at, func(tok parser.Token, at int) int { return tok.Offset - at })
	if i == 0 {
		return false
	}

	switch t.tokens[i-1].Kind {
	case parser.TokLBrace, parser.TokRBrace, parser.TokSemicolon:
		return true
	default:
		return startsStatement(t.tokens, i)
	}
}

// indexRefsOver is how many refs a scope holds before they are indexed by name
// rather than compared one by one.
const indexRefsOver = 32

// refsNaming yields, in order, the refs of pr's scope number scope that are for
// name. Every call in a function asks, so in a long one comparing all its refs
// each time grows with the square of its length. The index holds positions, and
// a ref's name never changes in place, so it stays right as refs are typed.
func refsNaming(pr *parser.ParseResult, scope int, refs []parser.ComponentRef, name string) iter.Seq[*parser.ComponentRef] {
	return func(yield func(*parser.ComponentRef) bool) {
		if len(refs) <= indexRefsOver {
			for i := range refs {
				if strings.EqualFold(refs[i].Variable, name) && !yield(&refs[i]) {
					return
				}
			}

			return
		}

		key := "resolve.scopeRefs." + strconv.Itoa(scope) + "." + strconv.Itoa(len(refs))

		byName, _ := pr.Memo(key, func() any {
			index := make(map[string][]int, len(refs))

			for i := range refs {
				lower := strings.ToLower(refs[i].Variable)
				index[lower] = append(index[lower], i)
			}

			return index
		}).(map[string][]int)

		for _, i := range byName[strings.ToLower(name)] {
			if !yield(&refs[i]) {
				return
			}
		}
	}
}
