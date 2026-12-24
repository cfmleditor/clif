package mcp

import "testing"

func TestLimitOrClampsUpperBound(t *testing.T) {
	if got := limitOr(0); got != defaultTaskLimit {
		t.Fatalf("limitOr(0) = %d, want %d", got, defaultTaskLimit)
	}

	if got := limitOr(50); got != 50 {
		t.Fatalf("limitOr(50) = %d, want 50", got)
	}

	if got := limitOr(999999); got != maxTaskLimit {
		t.Fatalf("limitOr(999999) = %d, want %d", got, maxTaskLimit)
	}
}
