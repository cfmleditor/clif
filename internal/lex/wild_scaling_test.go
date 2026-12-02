package lex

import (
	"strings"
	"testing"
	"time"
)

func TestWildMatchAtNonMatchingScalesLinearly(t *testing.T) {
	w := Wild{
		Accept: func(c byte) bool { return c >= 'a' && c <= 'z' },
		Least:  1,
	}

	s := strings.Repeat("a", 15000)

	for _, tc := range []struct {
		name   string
		pieces []string
	}{
		{name: "two pieces", pieces: []string{"a", "z"}},
		{name: "three pieces", pieces: []string{"a", "a", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var memo WildMemo

			start := time.Now()

			for pos := range len(s) {
				if _, ok := w.MatchAt(s, tc.pieces, pos, &memo, true); ok {
					t.Fatalf("unexpected match at %d", pos)
				}
			}

			if elapsed := time.Since(start); elapsed > 1*time.Second {
				t.Fatalf("Wild.MatchAt took %v across %d starts; expected linear time", elapsed, len(s))
			}
		})
	}
}
