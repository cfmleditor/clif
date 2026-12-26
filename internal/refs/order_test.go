package refs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A search lists its references by file, then line, whichever worker finished
// first and however the parse grouped the calls: a reader diffs one run with
// another, and a trace follows only so many of the functions it finds.
func TestReferencesAreListedInOneOrder(t *testing.T) {
	dir := t.TempDir()

	for i := range 40 {
		var b strings.Builder

		b.WriteString("component {\n")

		// The earlier the file, the longer it takes to read.
		for j := range 6 {
			fmt.Fprintf(&b, "function f%d() { %s svc.targetXyz(); }\n", j, strings.Repeat("x = 1; ", (40-i)*20))
		}

		b.WriteString("}")

		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("C%02d.cfc", i)), []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r := testResolver(dir)
	inOrder := func(a, b Entry) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}

		return int(a.Line) - int(b.Line)
	}

	for name, entries := range map[string][]Entry{
		"Find":          Find(vfs.OS{}, []string{dir}, &Options{FuncName: "targetXyz", Resolver: r}),
		"FindCallsMany": FindCallsMany(nil, vfs.OS{}, []string{dir}, []string{"targetXyz"}, "", nil, nil, r)["targetxyz"],
		"Trace":         Trace(vfs.OS{}, []string{dir}, &Options{FuncName: "targetXyz", Resolver: r}),
	} {
		if len(entries) != 240 {
			t.Errorf("%s: %d references, want 240", name, len(entries))
		}

		if !slices.IsSortedFunc(entries, inOrder) {
			t.Errorf("%s: references are not in file and line order", name)
		}
	}
}
