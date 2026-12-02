package parser

import (
	"strings"
	"testing"
)

func TestOpenBracelessBodyDoesNotHangAtEOF(t *testing.T) {
	// Unclosed paren at EOF on the same line as a braceless `if` body used to
	// spin forever in openBracelessBody because TokEOF was gated on depth <= 0.
	src := "component { function f() { if (a) x("

	pr := ParseWithOptions(testURI, src, &ParseOptions{ExtractCalls: true})
	if pr == nil {
		t.Fatal("expected non-nil ParseResult")
	}
}

func TestTryExtendChainDoesNotBlowUpOnNestedClosures(t *testing.T) {
	// Nested closures with unresolved dotted-call assignments used to trigger
	// O(2^D) double-parsing in tryExtendChain when any componentResolver was
	// configured. Depth 28 would execute ~2^28 passes before the fix.
	const depth = 28

	var b strings.Builder
	b.WriteString("component { function f() {\n")

	for range depth {
		b.WriteString("var x = a.b(function() {\n")
	}

	b.WriteString("return 1;\n")

	for range depth {
		b.WriteString("});\n")
	}

	b.WriteString("} }\n")

	resolvers := []Resolver{{Match: `getBean("$1")`, Resolve: "models.$1", Prefix: "getBean"}}

	pr := ParseWithOptions(testURI, b.String(), &ParseOptions{Resolvers: resolvers, ExtractCalls: true})
	if pr == nil {
		t.Fatal("expected non-nil ParseResult")
	}
}
