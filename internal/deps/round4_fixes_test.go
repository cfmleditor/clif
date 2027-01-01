package deps

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

type round4Resolver struct{ files map[string]string }

func (r round4Resolver) ComponentPath(component, _ string) string {
	return r.files[component]
}

func TestRound4_BuildFromRefsNilIndexAndDashedAndSeenCycle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	aPath := filepath.Join(dir, "A.cfc")
	bPath := filepath.Join(dir, "B.cfc")

	if err := os.WriteFile(aPath, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(bPath, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Nil index must not panic and unresolved component ref must be marked Dashed.
	out := Build(&Options{
		DocURI:   string(fileuri.To(aPath)),
		Resolver: round4Resolver{files: map[string]string{"B": bPath}},
		Index:    nil,
		Refs: []parser.ComponentRef{
			{Component: "B", Line: 1},
			{Component: "MissingComp", Line: 2},
		},
	})

	if len(out.Graph.Edges) != 2 {
		t.Fatalf("got %d edges, want 2: %+v", len(out.Graph.Edges), out.Graph.Edges)
	}

	if out.Graph.Edges[0].Dashed {
		t.Fatalf("resolved edge B should not be dashed: %+v", out.Graph.Edges[0])
	}

	if !out.Graph.Edges[1].Dashed {
		t.Fatalf("unresolved edge MissingComp must be dashed: %+v", out.Graph.Edges[1])
	}

	// Verify depSeenKey normalizes case and clean paths consistently.
	if depSeenKey(filepath.Join(dir, "sub", "..", "A.cfc"), "Run") != depSeenKey(aPath, "run") {
		t.Fatal("depSeenKey did not normalize path/case consistently")
	}
}
