package formatter

import (
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/testutil"
)

// Refusing a file that does not parse takes time in step with its size. The
// formatter used to go on formatting the broken tree, walking it child by
// child, after it had already recorded the error: thousands of unclosed
// parentheses took twenty seconds to report.
func TestRefusingABrokenFileScalesLinearly(t *testing.T) {
	measure := func(n int) time.Duration {
		src := "component {\n  function f(a) {\n" + strings.Repeat("    x = foo(a, (b\n", n) + "  }\n}\n"
		opts := stdOpts()
		quickest := time.Duration(1<<63 - 1)

		for range 3 {
			start := time.Now()

			if _, err := formatSrc(t, src, &opts); err == nil {
				t.Fatal("the file formatted; it needs to be one that does not parse")
			}

			quickest = min(quickest, time.Since(start))
		}

		return quickest
	}

	testutil.AssertCostRatio(t, "4x the input", 9, func() (small, large float64) {
		small, large = float64(measure(750)), float64(measure(3000))

		// 50ms of the large run are not counted, so that inputs too small to
		// time well are not judged by it.
		return small, max(0, large-float64(50*time.Millisecond))
	})
}
