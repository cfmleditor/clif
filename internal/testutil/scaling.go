package testutil

import (
	"testing"
	"time"
)

const (
	ratioAttempts = 3
	ratioPause    = 300 * time.Millisecond
)

// AssertCostRatio fails when the second cost measure returns is more than limit
// times the first in every one of a few attempts. It is for tests that time two
// inputs and compare them, to tell linear work from quadratic.
//
// Taking the best of several rounds is not enough by itself: a shared runner can
// be held up for longer than all the rounds of one input together, and that
// slows one side alone. Such a stall passes, so both sides are measured again
// after a pause. Work that really grows too fast is over the limit every time,
// so it still fails, only later.
//
// measure does all the timing, both inputs in one call, so an attempt never
// compares against a cost from an earlier one.
func AssertCostRatio(tb testing.TB, what string, limit float64, measure func() (small, large float64)) {
	tb.Helper()

	assertCostRatio(tb, what, limit, ratioPause, measure)
}

func assertCostRatio(tb testing.TB, what string, limit float64, pause time.Duration, measure func() (small, large float64)) {
	tb.Helper()

	for attempt := 1; ; attempt++ {
		small, large := measure()
		if small <= 0 {
			tb.Errorf("%s: measured nothing (%.0f against %.0f)", what, small, large)

			return
		}

		tb.Logf("%s: %.2fx the cost (%.0f against %.0f), limit %.2fx", what, large/small, large, small, limit)

		if large <= limit*small {
			return
		}

		if attempt == ratioAttempts {
			tb.Errorf("%s: over %.2fx the cost in each of %d attempts, the last %.2fx (%.0f against %.0f)",
				what, limit, attempt, large/small, large, small)

			return
		}

		time.Sleep(time.Duration(attempt) * pause)
	}
}

// NsPerRun is the time one call of run takes, in nanoseconds: the best of five
// rounds, each repeating it for long enough to time. A clock can step by more
// than a quick call takes (Windows' does), and timing one call then reads zero.
// The best round is the one least disturbed by whatever else was running.
func NsPerRun(run func()) float64 {
	best := 0.0

	for range 5 {
		n := 0
		start := time.Now()

		for n == 0 || time.Since(start) < 20*time.Millisecond {
			run()

			n++
		}

		if ns := float64(time.Since(start).Nanoseconds()) / float64(n); best == 0 || ns < best {
			best = ns
		}
	}

	return best
}
