package resolve

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestClosureSyntaxIsRememberedForOneText: the answer kept for a file is for
// its text, so an edit that adds or removes its only closure is seen.
func TestClosureSyntaxIsRememberedForOneText(t *testing.T) {
	r := &Resolver{FS: vfs.OS{}, Index: index.New()}

	for _, step := range []struct {
		text string
		want bool
	}{
		{"x = 1;", false},
		{"x = 1;", false},
		{"x = () => { fn(); };", true},
		{"x = FUNCTION (a) { fn(); };", true},
		{"x = 1;", false},
	} {
		if got := r.mayHoldClosure(&parser.ParseResult{URI: "file:///app/A.cfc", Content: step.text}); got != step.want {
			t.Errorf("%q: %v, want %v", step.text, got, step.want)
		}
	}
}

// TestNoClosureIsMissedByTheSyntaxCheck: a file the check says has no closure
// is never tokenized to look for one, so the check may not miss one the search
// finds, however it is spaced or commented.
func TestNoClosureIsMissedByTheSyntaxCheck(t *testing.T) {
	r := &Resolver{FS: vfs.OS{}, Index: index.New()}
	pieces := []string{
		"function", "FUNCTION", "(", ")", "{", "}", "=", ">", "=>", "a", "b", ",", " ", "\n", "\t", "\r\n",
		"/* c */", "// c\n", "<!--- c --->", "\x00", "\f", "\u00a0", "\\", "@", "\"", "'", "#", ";", "<cfscript>", "</cfscript>", "function(){}", "()=>{}",
	}
	rng := rand.New(rand.NewPCG(1, 2))
	found := 0

	for range 60000 {
		var b strings.Builder

		b.WriteString([]string{"", "component { x = ", "<cfscript>"}[rng.IntN(3)])

		for range 3 + rng.IntN(14) {
			b.WriteString(pieces[rng.IntN(len(pieces))])
		}

		pr := &parser.ParseResult{URI: "file:///app/A.cfc", Content: b.String()}
		if len(r.findClosures(pr, tokenize(pr.Content))) == 0 {
			continue
		}

		found++

		if !hasClosureSyntax(pr.Content) {
			t.Fatalf("a closure in %q was missed", pr.Content)
		}
	}

	if found < 1000 {
		t.Errorf("only %d texts held a closure; the test no longer tests the check", found)
	}

	for _, text := range []string{"component { public any function f(a) { if (a == 1) { x = 2; } } }", "<cffunction name=\"f\"><cfset x = 1></cffunction>"} {
		if hasClosureSyntax(text) {
			t.Errorf("%q has no closure", text)
		}
	}
}
