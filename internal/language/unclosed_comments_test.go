package language

import (
	"strings"
	"testing"
)

// The grammar's scanner reads to the end of the file for each unclosed comment,
// so a file of thousands of them is refused rather than parsed for seconds.
func TestAFileOfUnclosedCommentsIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		src    string
		parsed bool
	}{
		"at the limit":    {strings.Repeat("<!--- x\n", maxUnclosedComments), true},
		"over the limit":  {strings.Repeat("<!--- x\n", maxUnclosedComments+1), false},
		"as many, closed": {strings.Repeat("<!--- x --->\n", 3*maxUnclosedComments), true},
		"more ends":       {strings.Repeat("--->\n", 3), true},
	} {
		tree := Parse(CFML, []byte(c.src), nil)

		if got := tree != nil; got != c.parsed {
			t.Errorf("%s: parsed %v, want %v", name, got, c.parsed)
		}

		if tree != nil {
			tree.Close()
		}
	}
}
