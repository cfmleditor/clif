package refs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/vfs"
)

type countingFS struct {
	vfs.FS
	reads atomic.Int64
}

func (c *countingFS) ReadFile(name string) ([]byte, error) {
	c.reads.Add(1)

	return c.FS.ReadFile(name)
}

func TestTraceBatchesWorkspaceScans(t *testing.T) {
	dir := t.TempDir()

	const wrappers = 20

	var svc strings.Builder

	svc.WriteString("component {\n  function target() {}\n")

	for i := range wrappers {
		fmt.Fprintf(&svc, "  function wrap%d() { target(); }\n", i)
	}

	svc.WriteString("}\n")

	svcPath := filepath.Join(dir, "Svc.cfc")
	if err := os.WriteFile(svcPath, []byte(svc.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	var caller strings.Builder

	caller.WriteString("component {\n  function entry() {\n    var svc = new Svc();\n")

	for i := range wrappers {
		fmt.Fprintf(&caller, "    svc.wrap%d();\n", i)
	}

	caller.WriteString("  }\n}\n")

	if err := os.WriteFile(filepath.Join(dir, "Caller.cfc"), []byte(caller.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	cfs := &countingFS{FS: vfs.OS{}}
	entries := Trace(cfs, []string{dir}, &Options{
		FuncName:   "target",
		SourceFile: svcPath,
		Resolver:   testResolver(dir),
	})

	if len(entries) < wrappers*2 {
		t.Fatalf("expected at least %d traced entries, got %d", wrappers*2, len(entries))
	}

	// Previously, 20 wrappers x 2 files = 40+ reads on hop 1 alone (plus hop 2).
	// Batched per-hop scanning reads each file at most once per hop (<= 8 reads total).
	if reads := cfs.reads.Load(); reads > 12 {
		t.Fatalf("Trace performed %d ReadFile calls across 2 files; expected batched per-hop reads (<= 12)", reads)
	}
}

func TestTraceEdgesLinearAndAlignedWithDuplicates(t *testing.T) {
	entries := []Entry{
		{File: "/root/A.cfc", Line: 10, Function: "fnA", Component: "Target", Resolved: true},
		// Duplicate label (same file/line/func) should not shift subsequent entry-to-node pairing.
		{File: "/root/A.cfc", Line: 10, Function: "fnA", Component: "Target", Resolved: true},
		{File: "/root/B.cfc", Line: 20, Function: "fnB", Component: "A", Resolved: true},
	}

	edges := traceEdges(entries, "target", "Target.cfc", []string{"/root"})
	if len(edges) != 2 {
		t.Fatalf("expected 2 edges, got %d", len(edges))
	}

	if edges[1].From != "A.cfc:11::fnA" || edges[1].To != "B.cfc:21::fnB" {
		t.Fatalf("edge[1] = %+v, want From A.cfc:11::fnA To B.cfc:21::fnB", edges[1])
	}

	// Scaling check on 3000 entries.
	const count = 3000

	many := make([]Entry, count)
	for i := range count {
		many[i] = Entry{
			File:      fmt.Sprintf("/root/File%d.cfc", i),
			Line:      uint32(i),
			Function:  "run",
			Component: fmt.Sprintf("File%d", (i+1)%count),
			Resolved:  true,
		}
	}

	start := time.Now()
	manyEdges := traceEdges(many, "target", "Target.cfc", []string{"/root"})
	elapsed := time.Since(start)

	if len(manyEdges) != count {
		t.Fatalf("expected %d edges, got %d", count, len(manyEdges))
	}

	if elapsed > 1*time.Second {
		t.Fatalf("traceEdges took %v for %d entries; expected O(N)", elapsed, count)
	}
}
