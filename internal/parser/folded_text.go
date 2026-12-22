package parser

import "strings"

// FoldedText is the rest of the scanner's tokens, comments skipped, in lower
// case and each followed by sep, with every string in double quotes: two
// pieces of code that differ only in spacing, case, comments and quote style
// have the same one.
func (s *Scanner) FoldedText(sep byte) string {
	var b strings.Builder

	for t := s.NextSkipComments(); t.Kind != TokEOF; t = s.NextSkipComments() {
		v := t.Value
		if t.Kind == TokString && len(v) > 1 {
			v = `"` + v[1:len(v)-1] + `"`
		}

		b.WriteString(strings.ToLower(v))
		b.WriteByte(sep)
	}

	return b.String()
}
