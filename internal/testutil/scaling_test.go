package testutil

import (
	"fmt"
	"testing"
)

// recorder is a testing.TB that keeps what a check reported instead of failing.
type recorder struct {
	testing.TB

	failures []string
}

func (r *recorder) Helper()             {}
func (r *recorder) Logf(string, ...any) {}
func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// One held-up attempt is measured again; work over the limit every time, or
// work that was never measured, still fails.
func TestAssertCostRatioFailsOnlyWhenEveryAttemptIsOver(t *testing.T) {
	for name, tc := range map[string]struct {
		small    float64
		large    []float64
		attempts int
		fails    bool
	}{
		"within the limit":         {1, []float64{8}, 1, false},
		"at the limit":             {1, []float64{24}, 1, false},
		"held up once":             {1, []float64{203, 9}, 2, false},
		"held up twice":            {1, []float64{203, 40, 9}, 3, false},
		"quadratic, 64x each time": {1, []float64{64, 64, 64}, 3, true},
		"nothing measured":         {0, []float64{5}, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{TB: t}
			attempts := 0

			assertCostRatio(rec, name, 24, 0, func() (small, large float64) {
				attempts++

				return tc.small, tc.large[attempts-1]
			})

			if attempts != tc.attempts || (len(rec.failures) > 0) != tc.fails {
				t.Errorf("%d attempts and failures %q, want %d attempts and failing %v", attempts, rec.failures, tc.attempts, tc.fails)
			}
		})
	}
}

// A call quicker than a clock step still has a cost.
func TestNsPerRunTimesAQuickCall(t *testing.T) {
	calls := 0

	if ns := NsPerRun(func() { calls++ }); ns <= 0 || calls < 5 {
		t.Errorf("%.3fns over %d calls", ns, calls)
	}
}
