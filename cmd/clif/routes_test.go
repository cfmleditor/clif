package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoutesInvalidFormatPreservesReport(t *testing.T) {
	dir := t.TempDir()
	report := filepath.Join(dir, "report.txt")

	const original = "previous report\n"

	writeTestFile(t, report, original)

	if out, code := runClif(t, dir, "routes", "--format", "jsno", "--out", report, dir); code != 1 || !strings.Contains(out, "unknown format") {
		t.Fatalf("unexpected exit %d: %s", code, out)
	}

	got, err := os.ReadFile(report)
	if err != nil || string(got) != original {
		t.Fatalf("report is %q, error %v", got, err)
	}
}

func TestRouteTextZeroLimitShowsEveryExample(t *testing.T) {
	resolved := []routeFinding{
		{Route: "home.first", Targets: []string{"first-view.cfm"}},
		{Route: "home.second", Targets: []string{"second-view.cfm"}},
	}
	unresolved := []routeFinding{
		{Route: "home.missing.one", File: "first-site.cfm", Line: 1},
		{Route: "home.missing.two", File: "second-site.cfm", Line: 2},
	}

	var report strings.Builder
	if err := writeRouteText(&report, resolved, unresolved, nil, 4, false, 0); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"first-view.cfm", "second-view.cfm", "first-site.cfm:1", "second-site.cfm:2"} {
		if !strings.Contains(report.String(), want) {
			t.Errorf("report omitted %q:\n%s", want, report.String())
		}
	}
}

func TestRouteScanOrdersSitesForTheSameRoute(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, ".clif.json"), `{"routes":{"attributes":["data-view"],"views":[{"path":"views/${1}/${2}.cfm"}]}}`)

	names := []string{"a.cfm", "b.cfm", "c.cfm", "d.cfm", "e.cfm", "f.cfm"}
	for _, name := range names {
		writeTestFile(t, filepath.Join(dir, name), `<a data-view="home.missing"></a>`)
	}

	for range 4 {
		res := scanRoutes([]string{dir}, true)
		if res.scanned != len(names) || len(res.unresolved) != len(names) {
			t.Fatalf("scanned %d, unresolved %d, want %d", res.scanned, len(res.unresolved), len(names))
		}

		for i, name := range names {
			if res.unresolved[i].File != name {
				t.Fatalf("site %d is %q, want %q", i, res.unresolved[i].File, name)
			}
		}
	}
}

func TestRoutesScanDeclarativeAndMatch(t *testing.T) {
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "config", "Router.cfc"), `component {
	function configure() {
		route("/api/users/:id").to("users.show").get();
		route("/api/users/:id/missing").to("users.noSuchAction").get();
		route("/api/ghost").to("ghost.index").get();
	}
}
`)
	writeTestFile(t, filepath.Join(dir, "handlers", "users.cfc"), `component {
	function show(event, rc, prc) {}
}
`)
	writeTestFile(t, filepath.Join(dir, "resources", "user.cfc"), `/**
 * @taffy_uri /taffy/users/{id}
 */
component extends="taffy.core.resource" {
	function get(id) {}
	function delete(id) {}
}
`)
	writeTestFile(t, filepath.Join(dir, "api", "Orders.cfc"), `component rest="true" restpath="/orders" {
	remote any function getOrder() httpmethod="GET" restpath="/{id}" {}
}
`)

	res := scanRoutes([]string{dir}, true)
	if len(res.declarative) != 6 {
		t.Fatalf("got %d declarative routes, want 6: %+v", len(res.declarative), res.declarative)
	}

	byKey := map[string]declarativeRouteFinding{}
	for _, d := range res.declarative {
		byKey[d.Framework+" "+d.Method+" "+d.Pattern] = d
	}

	if d, ok := byKey["coldbox GET /api/users/:id"]; !ok || !d.Resolved || d.Target != "handlers/users.cfc#show()" {
		t.Fatalf("coldbox resolved route = %+v, want resolved handlers/users.cfc#show()", d)
	}

	if d, ok := byKey["coldbox GET /api/users/:id/missing"]; !ok || d.Resolved || d.Target != "handlers/users.cfc" {
		t.Fatalf("coldbox missing action = %+v, want unresolved handlers/users.cfc", d)
	}

	if d, ok := byKey["coldbox GET /api/ghost"]; !ok || d.Resolved || d.Target != "" {
		t.Fatalf("coldbox missing handler = %+v, want unresolved with empty target", d)
	}

	if d, ok := byKey["taffy GET /taffy/users/{id}"]; !ok || !d.Resolved || d.Target != "resources/user.cfc#get()" {
		t.Fatalf("taffy GET route = %+v, want resolved resources/user.cfc#get()", d)
	}

	if d, ok := byKey["rest GET /orders/{id}"]; !ok || !d.Resolved || d.Target != "api/Orders.cfc#getOrder()" {
		t.Fatalf("rest GET route = %+v, want resolved api/Orders.cfc#getOrder()", d)
	}

	// Verify --match and --json via the CLI.
	out, code := runClif(t, dir, "routes", "--json", "--match", "GET /api/users/42", dir)
	if code != 0 {
		t.Fatalf("routes --match exited %d: %s", code, out)
	}

	var parsed struct {
		Match       string                    `json:"match"`
		Declarative []declarativeRouteFinding `json:"declarative"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out)
	}

	if parsed.Match != "GET /api/users/42" || len(parsed.Declarative) != 1 || parsed.Declarative[0].Pattern != "/api/users/:id" {
		t.Fatalf("unexpected --match result: %+v", parsed)
	}

	// Verify markdown output includes the Declarative routes table.
	mdOut, code := runClif(t, dir, "routes", "--format", "md", dir)
	if code != 0 {
		t.Fatalf("routes --format md exited %d: %s", code, mdOut)
	}

	for _, want := range []string{"## Declarative routes", "`/api/users/:id`", "`/taffy/users/{id}`", "`/orders/{id}`"} {
		if !strings.Contains(mdOut, want) {
			t.Errorf("markdown output missing %q:\n%s", want, mdOut)
		}
	}

	// Verify text output with --unresolved shows only unresolved declarative routes.
	txtOut, code := runClif(t, dir, "routes", "--unresolved", "--limit", "0", dir)
	if code != 0 {
		t.Fatalf("routes --unresolved exited %d: %s", code, txtOut)
	}

	if !strings.Contains(txtOut, "/api/ghost") || !strings.Contains(txtOut, "/api/users/:id/missing") {
		t.Errorf("text --unresolved missing expected unresolved routes:\n%s", txtOut)
	}

	if strings.Contains(txtOut, "/taffy/users/{id}") || strings.Contains(txtOut, "/orders/{id}") {
		t.Errorf("text --unresolved should not list resolved declarative routes:\n%s", txtOut)
	}

	// Verify --match with no hits prints a clear message in text mode.
	noMatchOut, code := runClif(t, dir, "routes", "--match", "POST /does/not/exist", dir)
	if code != 0 || !strings.Contains(noMatchOut, `No declarative routes matched "POST /does/not/exist"`) {
		t.Errorf("empty --match text output (code %d) = %q", code, noMatchOut)
	}
}
