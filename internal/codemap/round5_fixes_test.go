package codemap_test

import (
	"context"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
)

func TestRound5_CollapseLevelFilePreservesRemoteMethodEntry(t *testing.T) {
	t.Parallel()

	m := &codemap.Map{
		Root:  "/ws",
		Level: codemap.LevelFunction,
		Nodes: []codemap.Node{
			{ID: "api/User.cfc", Kind: codemap.KindFile, Name: "User.cfc", File: "api/User.cfc", Component: "api.User", Entry: false},
			{ID: "api/User.cfc#get", Kind: codemap.KindFunction, Name: "get", File: "api/User.cfc", Component: "api.User", Entry: true},
		},
	}

	collapsed := m.Collapse(codemap.LevelFile)
	idx := collapsed.NodeIndex()

	n, ok := idx["api/User.cfc"]
	if !ok {
		t.Fatal("collapsed LevelFile map missing api/User.cfc")
	}

	if !n.Entry {
		t.Fatal("Collapse(LevelFile) dropped Entry=true from remote CFC method")
	}
}

func TestRound5_BuildContextCanceledReturnsEmptyStats(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	m := codemap.BuildContext(ctx, &codemap.Options{Root: "/ws"})
	if len(m.Nodes) != 0 || len(m.Edges) != 0 || m.Stats.CallSites != 0 || m.Stats.Files != 0 {
		t.Fatalf("canceled BuildContext returned non-empty map/stats: nodes=%d edges=%d stats=%+v", len(m.Nodes), len(m.Edges), m.Stats)
	}
}
