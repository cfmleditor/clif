package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
)

// writeMapProject writes files under a temporary root and returns the root.
func writeMapProject(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()

	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func mapOf(t *testing.T, f *graphFlags) *codemap.Map {
	t.Helper()

	f.quiet = true

	m, err := buildGraph(f)
	if err != nil {
		t.Fatal(err)
	}

	return m
}

// edgesOf is m's edges of kind, as "from -> to", in order.
func edgesOf(m *codemap.Map, kind codemap.EdgeKind) []string {
	var out []string

	for _, e := range m.Edges {
		if e.Kind == kind {
			out = append(out, e.From+" -> "+e.To)
		}
	}

	slices.Sort(out)

	return out
}

// TestTheMapFindsIncludesAsTheResolverDoes: the map had a lookup of its own,
// over the file's links outside functions. It missed an include inside a
// function or through a mapping, and drew a form's action as an include.
func TestTheMapFindsIncludesAsTheResolverDoes(t *testing.T) {
	root := writeMapProject(t, map[string]string{
		".clif.json":       `{"workspaceName":"w","mappings":{"/shared":"lib"}}`,
		"Menu.cfc":         "component {\n function render() {\n  include \"parts/nav.cfm\";\n }\n}\n",
		"page.cfm":         "<cfinclude template=\"/shared/header.cfm\">\n<form action=\"other.cfm\"></form>\n<a href=\"other.cfm\">x</a>\n<cfmodule template=\"parts/box.cfm\">\n",
		"parts/nav.cfm":    "nav\n",
		"parts/box.cfm":    "box\n",
		"lib/header.cfm":   "header\n",
		"other.cfm":        "other\n",
		"tags/picker.cfm":  "picker\n",
		"tags/usesTag.cfm": "<cf_picker name=\"x\">\n",
	})

	got := edgesOf(mapOf(t, &graphFlags{paths: []string{root}}), codemap.EdgeIncludes)

	want := []string{
		"Menu.cfc::render -> parts/nav.cfm",
		"page.cfm -> lib/header.cfm",
		"page.cfm -> parts/box.cfm",
		"tags/usesTag.cfm -> tags/picker.cfm",
	}
	if !slices.Equal(got, want) {
		t.Errorf("includes = %q\nwant       %q", got, want)
	}
}

// TestTheMapCountsAFunctionPassedOnOrCalledByName: a function used only so was
// listed as one nothing refers to, though find references counts it.
func TestTheMapCountsAFunctionPassedOnOrCalledByName(t *testing.T) {
	root := writeMapProject(t, map[string]string{
		"Rows.cfc": "component {\n" +
			" function go( rows ) {\n" +
			"  var svc = new Svc();\n" +
			"  invoke( svc, \"save\" );\n" +
			"  invoke( new Svc( [ 1 ] ), \"load\" );\n" +
			"  var plain = arguments.rows;\n" +
			"  return arrayMap( arguments.rows, variables.clean );\n" +
			" }\n" +
			" function clean( row ) { return row; }\n" +
			" function rows() { return []; }\n" +
			"}\n",
		"Svc.cfc": "component { function save() {} function load() {} }\n",
	})

	got := edgesOf(mapOf(t, &graphFlags{paths: []string{root}}), codemap.EdgeCalls)

	want := []string{"Rows.cfc::go -> Rows.cfc::clean", "Rows.cfc::go -> Svc.cfc::load", "Rows.cfc::go -> Svc.cfc::save"}
	if !slices.Equal(got, want) {
		t.Errorf("calls = %q\nwant    %q", got, want)
	}
}

// TestASavedMapFollowsTheOptions: with --db, a file's part of the map is kept
// between runs, and was used again under other options.
func TestASavedMapFollowsTheOptions(t *testing.T) {
	root := writeMapProject(t, map[string]string{
		"tasks/Nightly.cfc": "component { function run() {} }\n",
		"Util.cfc":          "component { function pad() {} function go( x ) { x.gone(); } }\n",
	})
	db := filepath.Join(t.TempDir(), "map.db")

	count := func(m *codemap.Map, keep func(*codemap.Node) bool) int {
		n := 0

		for i := range m.Nodes {
			if keep(&m.Nodes[i]) {
				n++
			}
		}

		return n
	}

	mapOf(t, &graphFlags{paths: []string{root}, db: db})

	m := mapOf(t, &graphFlags{paths: []string{root}, db: db, entryGlobs: []string{"./tasks/"}})
	if count(m, func(n *codemap.Node) bool { return n.Entry }) == 0 {
		t.Error("--entry changed nothing on a saved map")
	}

	m = mapOf(t, &graphFlags{paths: []string{root}, db: db, entryGlobs: []string{"./tasks/"}, utilGlobs: []string{filepath.Join(root, "Util.cfc")}})
	if count(m, func(n *codemap.Node) bool { return n.Utility }) == 0 {
		t.Error("--utility changed nothing on a saved map")
	}
}

// TestMapFiltersTakePathsAsTyped: --under and --from matched the map's own
// spelling alone, and anything else gave an empty map without a word.
func TestMapFiltersTakePathsAsTyped(t *testing.T) {
	root := writeMapProject(t, map[string]string{
		"app/Svc.cfc": "component { function loadAll() { return one(); } function one() { return 1; } }\n",
		"other.cfm":   "x\n",
	})
	m := mapOf(t, &graphFlags{paths: []string{root}})

	for _, f := range []graphFlags{
		{under: "app"},
		{under: "./app/"},
		{under: filepath.Join(root, "app"), underStrict: true},
		{from: []string{"app/Svc.cfc::loadAll"}},
		{from: []string{filepath.Join(root, "app", "svc.cfc") + "::loadall"}},
	} {
		got, err := applyGraphViews(m, &f)
		if err != nil {
			t.Errorf("under %q from %q: %v", f.under, f.from, err)

			continue
		}

		if len(got.Nodes) < 2 || len(got.Nodes) == len(m.Nodes) {
			t.Errorf("under %q from %q kept %d of %d nodes", f.under, f.from, len(got.Nodes), len(m.Nodes))
		}
	}

	for _, f := range []graphFlags{{under: "nope"}, {from: []string{"nope.cfc"}}, {from: []string{"app/Svc.cfc::nope"}}} {
		if _, err := applyGraphViews(m, &f); err == nil {
			t.Errorf("under %q from %q: want an error, since nothing matches", f.under, f.from)
		}
	}
}
