package lex

import (
	"strings"
	"unsafe"
)

// IndexFold is strings.Index, case-insensitive, without lowercasing s.
func IndexFold(s, substr string) int { return IndexFoldFrom(s, substr, 0) }

// IndexFoldBytes is IndexFold on a byte slice without copying b into a string.
// The view never escapes IndexFoldFrom and b is never mutated.
func IndexFoldBytes(b []byte, substr string) int {
	if len(b) == 0 {
		if substr == "" {
			return 0
		}

		return -1
	}

	return IndexFoldFrom(unsafe.String(unsafe.SliceData(b), len(b)), substr, 0) //nolint:gosec // read-only view scoped to IndexFoldFrom
}

// anchorWindow is how far ahead one look for a byte goes. Looked for to the end
// of the text, a letter case the text does not use cost the rest of the file
// at each call, so a loop over the matches in a file was quadratic.
const anchorWindow = 4096

// anchor is where a byte was found at or after a position, or, when it was
// not, how far the text holds none.
type anchor struct {
	at    int
	found bool
}

func nextAnchor(s string, c byte, from int) anchor {
	end := min(from+anchorWindow, len(s))
	if i := strings.IndexByte(s[from:end], c); i >= 0 {
		return anchor{at: from + i, found: true}
	}

	return anchor{at: end}
}

// IndexFoldFrom is IndexFold starting at byte offset from.
//
// The first-byte check before each EqualFold is what makes it worth using on a
// hot path: EqualFold on a two-byte needle is a function call, and skipping it
// for every position whose first byte cannot match turns the common case into a
// byte comparison. Folding the first byte by hand (rather than EqualFold on one
// byte) keeps that check inlineable.
func IndexFoldFrom(s, substr string, from int) int {
	if substr == "" {
		return max(from, 0)
	}

	from = max(from, 0)

	last := len(s) - len(substr) // the last start a match fits at
	if last < from {
		return -1
	}

	// Candidates are found with IndexByte, which is vectorised, rather than by
	// testing every byte, and on the needle's rarest byte rather than its
	// first: "include" is searched for by its 'u', since an 'i' is in every
	// other identifier and each one cost an EqualFold. That is only sound for
	// an ASCII needle, whose case-insensitive matches are byte for byte — a
	// rune folding to an ASCII letter is longer than one byte, so it cannot
	// stand in a slice the needle's length. Any other needle is searched for
	// by its first byte, as lowerASCII always matched it.
	k := 0
	if IsASCII(substr) {
		k = rarestByte(substr)
	}

	lo := LowerASCII(substr[k])
	up := lo

	if lo >= 'a' && lo <= 'z' {
		up = lo - 32
	}

	hay := s[:last+k+1] // where the anchor byte of a fitting start can be
	atLo, atUp := anchor{at: -1}, anchor{at: -1}

	// For an ASCII needle the first and last bytes are compared inline before
	// EqualFold is called: an anchor byte is common enough in code that the
	// call per candidate was most of the search.
	ascii := k > 0 || IsASCII(substr)
	first, final := LowerASCII(substr[0]), LowerASCII(substr[len(substr)-1])

	for p := from + k; p <= last+k; {
		if atLo.at < p || atLo.at == p && !atLo.found {
			atLo = nextAnchor(hay, lo, p)
		}

		j, found := atLo.at, atLo.found

		if up != lo {
			if atUp.at < p || atUp.at == p && !atUp.found {
				atUp = nextAnchor(hay, up, p)
			}

			if atUp.at < j || atUp.at == j && atUp.found {
				j, found = atUp.at, atUp.found
			}
		}

		if !found {
			if j >= len(hay) {
				return -1
			}

			p = j

			continue
		}

		start := j - k
		if (!ascii || LowerASCII(s[start]) == first && LowerASCII(s[start+len(substr)-1]) == final) &&
			strings.EqualFold(s[start:start+len(substr)], substr) {
			return start
		}

		p = j + 1
	}

	return -1
}

// IsASCII reports whether every byte in s is < 0x80.
func IsASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}

	return true
}

// letterFrequency orders the letters most common first, as measured over the
// 28,000 .cfc and .cfm files of the corpus and acmeweb: code is not English,
// and t, r and s are commoner, h and w rarer. The order only picks which byte
// of a needle to look for, so a poor pick costs speed, never a result.
const letterFrequency = "etrasncioludfmpgybhvqxwkjz"

// rarestByte is the offset of the byte of needle least likely to occur in
// source text: a rare letter, else a rare symbol or digit. Spaces and the
// punctuation code is full of are never chosen over anything else.
func rarestByte(needle string) int {
	best, bestRank := 0, -2

	for i := range len(needle) {
		c := LowerASCII(needle[i])

		rank := -1

		switch {
		case c >= 'a' && c <= 'z':
			rank = strings.IndexByte(letterFrequency, c)
		case c >= '0' && c <= '9':
			rank = 12
		case strings.IndexByte("$@!?%^`~|\\", c) >= 0:
			rank = 30
		}

		if rank > bestRank {
			best, bestRank = i, rank
		}
	}

	return best
}

// ScanWord scans an ASCII identifier ([A-Za-z_]\w*) starting at s[i] and
// returns its end offset and true, or (i, false) if s[i] cannot start one.
func ScanWord(s string, i int) (int, bool) {
	if i >= len(s) || !IsWordStart(s[i]) {
		return i, false
	}

	j := i + 1
	for j < len(s) && IsWord(s[j]) {
		j++
	}

	return j, true
}

// IsWordIdent reports whether s is a non-empty ASCII identifier ([A-Za-z_]\w*).
func IsWordIdent(s string) bool {
	end, ok := ScanWord(s, 0)

	return ok && end == len(s)
}

// MatchWordFoldAt reports whether s[i:] begins with word (ASCII
// case-insensitive) followed by a word boundary, returning the end offset.
func MatchWordFoldAt(s string, i int, word string) (int, bool) {
	end := i + len(word)
	if end > len(s) || !strings.EqualFold(s[i:end], word) {
		return i, false
	}

	if end < len(s) && IsWord(s[end]) {
		return i, false
	}

	return end, true
}

// AtWordBoundary reports whether i is at a left word boundary in s (start of
// string or preceded by a non-\w byte).
func AtWordBoundary(s string, i int) bool {
	return i == 0 || !IsWord(s[i-1])
}

// WordOccurrences returns every [start, end] span where word occurs as a
// whole ASCII word (case-insensitive) in s.
func WordOccurrences(s, word string) [][]int {
	if word == "" {
		return nil
	}

	var locs [][]int

	for pos := 0; pos < len(s); {
		i := IndexFoldFrom(s, word, pos)
		if i < 0 {
			break
		}

		end := i + len(word)
		if AtWordBoundary(s, i) && (end == len(s) || !IsWord(s[end])) {
			locs = append(locs, []int{i, end})
			pos = end
		} else {
			pos = i + 1
		}
	}

	return locs
}

// TrimRightRegexpSpace trims trailing Go-regexp \s bytes from s.
func TrimRightRegexpSpace(s string) string {
	end := len(s)
	for end > 0 && IsRegexpSpace(s[end-1]) {
		end--
	}

	return s[:end]
}

// ClosingQuote returns the byte offset of the quote closing the string literal
// opened at s[i], honouring CFML/SQL doubled-quote escapes ("" or ”), or -1
// when the literal does not close.
func ClosingQuote(s string, i int) int {
	if i < 0 || i >= len(s) {
		return -1
	}

	q := s[i]

	for j := i + 1; j < len(s); j++ {
		if s[j] != q {
			continue
		}

		if j+1 < len(s) && s[j+1] == q {
			j++

			continue
		}

		return j
	}

	return -1
}
