package resolve

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestInvalidatePathsConcurrentWithRequestWritersAndMuraSites(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.cfm")
	f2 := filepath.Join(dir, "b.cfm")

	if err := os.WriteFile(f1, []byte("<cfset request.foo = 1>\n<cfset $.dspObject_include(theFile='a.cfm')>\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(f2, []byte("<cfset request.bar = 2>\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := index.New()
	r := &Resolver{
		FS:               vfs.OS{},
		Index:            idx,
		WorkspaceFolders: []string{dir},
		InferArgsFiles:   []string{f1, f2},
	}

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			for range 25 {
				_ = r.requestWriters()
				_ = r.muraSitesFor(filepath.ToSlash(f1))
				_ = r.ComponentPath("MissingComp", dir)
			}
		})
	}

	wg.Go(func() {
		for range 25 {
			r.InvalidatePaths()
		}
	})

	wg.Wait()
}

func TestWireBoxCyclicIDDoesNotOverflow(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "config")

	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatal(err)
	}

	wbPath := filepath.Join(cfgDir, "WireBox.cfc")
	wbSrc := "component {\n\tfunction configure() {\n\t\tmap(\"Alpha\").to(\"Beta\");\n\t\tmap(\"Beta\").to(\"Alpha\");\n\t}\n}\n"

	if err := os.WriteFile(wbPath, []byte(wbSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := index.New()
	idx.IndexFile(cfpath.ToURI(wbPath), wbSrc)

	r := &Resolver{
		FS:               vfs.OS{},
		Index:            idx,
		WorkspaceFolders: []string{dir},
	}

	if got := r.ComponentPath("Alpha", dir); got != "" {
		t.Fatalf("expected empty path for cyclic WireBox IDs, got %q", got)
	}
}

func TestEndBatchModeClearsStubFS(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "Sample.cfc")

	if err := os.WriteFile(path, []byte("component { function a() {} }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := NewBatchResolver(vfs.OS{}, index.New(), &Settings{WorkspaceFolders: []string{dir}})

	text1, err := r.readText(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("component { function b() {} }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r.EndBatchMode(vfs.OS{})

	text2, err := r.readText(path)
	if err != nil {
		t.Fatal(err)
	}

	if text1 == text2 {
		t.Fatalf("expected EndBatchMode to release cached stubFS and read updated file contents; still got %q", text2)
	}
}

func TestCallerIndexPrefetchConcurrentAddWait(t *testing.T) {
	t.Parallel()

	idx := newCallerIndex()

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for range 50 {
				idx.prefetchAdd(2)
				idx.prefetchDone()
				idx.prefetchDone()
			}
		})
	}

	for range 4 {
		wg.Go(func() {
			for range 50 {
				idx.prefetchWait()
			}
		})
	}

	wg.Wait()
}

func TestWalkExtendsRefsUpdatesBaseDirAndBreaksCycles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	midDir := filepath.Join(dir, "mid")

	for _, d := range []string{subDir, midDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	svcPath := filepath.Join(midDir, "Service.cfc")
	basePath := filepath.Join(midDir, "Base.cfc")
	midPath := filepath.Join(midDir, "Mid.cfc")
	childPath := filepath.Join(subDir, "Child.cfc")

	files := map[string]string{
		svcPath:   "component { function ping() {} }\n",
		basePath:  "component {\n\tvariables.svc = new Service();\n}\n",
		midPath:   "component extends=\"Base\" {\n}\n",
		childPath: "component extends=\"mid.Mid\" {\n}\n",
	}

	idx := index.New()
	r := &Resolver{FS: vfs.OS{}, Index: idx, WorkspaceFolders: []string{dir}}

	for p, src := range files {
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		idx.IndexFile(cfpath.ToURI(p), src)
	}

	var found string

	r.walkExtendsRefs("mid.Mid", subDir, "svc", func(ref *parser.ComponentRef, _ string) bool {
		found = ref.Component

		return true
	})

	if found == "" {
		t.Fatal("expected walkExtendsRefs to resolve Base relative to mid/ directory")
	}
}
