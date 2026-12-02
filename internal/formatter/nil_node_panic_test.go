package formatter

import (
	"testing"

	"github.com/cfmleditor/clif/internal/language"
)

func TestNilNodesDoNotPanic(t *testing.T) {
	f := &Formatter{opts: DefaultOptions()}
	first := true

	f.formatQueryNode(nil, &first)

	if got := f.closureBody(nil); got != "" {
		t.Fatalf("closureBody(nil) = %q, want empty", got)
	}

	cases := []struct {
		name string
		src  string
		lang language.Grammar
	}{
		{
			name: "incomplete cfquery assignment",
			src:  `<cfquery name="q">SELECT * FROM t WHERE a =</cfquery>`,
			lang: language.CFML,
		},
		{
			name: "incomplete cfquery alias",
			src:  `<cfquery name="q">SELECT u. FROM users u</cfquery>`,
			lang: language.CFML,
		},
		{
			name: "function expression missing body",
			src:  `component { function f() { x = function(); } }`,
			lang: language.CFScript,
		},
		{
			name: "broken update expression",
			src:  `component { function f() { ++; } }`,
			lang: language.CFScript,
		},
	}

	opts := DefaultOptions()

	for _, tc := range cases {
		t.Run(tc.name, func(_ *testing.T) {
			tree := language.Parse(tc.lang, []byte(tc.src), nil)
			defer tree.Close()

			_, _ = Format([]byte(tc.src), tree, &opts)
		})
	}
}
