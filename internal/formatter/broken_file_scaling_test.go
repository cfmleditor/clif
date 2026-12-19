package formatter

import (
	"strings"
	"testing"
	"time"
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

	small, large := measure(750), measure(3000)
	t.Logf("%v, then %v for four times the input", small, large)

	if large > 9*small+50*time.Millisecond {
		t.Errorf("four times the input took %v against %v", large, small)
	}
}
