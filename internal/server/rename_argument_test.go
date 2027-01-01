package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// renameArgumentIn renames what the ¦ of one of files is on to N, and returns
// the files as they are then.
func renameArgumentIn(t *testing.T, files map[string]string) (map[string]string, error) {
	t.Helper()

	dir := t.TempDir()
	texts := map[string]string{}

	var cursor string

	at := 0

	for name, src := range files {
		if i := strings.Index(src, "¦"); i >= 0 {
			cursor, at, src = name, i, src[:i]+src[i+len("¦"):]
		}

		texts[name] = src

		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	u := cfpath.ToURI(filepath.Join(dir, cursor))
	openDoc(t, s, u, texts[cursor])

	pos := rangePositioner(texts[cursor], parser.NewLineTable(texts[cursor]))(at)

	edit, err := renameTo(t, s, u, pos.Line, pos.Character, "N")
	if err != nil {
		return nil, err
	}

	if got, err := prepareRename(t, s, u, pos.Line, pos.Character); err != nil || got == nil {
		t.Errorf("renamed, and prepareRename answers %v, %v", got, err)
	}

	for name, src := range texts {
		lines := parser.NewLineTable(src)

		for _, e := range slices.Backward(edit.Changes[cfpath.ToURI(filepath.Join(dir, name))]) {
			from, _ := lines.Start(int(e.Range.Start.Line))
			a := from + byteCol(src, int(e.Range.Start.Line), e.Range.Start.Character)
			b := from + byteCol(src, int(e.Range.End.Line), e.Range.End.Character)
			texts[name] = texts[name][:a] + e.NewText + texts[name][b:]
		}
	}

	return texts, nil
}

const argumentSvc = "component {\n\t/**\n\t * @x what\n\t */\n\tfunction save( required x, y = x ){ return arguments.x + x + o.x; }\n\tfunction own(){ save( x = 1 ); var z = { x : 1 }; }\n}"

func TestRenameAnArgument(t *testing.T) {
	svc := strings.NewReplacer("@x", "@N", "required x, y = x", "required N, y = N", "arguments.x + x", "arguments.N + N", "save( x =", "save( N =").Replace(argumentSvc)

	for _, c := range []struct{ name, use, want string }{
		{"named and not", "component {\nfunction f( x ){\nvar s = new Svc();\ns.save( x = x, y = 2 ); s.save( x : x ); s.save( 1, 2 ); s.save(\n  \"é\"\n  , \"x\" = { x : 1 } );\nother( x = 1 );\n}\n}", "component {\nfunction f( x ){\nvar s = new Svc();\ns.save( N = x, y = 2 ); s.save( N : x ); s.save( 1, 2 ); s.save(\n  \"é\"\n  , \"N\" = { x : 1 } );\nother( x = 1 );\n}\n}"},
		{"in tags", "<cfcomponent><cfset s = new Svc()><cfset s.save( x = 1 )><cfoutput>#s.save( x = 2 )#</cfoutput></cfcomponent>", "<cfcomponent><cfset s = new Svc()><cfset s.save( N = 1 )><cfoutput>#s.save( N = 2 )#</cfoutput></cfcomponent>"},
		{"another component's", "component {\nfunction f(){\nvar s = new Other();\ns.save( x = 1 );\n}\n}", "component {\nfunction f(){\nvar s = new Other();\ns.save( x = 1 );\n}\n}"},
		{"an unknown one, without it", "component {\nfunction f( s ){\ns.save( 1, y = 2 );\n}\n}", "component {\nfunction f( s ){\ns.save( 1, y = 2 );\n}\n}"},
		{"a cfinvoke without it", "<cfcomponent><cfinvoke component=\"Svc\" method=\"save\" y=\"1\"></cfcomponent>", "<cfcomponent><cfinvoke component=\"Svc\" method=\"save\" y=\"1\"></cfcomponent>"},
	} {
		got, err := renameArgumentIn(t, map[string]string{
			"Svc.cfc":   strings.Replace(argumentSvc, "required x", "required ¦x", 1),
			"Use.cfc":   c.use,
			"Other.cfc": "component {\nfunction save( x ){}\n}",
		})

		switch {
		case err != nil:
			t.Errorf("%s: %v", c.name, err)
		case got["Use.cfc"] != c.want:
			t.Errorf("%s:\n got %s\nwant %s", c.name, got["Use.cfc"], c.want)
		case got["Svc.cfc"] != svc:
			t.Errorf("%s: the component is %s\nwant %s", c.name, got["Svc.cfc"], svc)
		}
	}

	// From a use, and from a call that names it.
	for _, files := range []map[string]string{
		{"Svc.cfc": strings.Replace(argumentSvc, "+ x +", "+ ¦x +", 1)},
		{"Svc.cfc": argumentSvc, "Use.cfc": "component {\nfunction f(){\nvar s = new Svc();\ns.save( ¦x = 1 );\n}\n}"},
	} {
		got, err := renameArgumentIn(t, files)
		if err != nil || got["Svc.cfc"] != svc || strings.Contains(got["Use.cfc"], "save( x") {
			t.Errorf("%v\n%v", err, got)
		}
	}
}

func TestRenameAnArgumentOfAConstructorAndOfOverrides(t *testing.T) {
	got, err := renameArgumentIn(t, map[string]string{
		"Base.cfc": "component {\nfunction init( ¦x ){ return this; }\n}",
		"Sub.cfc":  "component extends=\"Base\" {\nfunction init( x ){ super.init( x = x ); return this; }\n}",
		"Use.cfc":  "component {\nfunction f(){\na = new Base( x = 1 ); b = new \"Sub\"( x = 1 ); c = new Base().init( x = 1 );\n}\n}",
	})
	if err != nil {
		t.Fatal(err)
	}

	if want := "component extends=\"Base\" {\nfunction init( N ){ super.init( N = N ); return this; }\n}"; got["Sub.cfc"] != want {
		t.Errorf("got %s\nwant %s", got["Sub.cfc"], want)
	}

	if want := "component {\nfunction f(){\na = new Base( N = 1 ); b = new \"Sub\"( N = 1 ); c = new Base().init( N = 1 );\n}\n}"; got["Use.cfc"] != want {
		t.Errorf("got %s\nwant %s", got["Use.cfc"], want)
	}
}

func TestRenameAnArgumentRefuses(t *testing.T) {
	svc := strings.Replace(argumentSvc, "required x", "required ¦x", 1)
	use := func(code string) map[string]string {
		return map[string]string{"Svc.cfc": svc, "Use.cfc": "component {\nfunction f( s, a ){\n" + code + "\n}\n}"}
	}
	fn := func(text string) map[string]string {
		return map[string]string{"Svc.cfc": "component {\n" + text + "\n}"}
	}

	for _, c := range []struct {
		name  string
		files map[string]string
		why   string
	}{
		{"an unknown receiver", use("s.save( x = 1 );"), "Use.cfc:3"},
		{"an argumentCollection", use("new Svc().save( argumentCollection = a );"), "argumentCollection"},
		{"a call by name", use("invoke( new Svc(), \"save\", { x : 1 } );"), "Use.cfc:3"},
		{"the new name passed too", use("new Svc().save( x = 1, n = 2 );"), "already passes"},
		{"a cfinvoke", map[string]string{"Svc.cfc": svc, "Use.cfc": "<cfcomponent>\n<cfinvoke component=\"Svc\" method=\"save\">\n<cfinvokeargument name=\"x\" value=\"1\">\n</cfinvoke>\n</cfcomponent>"}, "Use.cfc:2"},
		{"a cfinvoke on an expression", map[string]string{"Svc.cfc": svc, "Use.cfc": "<cfcomponent>\n<cfinvoke component=\"#a#\" method=\"save\" x=\"1\">\n</cfcomponent>"}, "Use.cfc:2"},
		{"a bean factory's", map[string]string{"Svc.cfc": "component {\nfunction init( ¦x ){}\n}", "Use.cfc": "component {\nfunction f(){\na = getInstance( name = \"Svc\", initArguments = { x : 1 } );\n}\n}"}, "Use.cfc:3"},
		{"a remote method", fn("remote function f( ¦x ){}"), "remote"},
		{"a framework's", fn("function f( event, ¦x ){}"), "framework"},
		{"the engine's", fn("function onMissingMethod( ¦x ){}"), "engine"},
		{"the whole scope", fn("function f( ¦x ){ return g( argumentCollection = arguments ); }"), "whole arguments scope"},
		{"a name it has", fn("function f( ¦x, n ){}"), "already has"},
		{"a variable it has", fn("function f( ¦x ){ var n = 1; }"), "already has"},
		{"an override with the name", map[string]string{"Svc.cfc": svc, "Sub.cfc": "component extends=\"Svc\" {\nfunction save( n ){}\n}"}, "already takes"},
		{"a template's function", map[string]string{"a.cfm": "<cffunction name=\"f\"><cfargument name=\"¦x\"></cffunction>"}, "template"},
	} {
		if got, err := renameArgumentIn(t, c.files); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want a refusal with %q\n%v", c.name, err, c.why, got)
		}
	}
}

// An argument's rename edits other files, so it goes with their switch.
func TestRenameAnArgumentIsSwitchedOff(t *testing.T) {
	const src = "component {\n\tfunction f( x ){ return x; }\n}"

	s := newTestServer()
	s.Features.RenameCrossFile = false

	u := cfpath.ToURI(filepath.Join(t.TempDir(), "A.cfc"))
	openDoc(t, s, u, src)

	if _, err := renameTo(t, s, u, 1, conv.Uint32(strings.Index(src, "x )")-len("component {\n")), "N"); err == nil {
		t.Error("renamed")
	}
}
