package server

import (
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// What an inherited function returns is read through the component the file
// extends now, not the one it extended before the edit.
func TestTypesFollowAnEditedExtends(t *testing.T) {
	const page = "component extends=\"One\" {\n\tfunction go() {\n\t\tvar r = make();\n\t\tr.run( 1 );\n\t}\n}"

	s, doc, at := calledWorkspace(t, [][2]string{
		{"Page.cfc", page},
		{"One.cfc", "component { function make() { return new Red(); } }"},
		{"Two.cfc", "component { function make() { return new Blue(); } }"},
		{"Red.cfc", "component { function run( red ) {} }"},
		{"Blue.cfc", "component { function run( blue ) {} }"},
	})
	waitForOpenCacheBuild(t, s, doc)

	for _, step := range []struct{ from, to, want string }{
		{"", "", "any red"},
		{` extends="One"`, ` extends="Two"`, "any blue"},
		{` extends="Two"`, "", ""},
		{"component", `component extends="One"`, "any red"},
	} {
		if step.from != step.to {
			content, _ := s.getDocument(doc)
			i := strings.Index(content, step.from)
			typeOver(t, s, doc, 0, i, i+len(step.from), step.to)
		}

		out, err := s.handleHover(t.Context(), at("r.r|un"))
		if err != nil {
			t.Fatal(err)
		}

		got := ""
		if h, _ := out.(*protocol.Hover); h != nil {
			got = hoverText(h)
		}

		if step.want == "" && got != "" || !strings.Contains(got, step.want) {
			t.Errorf("after %q became %q: hover is %q, want %q", step.from, step.to, got, step.want)
		}
	}
}
