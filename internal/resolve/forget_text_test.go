package resolve

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// TestForgetTextDropsOneVersion: the version an edit replaced is let go by
// every cache keyed by a whole text, and the others are kept.
func TestForgetTextDropsOneVersion(t *testing.T) {
	// Not parallel: it reads the process's caches.
	version := func(n string) string { return strings.Repeat("x = f( a );\n", 50) + "// " + n }
	gone, kept := version("forget-gone"), version("forget-kept")

	for _, text := range []string{gone, kept} {
		lineStarts.of(text, parser.NewLineTable)
		declaredNames.of(text, declarationsIn)
		codeMemo.of(text, textCodeOf)
		braces.of(text, newBraceIndex)
		includePaths.of(text, func(string) []string { return nil })
		assignmentsOfText("A.cfc", text)
		assignmentsOfText("a.cfm", text)
	}

	ForgetText(gone)

	checkForgot(t, "lineStarts", lineStarts, gone, kept)
	checkForgot(t, "declaredNames", declaredNames, gone, kept)
	checkForgot(t, "codeMemo", codeMemo, gone, kept)
	checkForgot(t, "braces", braces, gone, kept)
	checkForgot(t, "includePaths", includePaths, gone, kept)
	checkForgot(t, "assignmentMemo component", assignmentMemo[0], gone, kept)
	checkForgot(t, "assignmentMemo template", assignmentMemo[1], gone, kept)
}

func checkForgot[T any](t *testing.T, name string, c *textCache[T], gone, kept string) {
	t.Helper()

	c.mu.Lock()
	defer c.mu.Unlock()

	sum, hasGone, hasKept := 0, false, false

	for i := range c.slots {
		sum += c.slots[i].bytes
		hasGone = hasGone || c.slots[i].set && c.slots[i].content == gone
		hasKept = hasKept || c.slots[i].set && c.slots[i].content == kept
	}

	if hasGone || !hasKept || sum != c.held {
		t.Errorf("%s: replaced version held %v, other held %v; counts %d bytes, holds %d", name, hasGone, hasKept, c.held, sum)
	}
}

// TestGroupEndsMatchesTheSearchPerBracket holds the one pass to the search it
// replaced, unbalanced brackets included.
func TestGroupEndsMatchesTheSearchPerBracket(t *testing.T) {
	pieces := []string{"(", ")", "{", "}", "[", "]", "a", ",", "function(", "){", "});", "\"(\""}
	rng := rand.New(rand.NewPCG(1, 2))

	for range 5000 {
		var b strings.Builder
		for range rng.IntN(30) {
			b.WriteString(pieces[rng.IntN(len(pieces))] + " ")
		}

		tokens := tokenize(b.String())
		ends := groupEnds(tokens)

		for i, tok := range tokens {
			want := 0

			switch tok.Kind {
			case parser.TokLParen:
				want = producerGroupEnd(tokens, i, parser.TokLParen, parser.TokRParen)
			case parser.TokLBrace:
				want = producerGroupEnd(tokens, i, parser.TokLBrace, parser.TokRBrace)
			default:
			}

			if int(ends[i]) != want {
				t.Fatalf("%q: token %d ends at %d, want %d", b.String(), i, ends[i], want)
			}
		}
	}
}
