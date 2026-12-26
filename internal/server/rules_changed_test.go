package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"go.lsp.dev/protocol"
)

// An index entry holds the types the component rules gave when its file was
// read, so a bean that moves has to be seen by the files that use it, which
// nothing touched.
func TestAMovedBeanIsSeenByFilesNothingTouched(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	const bean = "component {\n function go() {}\n}\n"

	write("Application.cfc", "component extends=\"framework.one\" {\n variables.framework = { diLocations = \"model\" };\n}\n")

	at := write("model/services/thing.cfc", bean)
	user := fileuri.To(write("model/services/user.cfc", "component accessors=\"true\" {\n property thingService;\n function setThing(thing) { variables.thing = arguments.thing; }\n function use() { variables.thing.go(); }\n}\n"))

	srv := newTestServer()
	srv.Features.WatchedFiles = true
	srv.WorkspaceFolders = []string{dir}
	srv.indexWorkspace()
	srv.getResolver().PrepareDI() // as handleInitialized does

	component := func() string {
		for _, ref := range srv.index.RefsForFile(user) {
			if ref.Variable == "thing" {
				return filepath.ToSlash(ref.Component)
			}
		}

		return ""
	}

	settled := func(want string) {
		t.Helper()

		want = filepath.ToSlash(want)
		for deadline := time.Now().Add(10 * time.Second); component() != want || srv.indexing.Load(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("thing is %q, want %q", component(), want)
			}
		}
	}

	settled(at)

	// Twice, as going to a branch and back does.
	for _, name := range []string{"model/moved/thing.cfc", "model/services/thing.cfc"} {
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}

		from := at
		at = write(name, bean)

		srv.applyWatchedFileChanges([]protocol.FileEvent{
			fileEvent(from, protocol.FileChangeTypeDeleted), fileEvent(at, protocol.FileChangeTypeCreated),
		})
		settled(at)

		// The next change is judged by what discovery has read.
		srv.getResolver().PrepareDI()
	}
}

// A file name search finds what is indexed, so a bundled framework file read
// while the project had none of its own must not stay beside the project's.
func TestAddedFilesDropTheBundledOnes(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer()
	srv.Features.WatchedFiles = true
	srv.WorkspaceFolders = []string{dir}

	bundled := frameworkapi.For([]string{"fw1"}).Path("framework.one")
	if len(srv.getResolver().EnsureIndexed(bundled)) == 0 {
		t.Fatalf("the bundled %q did not index", bundled)
	}

	own := filepath.Join(dir, "one.cfc")
	if err := os.WriteFile(own, []byte("component {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv.applyWatchedFileChanges([]protocol.FileEvent{fileEvent(own, protocol.FileChangeTypeCreated)})

	if srv.index.HasFile(fileuri.To(bundled)) {
		t.Error("the bundled file is still indexed")
	}
}
