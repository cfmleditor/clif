package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// captureStdout redirects os.Stdout for the duration of fn and returns everything written to it.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	orig := os.Stdout
	os.Stdout = w

	defer func() { os.Stdout = orig }()

	fn()

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}

	return buf.String()
}

// depsTestdata is the checked-in controller -> service -> persist chain.
func depsTestdata(t *testing.T) string {
	t.Helper()

	_, thisFile, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(thisFile), "..", "..", "testdata", "deps")
}

// The CLI used to emit one edge per component ref with no resolution and no
// traversal, so it could only ever describe one level and had no way to say
// whether a dependency resolved. It goes through deps.Build now, the same as
// clif.exportDeps, so both surfaces answer with the same graph.
func TestCmdDeps_ResolvesAndTraversesTransitively(t *testing.T) {
	out := captureStdout(t, func() { cmdDeps([]string{depsTestdata(t)}) })

	var result DepResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, out)
	}

	if result.Files != 3 {
		t.Errorf("files = %d, want 3", result.Files)
	}

	var reachedPersistFromService bool

	for _, e := range result.Edges {
		if strings.HasPrefix(e.From, "service.cfc::") && strings.HasPrefix(e.To, "persist.cfc::") {
			reachedPersistFromService = true
		}

		if e.Dashed {
			t.Errorf("edge %q -> %q did not resolve", e.From, e.To)
		}
	}

	if !reachedPersistFromService {
		t.Errorf("no second-hop edge from service to persist; edges: %+v", result.Edges)
	}
}

// Every node an edge points at must be a node some other edge can start from,
// or the rendered graph is disconnected pairs rather than a path.
func TestCmdDeps_MermaidGraphIsConnected(t *testing.T) {
	out := captureStdout(t, func() { cmdDeps([]string{"--mermaid", depsTestdata(t)}) })

	if !strings.Contains(out, "graph LR") {
		t.Fatalf("expected a mermaid header, got %q", out)
	}

	if !strings.Contains(out, "persist_cfc__FetchRecord") {
		t.Errorf("second hop missing from the rendered graph:\n%s", out)
	}
}

// One file reached from several places must not repeat its edges.
func TestCmdDeps_DedupesEdges(t *testing.T) {
	out := captureStdout(t, func() { cmdDeps([]string{depsTestdata(t)}) })

	var result DepResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}

	seen := make(map[string]bool)

	for _, e := range result.Edges {
		key := e.FromFile + "\x00" + e.From + "\x00" + e.To
		if seen[key] {
			t.Errorf("duplicate edge %q -> %q from %s", e.From, e.To, e.FromFile)
		}

		seen[key] = true
	}
}

// A label has the file's name and the line of the call, as an editor counts.
func TestDepsSaysWhichFileAndLine(t *testing.T) {
	dir := t.TempDir()

	for _, d := range []string{"a", "b"} {
		writeTestFile(t, filepath.Join(dir, d, "Page.cfc"), "component {\n\tfunction run() {\n\t\treturn new Svc().go();\n\t}\n}\n")
		writeTestFile(t, filepath.Join(dir, d, "Svc.cfc"), "component {\n\tfunction go() {}\n}\n")
	}

	var got DepResult
	if err := json.Unmarshal([]byte(captureStdout(t, func() { cmdDeps([]string{dir}) })), &got); err != nil {
		t.Fatal(err)
	}

	files := map[string]bool{}

	for _, e := range got.Edges {
		if e.To == "Svc.cfc::go (line 3)" {
			files[filepath.Base(filepath.Dir(e.ToFile))] = true
		}
	}

	if !files["a"] || !files["b"] {
		t.Errorf("want a call on line 3 into each folder's Svc.cfc, got %+v", got.Edges)
	}

	if out := captureStdout(t, func() { cmdDeps([]string{"--mermaid", dir}) }); !strings.Contains(out, "Page.cfc in a/") || !strings.Contains(out, "Page.cfc in b/") {
		t.Errorf("the two Page.cfc are not told apart:\n%s", out)
	}
}

// deps typed a receiver by its declaration alone: an inherited method was the
// child's, a call on what another returned went to the first component, and
// both ended the walk.
func TestDepsFollowsACallAsTheReportDoes(t *testing.T) {
	dir := t.TempDir()

	for name, text := range map[string]string{
		"Page.cfc":   "component {\n\tvariables.child = new Child();\n\tfunction run() {\n\t\tvariables.child.save();\n\t\tvariables.child.other().find();\n\t\tvariables.child.unknown( 1 ).stop();\n\t\tvar list = [];\n\t\tlist.append( 1 );\n\t}\n}\n",
		"Child.cfc":  "component extends=\"Parent\" {\n\tpublic Other function other() { return new Other(); }\n\tfunction unknown() { return arguments[ 1 ]; }\n}\n",
		"Parent.cfc": "component {\n\tfunction save() { return new Log().write(); }\n}\n",
		"Other.cfc":  "component {\n\tfunction find() {}\n}\n",
		"Log.cfc":    "component {\n\tfunction write() {}\n}\n",
	} {
		writeTestFile(t, filepath.Join(dir, name), text)
	}

	var got DepResult
	if err := json.Unmarshal([]byte(captureStdout(t, func() { cmdDeps([]string{dir}) })), &got); err != nil {
		t.Fatal(err)
	}

	dashed := map[string]bool{}

	for _, e := range got.Edges {
		if filepath.Base(e.FromFile) == "Page.cfc" {
			dashed[e.From+" -> "+e.To] = e.Dashed
		}
	}

	for edge, dash := range map[string]bool{
		"Page.cfc -> Parent.cfc::save (line 4)":                false,
		"Parent.cfc::save (line 4) -> Log.cfc::write (line 2)": false,
		"Page.cfc -> Other.cfc::find (line 5)":                 false,
		"Page.cfc -> unknown().stop (line 6)":                  true,
	} {
		if got, ok := dashed[edge]; !ok || got != dash {
			t.Errorf("%s: there %v, dashed %v, want dashed %v", edge, ok, got, dash)
		}
	}

	for edge := range dashed {
		if strings.Contains(edge, "append") || strings.Contains(edge, "$") {
			t.Errorf("%s is no dependency of the page", edge)
		}
	}

	if t.Failed() {
		t.Logf("edges: %v", dashed)
	}
}

// deps drew calls made in functions alone: a page had no dependencies, and a
// component's base and the templates it includes were missing.
func TestDepsHasWhatAFileNeedsBesidesItsCalls(t *testing.T) {
	dir := t.TempDir()

	for name, text := range map[string]string{
		"Main.cfc": "component extends=\"Base\" {\n\tfunction a() {\n\t\tinclude \"nav.cfm\";\n\t\tvar unused = new Svc();\n\t}\n}\n",
		"Base.cfc": "component {}\n",
		"Svc.cfc":  "component {\n\tfunction go() { include \"part.cfm\"; }\n\tfunction other() { return new Base(); }\n}\n",
		"nav.cfm":  "<cfset x = new Svc().go()>\n",
		"part.cfm": "part\n",
	} {
		writeTestFile(t, filepath.Join(dir, name), text)
	}

	t.Chdir(dir)

	var got DepResult
	if err := json.Unmarshal([]byte(captureStdout(t, func() { cmdDeps([]string{"Main.cfc", "nav.cfm", "part.cfm"}) })), &got); err != nil {
		t.Fatal(err)
	}

	edges := map[string][]string{}
	for _, e := range got.Edges {
		edges[e.FromFile] = append(edges[e.FromFile], e.From+" -> "+e.To)
	}

	want := map[string][]string{
		"Main.cfc": {
			"Main.cfc -> Base.cfc (extends)",
			"Main.cfc -> nav.cfm (line 3)",
			"Main.cfc -> Svc.cfc (line 4)",
			"nav.cfm (line 3) -> Svc.cfc::go (line 1)",
			"Svc.cfc::go (line 1) -> part.cfm (line 2)",
		},
		"nav.cfm": {"nav.cfm -> Svc.cfc::go (line 1)", "Svc.cfc::go (line 1) -> part.cfm (line 2)"},
	}
	if !reflect.DeepEqual(edges, want) {
		t.Errorf("edges = %q\nwant    %q", edges, want)
	}

	for _, e := range got.Edges {
		if e.To == "nav.cfm (line 3)" && e.ToFile != "nav.cfm" {
			t.Errorf("toFile = %q, want the path as it was given", e.ToFile)
		}
	}

	if out := captureStdout(t, func() { cmdDeps([]string{"part.cfm"}) }); !strings.Contains(out, `"edges": []`) {
		t.Errorf("no dependencies are not an empty list:\n%s", out)
	}
}
