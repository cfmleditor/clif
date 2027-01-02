package parser

import (
	"strings"
	"testing"
)

func TestRound5_EnclosingRegionSelectsLuceeTagIsland(t *testing.T) {
	t.Parallel()

	src := "component {\nfunction f() {\n```<cfset svc = getInstance(\"UserService\")>```\n}\n}\n"

	at := strings.Index(src, "UserService")
	if at < 0 {
		t.Fatal("missing needle")
	}

	reg, ok := EnclosingRegion(src, at)
	if !ok {
		t.Fatal("EnclosingRegion returned false")
	}

	if reg.Kind != RegionTag {
		t.Fatalf("EnclosingRegion inside tag island returned kind %v, want RegionTag", reg.Kind)
	}

	if !strings.Contains(reg.Text, "UserService") {
		t.Fatalf("EnclosingRegion text %q does not contain UserService", reg.Text)
	}
}

func TestRound5_IsArgumentCursorTrueOnStructShorthand(t *testing.T) {
	t.Parallel()

	src := "component {\nfunction f(x) {\nvar s = { x };\nreturn s;\n}\n}\n"
	spans := Parse("file:///test.cfc", src).FunctionSpans()

	at := strings.Index(src, "{ x }") + 2
	if !IsArgumentCursor(src, spans, &spans[0], at, "x") {
		t.Fatal("IsArgumentCursor should be true on struct shorthand { x } so rename refusal diagnostic is surfaced")
	}
}
