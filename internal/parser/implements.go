package parser

import "strings"

// SplitList splits a comma-separated attribute value (`implements="A, b.C"`)
// into its trimmed, non-empty items.
func SplitList(value string) []string {
	var out []string

	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}

	return out
}

// setExtends records what an extends attribute names. An interface may extend
// several, comma-separated: the first is Extends and the rest join Implements,
// which every walk of the supertypes follows beside it.
func (pr *ParseResult) setExtends(value string) {
	if value == "" {
		return
	}

	if strings.IndexByte(value, ',') < 0 {
		pr.Extends = value

		return
	}

	if names := SplitList(value); len(names) > 0 {
		pr.Extends = names[0]
		pr.Implements = append(names[1:len(names):len(names)], pr.Implements...)
	}
}
