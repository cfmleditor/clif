package unresolved

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/testutil"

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
		"calls on another function's locals": {"T.cfc", func(n int) string {
			var b strings.Builder

			b.WriteString("component {\n  function f(a) {\n")

			for i := range n {
				fmt.Fprintf(&b, "    var v%d = a;\n", i)
			}

			b.WriteString("  }\n  function g(a) {\n")

			for i := range n {
				fmt.Fprintf(&b, "    v%d.get%d(a);\n", i, i)
			}

			b.WriteString("  }\n}\n")

			return b.String()
		}},
		"guarded calls": {"T.cfc", inFunction(func(i int) string {
			return fmt.Sprintf("    if (structKeyExists(a, 'k%d')) { a.k%d(); }\n", i, i)
		})},
		"calls in callbacks": {"T.cfc", inFunction(func(i int) string {
			return fmt.Sprintf("    a.each(function(x%d) { x%d.go%d(); });\n", i, i, i)
		})},
		"calls in many functions": {"T.cfc", func(n int) string {
			var b strings.Builder

			b.WriteString("component {\n")

			for i := range n {
				fmt.Fprintf(&b, "  function f%d(a) { var x%d = g%d(); x%d.go(); f%d(a).z(); }\n", i, i, i, i, i+1)
			}

			b.WriteString("}\n")

			return b.String()
		}},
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

			// Linear code measures 1 to 5 here, and code that is quadratic in one
			// cheap step 7 to 12: at 9 such a step passed on some machines. Three
			// shapes measure more on a busy machine, and 12 or more when quadratic.
			limit := 6.5

			switch name {
			case "guarded calls", "calls in callbacks", "calls in many functions":
				limit = 9
			}

			testutil.AssertCostRatio(t, "4x the input", limit, func() (small, large float64) {
				small, large = float64(measure(1500)), float64(measure(6000))

				// 50ms of the large run are not counted, so that inputs too small to
				// time well are not judged by it.
				return small, max(0, large-float64(50*time.Millisecond))
			})
		})
	}
}
