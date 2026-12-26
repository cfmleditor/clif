package main

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"testing"
)

// TestRoutesResolveInTheirOwnApplication: a preset's controllers and views are
// looked for in the application a route is written in, wherever in the
// workspace that is, and not in the one beside it.
func TestRoutesResolveInTheirOwnApplication(t *testing.T) {
	root := writeRouteApps(t)

	var report struct {
		Resolved []routeFinding `json:"resolved"`
	}

	out := captureStdout(t, func() { cmdRoutes([]string{"--json", "--quiet", root}) })
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%v in %s", err, out)
	}

	got := map[string]string{}

	for _, r := range report.Resolved {
		for _, target := range r.Targets {
			got[r.File+" "+r.Route] += target + ";"
		}
	}

	want := map[string]string{
		"one/handlers/Main.cfc main.index":        "one.handlers.main.index();one/views/main/Index.cfm;",
		"one/handlers/Main.cfc main/Index":        "one/views/main/Index.cfm;",
		"one/handlers/Main.cfc main/parts/a/Deep": "one/views/main/parts/a/Deep.cfm;",
		"two/views/main/page.cfm main.save":       "two.handlers.main.save();",
	}
	if !maps.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func writeRouteApps(t *testing.T) string {
	t.Helper()

	root := t.TempDir()

	for name, content := range map[string]string{
		".clif.json": `{"frameworks": ["coldbox"]}`,
		"one/handlers/Main.cfc": `component {
	function index( event ) {
		event.setView( "main/Index" );
		event.setView( "main/parts/a/Deep" );
		event.setView( "main/parts/a/Gone" );
		relocate( "main.index" );
		relocate( "main.save" );
	}
}`,
		"one/config/WireBox.cfc": `component {
	function configure() {
		map( "Main" ).to( "main.index" );
	}
}`,
		"one/views/main/Index.cfm":        "one",
		"one/views/main/parts/a/Deep.cfm": "deep",
		"two/handlers/Main.cfc":           "component {\n\tfunction save( event ) {}\n}",
		"two/views/main/page.cfm":         `<a href="x.cfm?event=main.save">x</a>`,
	} {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(name)), content)
	}

	return root
}

// TestMCPResolveRouteTakesTheFile: the tool looks in the application of the
// file it is given, and says nothing is there without one.
func TestMCPResolveRouteTakesTheFile(t *testing.T) {
	root := writeRouteApps(t)
	ws := newMCPWorkspace(root)

	for file, want := range map[string]int{"": 0, "one/handlers/Main.cfc": 0, "two/views/main/page.cfm": 1} {
		if file != "" {
			file = filepath.Join(root, filepath.FromSlash(file))
		}

		res, err := mcpResolveRoute(ws, root, "main.save", file)
		if err != nil {
			t.Fatal(err)
		}

		if got := mustMap(t, res)["count"]; got != want {
			t.Errorf("%q: %v targets, want %d", file, got, want)
		}
	}

	if _, err := mcpResolveRoute(ws, root, "main.save", filepath.Dir(root)); err == nil {
		t.Error("a file outside the workspace was accepted")
	}
}
