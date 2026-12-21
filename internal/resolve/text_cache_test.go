package resolve

import (
	"slices"
	"strconv"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// TestATextStillAskedAboutKeepsItsSlot: a text asked for between others stays
// in the cache past as many new ones as it has slots, and one nobody asks for
// again gives up its slot.
func TestATextStillAskedAboutKeepsItsSlot(t *testing.T) {
	c := &textCache[int]{}
	builds := map[string]int{}
	ask := func(text string) {
		c.of(text, func(s string) int {
			builds[s]++

			return len(s)
		})
	}

	ask("idle")
	ask("busy")

	for i := range 3 * textCacheSlots {
		ask("other" + strconv.Itoa(i))
		ask("busy")
	}

	ask("idle")

	if builds["busy"] != 1 {
		t.Errorf("the text in use was built %d times, want 1", builds["busy"])
	}

	if builds["idle"] != 2 {
		t.Errorf("the idle text was built %d times, want 2", builds["idle"])
	}
}

// TestACacheOfTextsAllInUseStillTakesANewOne: with every slot asked for again,
// the oldest makes way rather than the search for a slot going on for good.
func TestACacheOfTextsAllInUseStillTakesANewOne(t *testing.T) {
	c := &textCache[int]{}
	one := func(string) int { return 1 }

	for range 2 {
		for i := range textCacheSlots {
			c.of(strconv.Itoa(i), one)
		}
	}

	c.of("new", one)

	if got := c.of("new", func(string) int { return 2 }); got != 1 {
		t.Error("the new text was not kept")
	}
}

// TestTokenizeReturnsItsOwnTokens: tokenize reads into a buffer it reuses, so
// a list it returned must not change when it reads the next text, and holds no
// more than its tokens.
func TestTokenizeReturnsItsOwnTokens(t *testing.T) {
	first := tokenize("a = b + c;")
	before := slices.Clone(first)

	for range 8 {
		tokenize("x( 'y', z ); q = { r: 1, s: 2 };")
	}

	if !slices.Equal(first, before) {
		t.Errorf("the tokens changed to %v, want %v", first, before)
	}

	if len(first) != cap(first) || len(first) != 6 || first[5].Kind != parser.TokSemicolon {
		t.Errorf("%d tokens with room for %d, want 6 and 6", len(first), cap(first))
	}
}
