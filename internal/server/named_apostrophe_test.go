package server

import "testing"

// TestAnApostropheInTextOpensNoString holds the quote a name is typed in to the
// one that opened it, where a word earlier on the line has an apostrophe.
func TestAnApostropheInTextOpensNoString(t *testing.T) {
	t.Parallel()

	const closed = "closed"

	// Each line, and what is typed after the quote still open at its end.
	for line, want := range map[string]string{
		`<p>don't</p> <cfset a = getInstance( "Us`: "Us",
		`/* it's */ var a = getInstance( 'Us`:      "Us",
		`getInstance( 'it''s`:                      "it''s",
		`x = 'a' & 'b`:                             "b",
		`'Us`:                                      "Us",
		`<p>don't`:                                 closed,
		`x = "it's" & y`:                           closed,
	} {
		content, got := "don't\n"+line, closed
		if at := openQuoteOnLine(content, len(content)); at >= 0 {
			got = content[at+1:]
		}

		if got != want {
			t.Errorf("%s: %q is open, want %q", line, got, want)
		}
	}
}
