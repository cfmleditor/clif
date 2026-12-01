package lint

import (
	"regexp"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// anchoredScan finds what a regular expression finds, faster, for a pattern
// that begins with one of a few words. A pattern opening with `\b` or
// `(?:^|[^\w.])`, or under (?i), gives Go's regexp no literal prefix, so it
// tries a match at every byte of the text. anchoredScan finds each word with
// parser.IndexFoldFrom instead and runs the pattern, anchored with \A, only
// where one starts. Each use has a test holding it to the pattern it replaced.
type anchoredScan struct {
	// full is the pattern replaced, used for a text holding a rune (?i)
	// folds onto an ASCII letter (see hasFoldRune).
	full *regexp.Regexp

	// words are where a match's text can begin. Each is ASCII.
	words []string

	// tail is full from the word on, anchored with \A.
	tail *regexp.Regexp

	// at says whether the text around the word at i lets a match begin
	// there, and where that match starts: i itself, or the separator the
	// pattern reads before the word. That separator must be one no match
	// ends on, so it cannot belong to the match before.
	at func(s string, i int) (start int, ok bool)
}

// atWordBoundary is anchoredScan.at for a pattern opening `\b` before a word:
// Go's \b is ASCII.
func atWordBoundary(s string, i int) (int, bool) {
	return i, i == 0 || !lex.IsWord(s[i-1])
}

// hasFoldRune reports whether s holds ſ (U+017F) or the Kelvin sign (U+212A),
// the runes (?i) matches to the ASCII letters s and k, and \w and [a-z] under
// (?i) take in. Without them, a (?i) pattern's letters match ASCII alone, as
// IndexFoldFrom finds them.
func hasFoldRune(s string) bool {
	return strings.ContainsRune(s, 'ſ') || strings.ContainsRune(s, 'K')
}

// findAll is a.full.FindAllStringSubmatchIndex(s, n).
func (a *anchoredScan) findAll(s string, n int) [][]int {
	if n == 0 {
		return nil
	}

	if hasFoldRune(s) {
		return a.full.FindAllStringSubmatchIndex(s, n)
	}

	next := make([]int, len(a.words))
	for k := range next {
		next[k] = -2 // not yet searched
	}

	var out [][]int

	for pos := 0; ; {
		// The nearest word at or after pos.
		i := -1

		for k, w := range a.words {
			if next[k] != -1 && next[k] < pos {
				next[k] = parser.IndexFoldFrom(s, w, pos)
			}

			if nk := next[k]; nk >= 0 && (i < 0 || nk < i) {
				i = nk
			}
		}

		if i < 0 {
			return out
		}

		pos = i + 1

		start, ok := a.at(s, i)
		if !ok {
			continue
		}

		m := a.tail.FindStringSubmatchIndex(s[i:])
		if m == nil {
			continue
		}

		for k := range m {
			if m[k] >= 0 {
				m[k] += i
			}
		}

		m[0] = start
		out = append(out, m)

		if n > 0 && len(out) == n {
			return out
		}

		pos = m[1]
	}
}

// findIndex is a.full.FindStringIndex(s).
func (a *anchoredScan) findIndex(s string) []int {
	if m := a.findAll(s, 1); m != nil {
		return m[0][:2]
	}

	return nil
}
