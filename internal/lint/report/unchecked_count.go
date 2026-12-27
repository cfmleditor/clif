package report

import "strings"

// WithoutUncheckedCount is s without each `; N calls not checked` (or
// `; N inherited calls not checked`), as ReplaceAllString of
// `; \d+ (?:inherited )?calls? not checked` with "" did.
func WithoutUncheckedCount(s string) string {
	if !strings.Contains(s, "; ") {
		return s
	}

	var b strings.Builder

	for i := 0; i < len(s); {
		if n := uncheckedCountAt(s[i:]); n > 0 {
			i += n

			continue
		}

		b.WriteByte(s[i])

		i++
	}

	return b.String()
}

// uncheckedCountAt is the length of the `; N [inherited ]call[s] not checked`
// that starts s, or 0.
func uncheckedCountAt(s string) int {
	rest, ok := strings.CutPrefix(s, "; ")
	if !ok {
		return 0
	}

	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}

	if digits == 0 {
		return 0
	}

	rest = rest[digits:]

	rest, ok = strings.CutPrefix(rest, " ")
	if !ok {
		return 0
	}

	rest = strings.TrimPrefix(rest, "inherited ")

	rest, ok = strings.CutPrefix(rest, "call")
	if !ok {
		return 0
	}

	rest = strings.TrimPrefix(rest, "s")

	rest, ok = strings.CutPrefix(rest, " not checked")
	if !ok {
		return 0
	}

	return len(s) - len(rest)
}
