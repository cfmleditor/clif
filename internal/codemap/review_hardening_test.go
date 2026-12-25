package codemap

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestBuildHonorsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	m := BuildContext(ctx, &Options{
		Root:  t.TempDir(),
		Files: []string{"/nonexistent/a.cfc", "/nonexistent/b.cfc"},
	})

	if len(m.Nodes) != 0 || len(m.Edges) != 0 {
		t.Fatalf("cancelled Build returned %d nodes / %d edges, want 0/0", len(m.Nodes), len(m.Edges))
	}
}

func TestWriteHTMLStreamingEscapesAndSinglePass(t *testing.T) {
	m := &Map{
		Root:  "/app",
		Level: LevelFunction,
		Nodes: []Node{
			{ID: "a.cfc::f", Kind: KindFunction, Name: "f</script>\u2028\u2029&x", File: "a.cfc"},
		},
	}

	var buf bytes.Buffer
	if err := m.WriteHTML(&buf, HTMLOptions{Title: "__D3_BUNDLE__ <tag>"}); err != nil {
		t.Fatalf("WriteHTML failed: %v", err)
	}

	html := buf.String()
	if strings.Contains(html, "f</script>") {
		t.Fatal("WriteHTML leaked unescaped </script> into script payload")
	}

	if strings.Contains(html, "\u2028") || strings.Contains(html, "\u2029") {
		t.Fatal("WriteHTML leaked unescaped U+2028/U+2029 into script payload")
	}

	if !strings.Contains(html, "<title>__D3_BUNDLE__ &lt;tag&gt;</title>") {
		t.Fatal("WriteHTML did not preserve single-pass escaped title")
	}
}

func TestWriteDOTStreamingOutputsClustersAndEdges(t *testing.T) {
	m := &Map{
		Root:  "/app",
		Level: LevelFunction,
		Nodes: []Node{
			{ID: "svc/A.cfc::one", Kind: KindFunction, Name: "one", File: "svc/A.cfc"},
			{ID: "svc/B.cfc::two", Kind: KindFunction, Name: "two", File: "svc/B.cfc"},
		},
		Edges: []Edge{
			{From: "svc/A.cfc::one", To: "svc/B.cfc::two", Kind: EdgeCalls, Count: 3, Dynamic: true},
		},
	}

	var buf bytes.Buffer
	if err := m.WriteDOT(&buf); err != nil {
		t.Fatalf("WriteDOT failed: %v", err)
	}

	dot := buf.String()
	for _, want := range []string{
		"digraph codemap {",
		`subgraph cluster_0`,
		`"svc/A.cfc::one"`,
		`"svc/A.cfc::one" -> "svc/B.cfc::two"`,
		`style=dashed`,
		`label="3"`,
	} {
		if !strings.Contains(dot, want) {
			t.Errorf("WriteDOT output missing %q:\n%s", want, dot)
		}
	}
}
