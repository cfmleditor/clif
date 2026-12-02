package formatter

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/language"
)

func TestLongBinaryChainFormatsQuickly(t *testing.T) {
	const terms = 350

	var b strings.Builder

	b.WriteString("component {\n\tfunction f() {\n\t\tvar s = a0")

	for i := 1; i < terms; i++ {
		if i == terms/2 {
			b.WriteString(" // keep-me\n\t\t\t& ")
		} else {
			b.WriteString(" & ")
		}

		fmt.Fprintf(&b, "a%d", i)
	}

	b.WriteString(";\n\t}\n}\n")

	src := []byte(b.String())

	tree := language.Parse(language.CFScript, src, nil)
	defer tree.Close()

	opts := DefaultOptions()

	start := time.Now()
	out, err := Format(src, tree, &opts)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("Format error: %v", err)
	}

	if !strings.Contains(string(out), "// keep-me") {
		t.Fatalf("expected line comment to be preserved")
	}

	if elapsed > 2*time.Second {
		t.Fatalf("Format took %v on %d-term binary chain; expected O(N) comment checks", elapsed, terms)
	}
}
