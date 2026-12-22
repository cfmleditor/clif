package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"
)

// Each call site asks for its line, so finding one must not cost the length of
// the file above it: that made a scan quadratic in the size of its files.
func TestLineOfContentDoesNotWalkTheFile(t *testing.T) {
	small := strings.Repeat("x = foo.bar();\n", 1000)
	large := strings.Repeat("x = foo.bar();\n", 32000)

	testutil.AssertCostRatio(t, "lineOfContent, 32x the lines above", 8, func() (float64, float64) {
		return testutil.NsPerRun(func() { lineOfContent(small, 999) }),
			testutil.NsPerRun(func() { lineOfContent(large, 31999) })
	})
}
