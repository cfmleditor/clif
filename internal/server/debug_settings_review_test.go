package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

// inlineNames are the names whose values a debugger is asked for, by line.
func inlineNames(t *testing.T, src string, stopped uint32) map[uint32][]string {
	t.Helper()

	lines := uint32(strings.Count(src, "\n") + 1)

	var ctx protocol.InlineValueContext
	if stopped > 0 {
		ctx.StoppedLocation = protocol.Range{Start: protocol.Position{Line: stopped}, End: protocol.Position{Line: stopped, Character: 100}}
	}

	got := map[uint32][]string{}
	pr := parser.Parse("file:///w/a.cfc", src)

	for _, v := range computeInlineValues(src, pr.Scopes, protocol.Range{End: protocol.Position{Line: lines}}, ctx) {
		switch v := v.(type) {
		case *protocol.InlineValueEvaluatableExpression:
			got[v.Range.Start.Line] = append(got[v.Range.Start.Line], *v.Expression)
		case *protocol.InlineValueVariableLookup:
			got[v.Range.Start.Line] = append(got[v.Range.Start.Line], *v.VariableName)
		}
	}

	return got
}

// TestInlineValuesAreOfVariables: not of a name an argument, a struct key, an
// attribute, a type or a member of something else goes by, which showed the
// value of an unrelated variable.
func TestInlineValuesAreOfVariables(t *testing.T) {
	for code, want := range map[string]string{
		`x = getUser().name;`:                       "x",
		`x = rows[ 1 ].title;`:                      "x rows",
		`x = rows[ i ].a.b;`:                        "x rows i",
		`x = u?.name;`:                              "x",
		`save( name = x, id: y );`:                  "x y",
		`s = { key = x, "b" = y, c: z };`:           "s x y z",
		`return { key: x };`:                        "x",
		`x = a ? b : c;`:                            "x a b c",
		`save( a ? b : c, a ?: d );`:                "a b c d",
		`for ( i = 0; i < n; i++ ) {}`:              "i n",
		`if ( x = y ) {}`:                           "x y",
		`function named( a = b ) {}`:                "a b",
		`if ( ( x = y ) == 1 ) { z = 2; }`:          "x y z",
		`if ( a gt b and not c ) {}`:                "a b c",
		`try {} catch ( Custom.Type e ) {}`:         "e",
		`lock name="a" timeout=5 {}`:                "",
		`n = 1e5; h = 0xff;`:                        "n h",
		`x = "a #b# #f( c = d )# ##e##";`:           "x b d",
		`x = 1; // y`:                               "x",
		`v = this.a & request.b.c;`:                 "v this.a request.b.c",
		`arr.each( function( item ) { t = 1; } );`:  "item t",
		"x = 1\n\t\ty = 2":                          "x y",
		`var x = 1; final y = x;`:                   "x y",
		`switch ( x ) { case 1: y = 1; break; }`:    "x y",
		`x = new models.User( name = y );`:          "x y",
		`x = arrayLen( [ a, b ] ) + s[ "k" ].name;`: "x a b s",
	} {
		names := inlineNames(t, "component {\n\tfunction f( required User user ) {\n\t\t"+code+"\n\t}\n}", 0)

		var got []string
		for _, line := range []uint32{2, 3} {
			got = append(got, names[line]...)
		}

		if strings.Join(got, " ") != want {
			t.Errorf("%s\n\tvalues of %v, want %s", code, got, want)
		}

		if !slices.Equal(names[1], []string{"user"}) {
			t.Errorf("the function's line shows %v, want user", names[1])
		}
	}
}

// TestInlineValuesOfAPage: a hash is an expression only where it is evaluated,
// a tag may run over several lines, and a page's own code has not the variables
// of the functions above it.
func TestInlineValuesOfAPage(t *testing.T) {
	src := strings.Join([]string{
		`<cffunction name="f"><cfset inner = 1></cffunction>`,
		`<style>a{color:#fff; background:#000}</style> <p>#no#</p>`,
		`<!--- <cfset gone = 1> --->`,
		`<cfset`,
		`	total = one + two>`,
		`<cfloop array="#rows#" index="it"><cfoutput>#u.name# #get().name#</cfoutput></cfloop>`,
		`<cfif a eq "#b#">`,
		`</cfif>`,
	}, "\n")

	want := map[uint32][]string{4: {"total", "one", "two"}, 5: {"rows", "u.name"}, 6: {"a", "b"}}

	got := inlineNames(t, src, 7)
	for line := range uint32(8) {
		if !slices.Equal(got[line], want[line]) {
			t.Errorf("line %d shows %v, want %v", line, got[line], want[line])
		}
	}

	if got := inlineNames(t, src, 0)[0]; !slices.Equal(got, []string{"inner"}) {
		t.Errorf("with nothing stopped the function's line shows %v, want inner", got)
	}
}

// TestAnElementIsNotAColour: `#fade` is hexadecimal.
func TestAnElementIsNotAColour(t *testing.T) {
	for src, want := range map[string]int{
		`<style>a{fill:url(#fade); color:#fff}</style>`:           1,
		`<div style="filter:url( #abc ); color:#fff">`:            1,
		`<style>@media x { a:hover #add { color:#fff } }</style>`: 1,
		`<style>a{ color:#fff; &:hover #fed { b:#abc } }</style>`: 2,
		`<style>a{color:#fff} b{color:#abc}</style>`:              2,
	} {
		if got := findDocumentColors(src); len(got) != want {
			t.Errorf("%s: %d colours, want %d", src, len(got), want)
		}
	}
}

// TestSettingsOfAnApplicationBelowTheRoot: each file has the settings of the
// application it is in.
func TestSettingsOfAnApplicationBelowTheRoot(t *testing.T) {
	root := t.TempDir()

	writeSettingsFixture(t, root, "config/ColdBox.cfc", `component { function configure() { settings = { top: 1 }; } }`)
	writeSettingsFixture(t, root, "admin/app/config/ColdBox.cfc", `component { function configure() {
		settings = { below: 1 };
		settings.append( { added: 1 } );
		moduleSettings = { auth: { url: "/a" } };
	} }`)
	writeSettingsFixture(t, root, "admin/app/config/modules/debugger.cfc", `component {
	function configure() { return { panel: true }; }
	function development() { return { panel: false }; }
}`)
	writeSettingsFixture(t, root, "admin/modules/auth/ModuleConfig.cfc", `component { function configure() { settings = { url: "/", own: 1 }; } }`)
	writeSettingsFixture(t, root, "shop/config/settings.cfm", `<cfscript>set( currency="AUD" ); set( functionName="linkTo", encode=true );</cfscript>`)

	s := setupSettingsTestServer(t, root, []string{"coldbox", "wheels"})

	for _, tc := range []struct{ file, code, want string }{
		{"handlers/Main.cfc", `getSetting( "|" )`, "top"},
		{"admin/handlers/Main.cfc", `getSetting( "|" )`, "added below"},
		{"admin/app/handlers/Main.cfc", `getSetting( "|" )`, "added below"},
		{"admin/app/handlers/Main.cfc", `getModuleSettings( "auth", "|" )`, "own url"},
		{"admin/handlers/Main.cfc", `getModuleSettings( "|" )`, "auth debugger"},
		{"admin/handlers/Main.cfc", `getModuleSettings( "debugger" ).|`, "panel"},
		{"admin/handlers/Main.cfc", `getModuleSettings( "auth", "|" )`, "own url"},
		{"admin/handlers/Main.cfc", `getModuleSettings( module="auth", setting="|" )`, "own url"},
		{"admin/handlers/Main.cfc", `property name="x" inject="box:setting:|";`, "added below"},
		{"shop/controllers/Main.cfc", `get( "|" )`, "currency"},
	} {
		at := strings.Index(tc.code, "|")
		u := fileuri.To(filepath.Join(root, filepath.FromSlash(tc.file)))
		s.setDocument(u, "component {\n"+strings.Replace(tc.code, "|", "", 1)+"\n}")

		trigger := ""
		if tc.code[at-1] == '.' {
			trigger = "."
		}

		got := mapKeys(settingsCompleteAt(t, s, u, 1, uint32(at), trigger))
		slices.Sort(got)

		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s in %s offers %v, want %s", tc.code, tc.file, got, tc.want)
		}
	}

	u := fileuri.To(filepath.Join(root, "admin", "handlers", "Main.cfc"))
	s.setDocument(u, "component {\ngetModuleSettings( \"auth\", \"url\" );\ngetModuleSettings( \"debugger\" ).panel;\nproperty name=\"p\" inject=\"box:setting:below\";\nproperty name=\"o\" inject=\"box:setting:own@auth\";\n}")

	// `box:setting:` ends at column 38.
	if item := settingsCompleteAt(t, s, u, 3, 40, "")["below"]; item.TextEdit == nil {
		t.Error("no completion after box:setting:be")
	} else if edit, ok := item.TextEdit.(*protocol.TextEdit); !ok || edit.Range.Start.Character != 38 {
		t.Errorf("completion replaces %+v, want from column 38", item.TextEdit)
	}

	if got := settingsHoverAt(t, s, u, 1, 29); !strings.Contains(got, "`module default`: `\"/\"`") {
		t.Errorf("hover on the key = %q, want the module's own value named as its default", got)
	}

	if got := settingsHoverAt(t, s, u, 2, 34); !strings.Contains(got, "`development`: `false`") {
		t.Errorf("hover on an override = %q, want the development value", got)
	}

	// The setting's first letter, and the module's name.
	for char, want := range map[uint32]string{38: "setting (auth)** `own`", 43: "module** `auth`"} {
		if got := settingsHoverAt(t, s, u, 4, char); !strings.Contains(got, want) {
			t.Errorf("hover on box:setting:own@auth at %d = %q, want %s", char, got, want)
		}
	}

	if got := settingsDefinitionAt(t, s, u, 3, 40); len(got) != 1 {
		t.Errorf("box:setting:below leads to %v, want its declaration", got)
	}
}
