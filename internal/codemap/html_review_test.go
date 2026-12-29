package codemap

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestReviewViewerEscaping(t *testing.T) {
	in := "\"</script><!--&\u2028\u2029\""

	var escaped bytes.Buffer

	bw := bufio.NewWriter(&escaped)
	if err := writeJSONForScript(bw, []byte(in)); err != nil {
		t.Fatal(err)
	}

	if err := bw.Flush(); err != nil {
		t.Fatal(err)
	}

	out := escaped.String()

	if strings.ContainsAny(out, "<>&\u2028\u2029") {
		t.Errorf("unescaped: %q", out)
	}

	var a, b string
	if json.Unmarshal([]byte(in), &a) != nil || json.Unmarshal([]byte(out), &b) != nil || a != b {
		t.Errorf("%q no longer reads as %q", out, in)
	}

	// A title naming a placeholder is only a title.
	var buf bytes.Buffer

	m := &Map{Root: "/x", Level: LevelFunction}
	if err := m.WriteHTML(&buf, HTMLOptions{Title: "__D3_BUNDLE__"}); err != nil {
		t.Fatal(err)
	}

	if n := strings.Count(buf.String(), d3Bundle); n != 1 {
		t.Errorf("the D3 bundle is in the page %d times", n)
	}
}
