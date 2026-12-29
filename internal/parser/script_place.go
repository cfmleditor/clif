package parser

import "strings"

// scriptPlace is what stands in script at a cursor.
type scriptPlace uint8

const (
	placeNone scriptPlace = iota // not script
	placeCode
	placeString
	placeComment
)

// InScriptCode reports whether the byte column char of line is in script and
// not in one of its strings. A comment counts: InComment tells it apart.
func (pr *ParseResult) InScriptCode(content string, line, char int) bool {
	place := pr.scriptPlaceAt(content, line, char)

	return place == placeCode || place == placeComment
}

// InComment reports whether the byte column char of line is inside a comment
// that ColdFusion does not run: `// …` up to its line's end, `/* … */` in
// script, or `<!--- … --->`. An HTML comment is not one, its tags and `#…#`
// being run.
func (pr *ParseResult) InComment(content string, line, char int) bool {
	if pr.Content != content {
		return false
	}

	switch pr.scriptPlaceAt(content, line, char) {
	case placeComment:
		return true
	case placeCode, placeString:
		return false
	case placeNone:
	}

	cursor, from := pr.byteOffsetAt(line, char), 0
	if cursor < 0 {
		return false
	}

	// In a string of script "<!---" opens nothing.
	regions := pr.scriptRegions()
	for i := range regions {
		if r := &regions[i]; r.Kind == RegionScript && !r.Island && r.Offset+len(r.Text) <= cursor {
			from = max(from, r.Offset+len(r.Text))
		}
	}

	for from < cursor {
		open := strings.Index(content[from:cursor], "<!---")
		if open < 0 {
			return false
		}

		end, closed := CFMLCommentEnd(content, from+open)
		if end > cursor || !closed {
			return true
		}

		from = end
	}

	return false
}

// scriptPlaceAt is what the byte column char of line stands in.
func (pr *ParseResult) scriptPlaceAt(content string, line, char int) scriptPlace {
	region := pr.scriptRegionAt(content, line, char)
	if region == nil {
		return placeNone
	}

	cursor := pr.byteOffsetAt(line, char)
	start := region.Offset

	if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
		from, _ := pr.lineStartsTable().Span(scope.Start, scope.End, len(content))
		start = min(max(start, from), cursor)
	}

	scanner := NewScriptScanner(region.Text[start-region.Offset:])

	for {
		tok := scanner.next()
		if tok.Kind == TokEOF || start+tok.Offset >= cursor {
			return placeCode
		}

		end := start + tok.Offset + len(tok.Value)

		switch tok.Kind {
		case TokString:
			if cursor < end {
				return placeString
			}
		case TokLineComment:
			// The cursor at its end still writes it.
			if cursor <= end {
				return placeComment
			}
		case TokBlockComment, TokCFComment:
			if cursor < end || cursor == end && !strings.HasSuffix(tok.Value, "*/") && !strings.HasSuffix(tok.Value, "--->") {
				return placeComment
			}
		default:
		}
	}
}
