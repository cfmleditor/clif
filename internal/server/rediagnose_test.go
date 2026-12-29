package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// lintSession is a session on dir with linting on, and codes, which waits for
// the lint findings of u to be ok's and returns them.
func lintSession(t *testing.T, files map[string]string) (s *Server, at func(string) uri.URI, codes func(uri.URI, func([]string) bool) []string) {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, src := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		writeCFC(t, path, src)
	}

	s = newTestServer()
	s.conn = &fakeConn{}
	s.WorkspaceFolders = []string{dir}
	s.addWorkspaceRoot(dir)
	s.Linting = true
	s.LintRules = map[string]string{"UNRESOLVED": "warning"}
	s.configureSession(nil)
	s.initLinter()
	t.Cleanup(s.stopRefresh)

	at = func(name string) uri.URI { return cfpath.ToURI(filepath.Join(dir, filepath.FromSlash(name))) }
	codes = func(u uri.URI, ok func([]string) bool) []string {
		var got []string

		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			got = got[:0]

			found := s.diagnosticsFor(u)
			for i := range found {
				got = append(got, diagCode(t, found[i].Code))
			}

			if ok(got) {
				break
			}
		}

		return got
	}

	return s, at, codes
}

func diagCode(t *testing.T, code any) string {
	t.Helper()

	raw, err := json.Marshal(code)
	if err != nil {
		t.Fatal(err)
	}

	return strings.Trim(string(raw), `"`)
}

// A finding that reads another file follows that file: an extends target was
// still reported as missing after it had been created, until the component that
// names it was itself edited.
func TestOpenDocumentsAreLintedAgainWhenAnotherFileChanges(t *testing.T) {
	const child = `component extends="Base" { function go() { return 1; } }`

	s, at, codes := lintSession(t, map[string]string{"Child.cfc": child})
	s.indexWorkspace()

	doc, base := at("Child.cfc"), at("Base.cfc")
	missing := func(got []string) bool { return slices.Contains(got, "INVALID_EXTENDS_TARGET") }

	openDoc(t, s, doc, child)

	if got := codes(doc, missing); !missing(got) {
		t.Fatalf("no finding for the missing base: %v", got)
	}

	writeCFC(t, cfpath.FromURI(string(base)), "component {}")
	s.applyWatchedFileChanges([]protocol.FileEvent{{URI: base, Type: protocol.FileChangeTypeCreated}})

	if got := codes(doc, func(got []string) bool { return !missing(got) }); missing(got) {
		t.Errorf("still reported once the base exists: %v", got)
	}
}

// UNRESOLVED reports nothing before the workspace is indexed, so a file opened
// before then is linted again once it is.
func TestADocumentOpenedBeforeIndexingIsLintedAfterIt(t *testing.T) {
	const page = "component {\n\tfunction go() {\n\t\tvar svc = new Service();\n\t\tsvc.missing();\n\t}\n}\n"

	s, at, codes := lintSession(t, map[string]string{"Page.cfc": page, "Service.cfc": "component { function run() {} }"})
	doc := at("Page.cfc")

	openDoc(t, s, doc, page)
	codes(doc, func([]string) bool { return s.lintedOnce(doc) })
	s.indexWorkspace()

	want := func(got []string) bool { return slices.Contains(got, "UNRESOLVED") }
	if got := codes(doc, want); !want(got) {
		t.Errorf("not reported after indexing: %v", got)
	}
}

func (s *Server) lintedOnce(u uri.URI) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, ok := s.lintedAt[u]

	return ok && s.lintCancels[u] == nil
}

// A vendored component a call has read is not found by a name alone, nor after
// it changes on disk: what else was asked first must not decide the answer.
func TestAVendoredFileReadByOneCallIsNotOfferedByName(t *testing.T) {
	const vendored = "component { function vendoredOnly( string a ) {} }"

	s, at, _ := lintSession(t, map[string]string{"node_modules/fw/Global.cfc": vendored, "page.cfm": "<cfset vendoredOnly( 1 )>"})
	s.indexWorkspace()

	file, doc := at("node_modules/fw/Global.cfc"), at("page.cfm")

	for _, step := range []string{"read by a lookup", "changed on disk"} {
		if step == "changed on disk" {
			s.applyWatchedFileChanges([]protocol.FileEvent{{URI: file, Type: protocol.FileChangeTypeChanged}})
		}

		if len(s.getResolver().EnsureIndexed(cfpath.FromURI(string(file)))) != 1 {
			t.Fatalf("%s: the file was not read", step)
		}

		if _, _, total := s.index.LookupPreferred("vendoredOnly", doc); total != 0 {
			t.Errorf("%s: found by name", step)
		}

		if n := len(s.index.LookupProject("vendoredOnly")) + len(s.index.AllFunctions()) + len(browsableWorkspaceSymbols(s.index.Lookup("vendoredOnly"))); n != 0 {
			t.Errorf("%s: listed %d times", step, n)
		}
	}

	if slices.Contains(s.index.ComponentFiles(), file) {
		t.Error("offered as a component")
	}
}

// A template that changes on disk is indexed as the workspace walk indexes it:
// its includes, and not its functions among the workspace's.
func TestAChangedTemplateIsIndexedAsTheWalkIndexesIt(t *testing.T) {
	s, at, _ := lintSession(t, map[string]string{
		"helpers.cfm": `<cfscript>function inTemplate() {}</cfscript><cfinclude template="more.cfm">`,
		"more.cfm":    "",
	})
	s.indexWorkspace()

	u := at("helpers.cfm")
	before := s.index.IncludesForFile(u)

	s.applyWatchedFileChanges([]protocol.FileEvent{{URI: u, Type: protocol.FileChangeTypeChanged}})

	if n := len(s.index.LookupProject("inTemplate")); n != 0 {
		t.Errorf("its function was indexed %d times", n)
	}

	if after := s.index.IncludesForFile(u); len(after) != 1 || !slices.Equal(before, after) {
		t.Errorf("includes %v, were %v", after, before)
	}
}
