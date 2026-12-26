package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
)

// memberLabelsAt is what completion offers at the | of body, which is the body
// of a function of a component that extends Base, beside a component User.
func memberLabelsAt(t *testing.T, name, body string) []string {
	t.Helper()

	dir := t.TempDir()
	for file, text := range map[string]string{
		"User.cfc": "component {\n\tfunction save() {}\n\tUser function parent() { return new User(); }\n}\n",
		"Base.cfc": "component {\n\tthis.shared = 1;\n\tprivate function inherited() {}\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return completionLabelsAt(t, fileuri.To(filepath.Join(dir, name)), body)
}

func inComponent(body string) string {
	return "component extends=\"Base\" {\n\tvariables.count = 1;\n\tprivate function own() {}\n\tfunction f( User given ) {\n" +
		"\t\tvar user = new User();\n\t\tvar users = [ new User() ];\n\t\t" + body + "\n\t\tvar after = 1;\n\t}\n}\n"
}

// A call's members are offered wherever the cursor is in the name after the
// dot, and on a line not finished yet.
func TestCompletionOffersAReceiversMembers(t *testing.T) {
	for name, body := range map[string]string{
		"after the dot":          "user.|",
		"in the name":            "user.sa|",
		"in the name of a call":  "user.sa|ve();",
		"after a call":           "user.parent().|",
		"in the name after one":  "user.parent().sa|",
		"an element":             "users[ 1 ].|",
		"in an element's name":   "users[ 1 ].sa|",
		"an open bracket":        "foo( user.|",
		"an open bracket, name":  "foo( 1, user.sa|",
		"brackets and a string":  "foo( { a : [ \"x#user.|",
		"after a call in one":    "foo( user.parent().|",
		"closed on a later line": "foo( users[ 1 ].|\n\t\t);",
		"in a callback":          "users.each( function( u ) { foo( user.|\n\t\t} );",
	} {
		t.Run(name, func(t *testing.T) {
			got := memberLabelsAt(t, "Page.cfc", inComponent(body))
			if !slices.Contains(got, "save") {
				t.Errorf("save is not offered; got %d items", len(got))
			}

			if slices.Contains(got, "arrayAppend") {
				t.Error("the built-in functions are offered as members")
			}
		})
	}
}

func TestCompletionOffersAReceiversMembersInAPage(t *testing.T) {
	head := "<cfset user = new User()>\n"

	for name, body := range map[string]string{
		"in a tag":           "<cfset x = foo( user.|",
		"in text":            "<cfoutput><p>it's #user.parent().|",
		"in an attribute":    "<a href=\"x?id=#user.sa|",
		"in a nested string": "<cfif listFind( 'a,#user.parent().|",
	} {
		t.Run(name, func(t *testing.T) {
			if got := memberLabelsAt(t, "page.cfm", head+body+"\n<p>after</p>\n"); !slices.Contains(got, "save") {
				t.Errorf("save is not offered; got %d items", len(got))
			}
		})
	}
}

// The variables scope holds a component's functions, and those it inherits,
// private ones too.
func TestCompletionOffersTheVariablesScopesFunctions(t *testing.T) {
	got := memberLabelsAt(t, "Page.cfc", inComponent("variables.|"))

	for _, want := range []string{"count", "own", "f", "inherited"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not offered; got %v", want, got)
		}
	}

	if slices.Contains(got, "shared") {
		t.Error("a property of the this scope is offered")
	}
}

func TestClosersOf(t *testing.T) {
	for _, tc := range []struct {
		line   string
		script bool
		want   string
	}{
		{"foo( a", true, ")"},
		{"foo( bar( 1 ), [ { x : ", true, "}])"},
		{"foo( \"a #b[ 1", true, "]#\")"},
		{"foo( \"a \"\" ## b\", c", true, ")"},
		{"if ( a ) { b", true, ""},
		{"rows.each( function( r ) { r", true, "})"},
		{"a } ) ]", true, ""},
		{"foo( 1 ); // it's ( a", true, ""},
		{"<cfset a = foo( b", false, ")>"},
		{"<p>it's ( #a( b", false, ")#"},
		{"<a href=\"#a", false, "#\">"},
		{"</a> ## ( a < b", false, ""},
	} {
		if got := closersOf(tc.line, tc.script); got != tc.want {
			t.Errorf("closersOf( %s ) = %q, want %q", strings.TrimSpace(tc.line), got, tc.want)
		}
	}
}
