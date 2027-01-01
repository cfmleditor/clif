package formatter

import (
	"bytes"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/language"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func formatScriptRound3(t *testing.T, src string) string {
	t.Helper()

	tree := language.Parse(language.CFScript, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfscript")
	}

	t.Cleanup(tree.Close)

	opts := DefaultOptions()
	opts.ParseScript = func(b []byte) *sitter.Tree { return language.Parse(language.CFScript, b, nil) }

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	return string(out)
}

func TestParamCollectorTrailingLineCommentFollowedByComment(t *testing.T) {
	t.Parallel()

	src := "component {\n\tfunction f(\n\t\tstring a // first note\n\t\t// second note\n\t) {\n\t\treturn a;\n\t}\n}\n"
	out := formatScriptRound3(t, src)

	if !strings.Contains(out, "string a // first note\n") {
		t.Fatalf("first trailing comment should remain on parameter line:\n%s", out)
	}

	if !strings.Contains(out, "// second note\n") {
		t.Fatalf("second comment should stay on its own line:\n%s", out)
	}

	if strings.Contains(out, "// first note // second note") {
		t.Fatalf("trailing comments were merged onto one line:\n%s", out)
	}

	// Verify formatted output is idempotent and valid syntax.
	out2 := formatScriptRound3(t, out)
	if out2 != out {
		t.Fatalf("not idempotent:\n--- first ---\n%s\n--- second ---\n%s", out, out2)
	}
}

func TestNestedEmptySQLParensNotDropped(t *testing.T) {
	t.Parallel()

	src := "<cfquery name=\"q\">\n\tSELECT (()) FROM dual\n</cfquery>\n"

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}
	defer tree.Close()

	opts := DefaultOptions()
	opts.QueryFormat = true
	opts.ParseQuery = func(b []byte) *sitter.Tree { return language.Parse(language.CFQuery, b, nil) }

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	s := string(out)
	if strings.Count(s, "(") != 2 || strings.Count(s, ")") != 2 {
		t.Fatalf("nested empty parens (()) were collapsed:\n%s", s)
	}
}

func TestMultiLineSilentNodeNotPulledIntoInlineRun(t *testing.T) {
	t.Parallel()

	src := "<div>hello<!--- line1\nline2 --->world</div>\n"

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}
	defer tree.Close()

	opts := DefaultOptions()

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	// Multi-line comment must not produce an unindented line inside an inline run.
	out2Tree := language.Parse(language.CFML, out, nil)
	if out2Tree == nil {
		t.Fatal("failed to reparse output")
	}
	defer out2Tree.Close()

	out2, err := Format(out, out2Tree, &opts)
	if err != nil {
		t.Fatalf("second Format failed: %v", err)
	}

	if !bytes.Equal(out2, out) {
		t.Fatalf("not idempotent:\n--- first ---\n%s\n--- second ---\n%s", out, out2)
	}
}

func TestMovedBlocksBoundsAndLineCounting(t *testing.T) {
	t.Parallel()

	if got := MovedBlocks(nil, nil); got != nil {
		t.Fatalf("MovedBlocks(nil, nil) = %v, want nil", got)
	}

	src := []byte("<div>\n<script>\nvar a = 1;\nvar b = 2;\n</script>\n<!---\ncomment line 1\ncomment line 2\n--->\n</div>\n")

	tree := language.Parse(language.CFML, src, nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}
	defer tree.Close()

	spans := MovedBlocks(src, tree)
	if len(spans) != 2 {
		t.Fatalf("MovedBlocks returned %d spans, want 2: %v", len(spans), spans)
	}

	if spans[0] != (LineSpan{First: 2, Last: 3}) {
		t.Errorf("spans[0] = %+v, want {2 3}", spans[0])
	}

	if spans[1] != (LineSpan{First: 5, Last: 8}) {
		t.Errorf("spans[1] = %+v, want {5 8}", spans[1])
	}

	// Shorter src slice than tree byte range must not panic.
	_ = MovedBlocks(src[:5], tree)
}
