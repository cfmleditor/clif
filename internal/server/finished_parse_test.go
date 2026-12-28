package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
)

// Typing on a line not finished yet must not parse the whole file at each key,
// and what is kept has to answer as a fresh parse does.
func TestAnUnfinishedLineKeepsItsParse(t *testing.T) {
	const page = `component {
	function first() {
		var née = new Author();
		var r = new Role();
		foo( née.
	}
	function second() {
		var née = new Role();
	}
}`

	s, doc, _ := calledWorkspace(t, append([][2]string{{"Page.cfc", page}}, calledFiles...))

	// What is before the dot of line once its receiver has been typed over.
	written := map[int]string{5: "née"}
	version := int32(1)

	ask := func(line int, typed string) []string {
		t.Helper()

		const indent = 2 + len("foo( ")

		version++

		_, err := s.handleDidChange(t.Context(), makeCall(t, "", map[string]any{
			"textDocument": map[string]any{"uri": doc, "version": version},
			"contentChanges": []any{map[string]any{"text": typed, "range": map[string]any{
				"start": map[string]any{"line": line - 1, "character": indent},
				"end":   map[string]any{"line": line - 1, "character": indent + len([]rune(written[line]))},
			}}},
		}))
		if err != nil {
			t.Fatal(err)
		}

		written[line] = typed
		content, _ := s.getDocument(doc)
		start := parser.PositionToOffset(content, line-1, indent)

		return s.callsOf(doc, content).receiverWhenFinished(start + len(typed)).Files
	}

	is := func(got []string, name string) bool {
		return len(got) == 1 && strings.HasSuffix(got[0], name)
	}

	// The first answers may index the files they lead to.
	for range 2 {
		if got := ask(5, "née"); !is(got, "Author.cfc") {
			t.Fatalf("got %v, want Author.cfc", got)
		}
	}

	kept := s.lastFinished

	for _, step := range []struct {
		line        int
		typed, want string
	}{
		{5, "r", "Role.cfc"},
		{5, "née", "Author.cfc"},
	} {
		if got := ask(step.line, step.typed); !is(got, step.want) {
			t.Errorf("%s on line %d: got %v, want %s", step.typed, step.line, got, step.want)
		}

		if s.lastFinished[asOpen].pr != kept[asOpen].pr || s.lastFinished[asClosed].pr != kept[asClosed].pr {
			t.Fatalf("%s on line %d parsed the file again", step.typed, step.line)
		}
	}

	s.invalidateResolver()

	if s.lastFinished[asOpen].pr != nil || s.lastFinished[asClosed].pr != nil {
		t.Error("the parse outlived the resolver that typed it")
	}
}

// An edit that may move where a function ends is parsed afresh.
func TestAFinishedParseIsNotEditedAcrossABrace(t *testing.T) {
	const page = "component {\n\tfunction f() {\n\t\tvar a = 1;\n\t}\n\tfunction g() {\n\t\tvar b = 1;\n\t}\n}"

	s, doc, _ := calledWorkspace(t, append([][2]string{{"Page.cfc", page}}, calledFiles...))

	names := func(content string) []string {
		var out []string

		_, pr := s.callsOf(doc, content).callIn(content, 2, 0, asOpen)
		for _, f := range pr.Funcs {
			out = append(out, f.Name)
		}

		return out
	}

	if got := names(page); !slices.Equal(got, []string{"f", "g"}) {
		t.Fatalf("got %v", got)
	}

	split := strings.Replace(page, "var a = 1;", "var a = 1; }\n\tfunction "+resolve.AnyMethod+"() {", 1)
	if got := names(split); !slices.Equal(got, []string{"f", resolve.AnyMethod, "g"}) {
		t.Errorf("got %v, want the function written between them too", got)
	}
}

// A string left open in a tag: the call in it is found after an edit too.
func TestAFinishedCallInAnOpenStringIsFound(t *testing.T) {
	// Cut down from a mailer of Masa's: the string runs on past the function.
	const page = "<cffunction \"\"\"\">\n<cfset x = \"#user.\n\"\"\"\">\n#\n</cffunction>\n\">"

	s, doc, _ := calledWorkspace(t, append([][2]string{{"Page.cfc", page}}, calledFiles...))
	at := strings.Index(page, "#user.") + len("#user.")

	for _, name := range []string{"user", "use", "user", "use", "user"} {
		at := at - len("user") + len(name)
		content := strings.Replace(page, "#user.", "#"+name+"."+resolve.AnyMethod+"()", 1)

		if call, _ := s.callsOf(doc, content).callIn(content, 1, at, asOpen); call == nil || call.Variable != name {
			t.Errorf("%s: got %+v", name, call)
		}
	}
}
