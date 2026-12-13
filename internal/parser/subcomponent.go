package parser

import "strings"

// SubcomponentBounds locates one named Lucee component following the main
// component. Duplicate names and incomplete declarations are ambiguous.
func SubcomponentBounds(src, name string) (start, end int, ok bool) {
	if name == "" {
		return 0, 0, false
	}

	open, _, found := ComponentDeclarationBounds(src)
	if !found {
		return 0, 0, false
	}

	if src[open] == '>' {
		tags := CFTags(src, "cfcomponent")
		if len(tags)%2 != 0 {
			return 0, 0, false
		}

		for i := 0; i < len(tags); i += 2 {
			if tags[i].Close || !tags[i+1].Close {
				return 0, 0, false
			}

			id, _ := tags[i].Attr("name")
			if i == 0 || !strings.EqualFold(id, name) {
				continue
			}

			if ok {
				return 0, 0, false
			}

			start, end, ok = tags[i].Start, tags[i+1].End, true
		}

		return start, end, ok
	}

	for offset := 0; offset < len(src); {
		rest := src[offset:]
		sc := NewScriptScanner(rest)

		first := sc.NextSkipComments()
		if first.Kind == TokEOF {
			break
		}

		if first.Kind != TokIdent || !identEq(first.Value, "component") {
			return 0, 0, false
		}

		closeAt, tagged, complete := ComponentBodyEnd(rest)
		if !complete || tagged {
			return 0, 0, false
		}

		if offset != 0 {
			id := ""
			count := 0

			skipFunctionAttrs(sc, func(attr, v Token) {
				if identEq(attr.Value, "name") {
					count++
					id = unquote(v.Value)
				}
			})

			if count > 1 || sc.PeekSkipComments().Kind != TokLBrace {
				return 0, 0, false
			}

			if strings.EqualFold(id, name) {
				if ok {
					return 0, 0, false
				}

				start, end, ok = offset+first.Offset, offset+closeAt+1, true
			}
		}

		offset += closeAt + 1
	}

	return start, end, ok
}
