package resolve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestCyclicStartupSharedGetterDoesNotOverflowStack(t *testing.T) {
	dir := t.TempDir()

	appSrc := `component {
		function onApplicationStart() {
			application.a = new Svc();
			application.b = application.a.getB();
		}
	}`
	svcSrc := `component {
		function getB() {
			return application.b;
		}
	}`

	appPath := filepath.Join(dir, "Application.cfc")
	svcPath := filepath.Join(dir, "Svc.cfc")

	if err := os.WriteFile(appPath, []byte(appSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(svcPath, []byte(svcSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := index.New()
	svcURI := cfpath.ToURI(svcPath)
	pr := parser.Parse(svcURI, svcSrc)
	idx.IndexFile(svcURI, svcSrc)

	res := &Resolver{
		Index:            idx,
		FS:               vfs.OS{},
		WorkspaceFolders: []string{dir},
	}

	if len(pr.Funcs) == 0 {
		t.Fatal("expected getB function def")
	}

	// Previously overflowed the stack via ReturnComponentOf -> sharedGetterReturn
	// -> startupComponent -> typeOfChain -> chainHopReturn -> ReturnComponentOf.
	_ = res.ReturnComponentOf(&pr.Funcs[0])
	_ = res.startupComponent("application.b", dir, nil)
}
