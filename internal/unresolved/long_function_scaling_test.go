package unresolved

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A scan's time follows the length of a function, not its square: each call
// used to search the whole function, or the file, again for the assignments
// that type its receiver. A ratio of the quickest of three runs, so a busy
// machine moves both sides together: four times the input is about four times
// the work when linear, and sixteen when quadratic.
func TestAScanScalesWithTheLengthOfAFunction(t *testing.T) {
	inFunction := func(line func(int) string) func(int) string {
		return func(n int) string {
			var b strings.Builder

			b.WriteString("component {\n  function f(a) {\n")

			for i := range n {
				b.WriteString(line(i))
			}

			b.WriteString("  }\n}\n")

			return b.String()
		}
	}

	shapes := map[string]struct {
		file    string
		content func(int) string
	}{
		"calls on an untyped receiver": {"T.cfc", inFunction(func(i int) string {
			return fmt.Sprintf("    var v%d = variables.svc.get%d(a);\n", i, i)
		})},
		"a local per created component": {"T.cfc", inFunction(func(i int) string {
			if i%2 == 1 {
				return ""
			}

			return fmt.Sprintf("    var o%d = createObject('component','M');\n    o%d.run();\n", i, i)
		})},
		"tag statements on one line": {"T.cfm", func(n int) string {
			var b strings.Builder

			for i := range n {
				fmt.Fprintf(&b, "<cfset v%d = a.b%d()>", i, i)
			}

			return b.String()
		}},
	}

	for name, shape := range shapes {
		t.Run(name, func(t *testing.T) {
			measure := func(n int) time.Duration {
				path := filepath.Join(t.TempDir(), shape.file)
				if err := os.WriteFile(path, []byte(shape.content(n)), 0o600); err != nil {
					t.Fatal(err)
				}

				quickest := time.Duration(1<<63 - 1)

				for range 3 {
					start := time.Now()

					Scan(vfs.OS{}, []string{path}, []string{path}, &Options{WorkspaceFolders: []string{filepath.Dir(path)}})

					quickest = min(quickest, time.Since(start))
				}

				return quickest
			}

			small, large := measure(1500), measure(6000)
			t.Logf("%v, then %v for four times the input", small, large)

			if large > 9*small+50*time.Millisecond {
				t.Errorf("four times the input took %v against %v", large, small)
			}
		})
	}
}
