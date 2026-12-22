package lex

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// TestIndexFoldFromAgreesWithAScan holds the search, which looks ahead a window
// at a time, to a plain comparison at every offset, on texts longer than a
// window that use one letter case, the other, or both.
func TestIndexFoldFromAgreesWithAScan(t *testing.T) {
	plain := func(s, sub string, from int) int {
		for i := from; i+len(sub) <= len(s); i++ {
			if strings.EqualFold(s[i:i+len(sub)], sub) {
				return i
			}
		}

		return -1
	}

	rnd := rand.New(rand.NewPCG(1, 2))

	for _, letters := range []string{"abf ", "ABF ", "aAbBfF .", "f", "x\u017f f\u212a"} {
		runes := []rune(letters)

		for range 60 {
			var b strings.Builder

			for want := rnd.IntN(3 * anchorWindow); b.Len() < want; {
				// Runs of one byte put matches either side of a window's edge.
				b.WriteString(strings.Repeat(letters[:1], rnd.IntN(2)*rnd.IntN(3000)))
				b.WriteRune(runes[rnd.IntN(len(runes))])
			}

			s := b.String()

			for _, sub := range []string{"f", "fa", "Baf", "bb", "zz", ".", "fk", "\u017f"} {
				from := rnd.IntN(len(s) + 2)
				if got, want := IndexFoldFrom(s, sub, from), plain(s, sub, from); got != want {
					t.Fatalf("IndexFoldFrom(%d bytes of %q, %q, %d) = %d, want %d", len(s), letters, sub, from, got, want)
				}
			}
		}
	}
}

// TestAWalkOfEveryMatchIsLinear: each search looked for the letter case the
// text does not use to the end of it, so a walk of a file's matches was
// quadratic. 2MB took seconds; it takes milliseconds.
func TestAWalkOfEveryMatchIsLinear(t *testing.T) {
	for _, word := range []string{"function ", "FUNCTION "} {
		text := strings.Repeat(word, 1<<18)
		start, n := time.Now(), 0

		for i := IndexFold(text, "function"); i >= 0; i = IndexFoldFrom(text, "function", i+8) {
			n++
		}

		if took := time.Since(start); n != 1<<18 || took > 2*time.Second {
			t.Errorf("%q: %d matches in %v, want %d in well under 2s", word, n, took, 1<<18)
		}
	}
}
