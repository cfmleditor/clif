package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// SuppressionDirective records one inline suppression comment parsed from a
// file, the span of lines it covers, and how many findings it suppressed.
type SuppressionDirective struct {
	// Line is the 1-based line where the ignore directive appears.
	Line int
	// Code is the uppercased rule code, or "LINE" for a wildcard disable.
	Code string
	// TargetTag is the lowercased opening tag name directly below the
	// directive (e.g. "cfquery", "cfoutput"), or "" when not above a tag.
	TargetTag string
	// FileWide is true when the directive suppresses the entire file.
	FileWide bool
	// StartLine and EndLine are the inclusive 1-based lines covered by this
	// directive (meaningful when FileWide is false).
	StartLine int
	EndLine   int
	// Matched is the number of findings suppressed by this directive.
	Matched int
}

// LineSuppressions holds inline rule suppressions parsed from one source file.
// Line numbers are 1-based to match cflint.Location.Line.
type LineSuppressions struct {
	// byLine maps 1-based line number -> set of uppercased suppressed rule codes.
	byLine map[int]map[string]bool
	// fileWide holds uppercased rule codes suppressed for the whole file.
	fileWide map[string]bool
	// directives tracks each parsed directive in source order for unused and
	// misplaced suppression diagnostics.
	directives []SuppressionDirective
}

// Directives returns the parsed suppression directives in source order.
func (s *LineSuppressions) Directives() []SuppressionDirective {
	if s == nil {
		return nil
	}

	return s.directives
}

// ParseSuppressions extracts `@CFLintIgnore CODE1,CODE2` and
// `// cflint ignore:CODE1,CODE2` directives from content.
//
// Following CFLint's code-list rule, a code list stops at the first whitespace
// (so `@CFLintIgnore A, B` suppresses A only). A `// cflint ignore:` directive
// applies to the line it appears on; an `@CFLintIgnore` directive applies to
// its own line and the next non-blank line (or the entire file if placed before
// any code on line 1 or on the component header).
func ParseSuppressions(content string) *LineSuppressions {
	s := &LineSuppressions{
		byLine:   make(map[int]map[string]bool),
		fileWide: make(map[string]bool),
	}

	lines := strings.Split(content, "\n")
	for i, raw := range lines {
		lineNum := i + 1
		line := strings.TrimSuffix(raw, "\r")

		// 1. Inline `// cflint ignore:CODE1,CODE2` applies to this line.
		if codes := parseLineIgnore(line); len(codes) > 0 {
			s.addLine(lineNum, codes)
			s.recordDirectives(lineNum, codes, "", false, lineNum, lineNum)
		}

		// 2. Single-line `@CFLintIgnore CODE1,CODE2` or `<!--- CFLINT-DISABLE CODE1, CODE2 --->`
		// applies to this line and the next non-blank line.
		if codes := parseTagIgnore(line); len(codes) > 0 {
			s.addLine(lineNum, codes)
			tag, fw, endLine := s.addNextNonBlank(lines, i+1, codes)
			s.recordDirectives(lineNum, codes, tag, fw, lineNum, max(lineNum, endLine))
		}

		if codes := parseCFLintDisable(line); len(codes) > 0 {
			s.addLine(lineNum, codes)
			tag, fw, endLine := s.addNextNonBlank(lines, i+1, codes)
			s.recordDirectives(lineNum, codes, tag, fw, lineNum, max(lineNum, endLine))
		}
	}

	// 3. Multiline `<!--- ... @CFLintIgnore CODE ... --->` and `/* ... @CFLintIgnore CODE ... */` comments.
	s.parseMultilineBlockIgnores(content, lines, "<!---", "--->")
	s.parseMultilineBlockIgnores(content, lines, "/*", "*/")

	return s
}

func (s *LineSuppressions) addNextNonBlank(lines []string, startIdx int, codes []string) (targetTag string, fileWide bool, endLine int) {
	for next := startIdx; next < len(lines); next++ {
		trimmed := strings.TrimSpace(lines[next])
		if trimmed == "" {
			continue
		}

		s.addLine(next+1, codes)
		targetTag, fileWide, endLine = s.extendOverTarget(lines, next, trimmed, codes)

		return targetTag, fileWide, max(next+1, endLine)
	}

	return "", false, 0
}

// extendOverTarget extends a suppression placed directly above a multi-line
// opening tag, an enclosing tag element (e.g. `<cfquery>`, `<cftry>`, `<cfif>`,
// `<cffunction>`, `<cfscript>`, `<div>`, `<form>`), `<cfcomponent>`, or a script
// `component`/`function` declaration to cover that target's body. Void or
// self-closing tags without a matching closing tag only cover their own opening
// tag lines.
func (s *LineSuppressions) extendOverTarget(lines []string, startIdx int, trimmed string, codes []string) (targetTag string, fileWide bool, endLine int) {
	low := strings.ToLower(trimmed)

	// Script `component ... {` suppresses the whole component file.
	if isScriptComponentHeader(low) {
		s.addFileWide(codes)

		return "component", true, len(lines)
	}

	// Script `[access] [returntype] function name(...) {` covers the function body.
	if isScriptFunctionHeader(low) {
		endIdx := findBraceBlockEndLine(lines, startIdx)
		for l := startIdx; l <= endIdx; l++ {
			s.addLine(l+1, codes)
		}

		return "function", false, endIdx + 1
	}

	if !strings.HasPrefix(trimmed, "<") || strings.HasPrefix(trimmed, "</") || strings.HasPrefix(trimmed, "<!") {
		return "", false, startIdx + 1
	}

	// 1. Cover all lines of a multi-line opening tag `<tag \n ... >`.
	endTagIdx, closeCol, selfClosing := findTagClosePos(lines, startIdx)
	for l := startIdx + 1; l <= endTagIdx; l++ {
		s.addLine(l+1, codes)
	}

	tagName := extractLeadingTagName(low)
	if tagName == "" {
		return "", false, endTagIdx + 1
	}

	// 2. `<cfcomponent>` suppresses the entire component file.
	if tagName == "cfcomponent" {
		s.addFileWide(codes)

		return tagName, true, len(lines)
	}

	// 3. Cover the body of any paired opening tag (`<cfquery>`, `<cffunction>`,
	// `<cfscript>`, `<cftry>`, `<cfif>`, `<div>`, `<form>`, custom tags, etc.)
	// through its matching closing tag, respecting nesting and CFML comments.
	if selfClosing || isVoidTagForSuppress(tagName) {
		return tagName, false, endTagIdx + 1
	}

	if closeLine := findMatchingCloseTagLine(lines, endTagIdx, closeCol+1, tagName); closeLine >= startIdx {
		for l := endTagIdx + 1; l <= closeLine; l++ {
			s.addLine(l+1, codes)
		}

		return tagName, false, closeLine + 1
	}

	return tagName, false, endTagIdx + 1
}

func extractLeadingTagName(low string) string {
	if len(low) < 2 || low[0] != '<' {
		return ""
	}

	end := 1
	for end < len(low) && (isTagNameChar(low[end]) || low[end] == ':') {
		end++
	}

	return low[1:end]
}

// isVoidTagForSuppress lists common CFML and HTML tags that never have a
// matching closing tag so we avoid scanning ahead unnecessarily when they are
// written without a trailing `/>`.
func isVoidTagForSuppress(tagName string) bool {
	switch tagName {
	case "cfset", "cfparam", "cfreturn", "cfinclude", "cfargument", "cfproperty",
		"cfabort", "cfbreak", "cfcontinue", "cfdump", "cflocation", "cfheader",
		"cfcookie", "cfcontent", "cfexit", "cfimport", "cfrethrow", "cfthrow",
		"cfsetting", "cflog", "cftrace", "cfflush", "cfqueryparam", "cfprocparam",
		"cfprocresult", "cfhttpparam", "cfmailparam", "cfobject", "cfdirectory",
		"cffile", "input", "br", "hr", "img", "meta", "link":
		return true
	default:
		return false
	}
}

// findMatchingCloseTagLine scans forward from (startLine, startCol) to find the
// 0-based line index of the matching `</tagName>` for an opening tag at depth 1.
// Returns -1 if no matching closing tag exists before EOF.
func findMatchingCloseTagLine(lines []string, startLine, startCol int, tagName string) int {
	depth := 1
	inCFComment := false

	for l := startLine; l < len(lines); l++ {
		line := lines[l]

		col := 0
		if l == startLine {
			col = startCol
		}

		for col < len(line) {
			if inCFComment {
				if end := strings.Index(line[col:], "--->"); end >= 0 {
					col += end + 4
					inCFComment = false

					continue
				}

				break
			}

			if strings.HasPrefix(line[col:], "<!---") {
				inCFComment = true
				col += 5

				continue
			}

			if line[col] != '<' {
				col++

				continue
			}

			closing := col+1 < len(line) && line[col+1] == '/'
			nameStart := col + 1

			if closing {
				nameStart++
			}

			nameEnd := nameStart
			for nameEnd < len(line) {
				b := line[nameEnd]
				if b >= 'A' && b <= 'Z' {
					b += 'a' - 'A'
				}

				if !isTagNameChar(b) && b != ':' {
					break
				}

				nameEnd++
			}

			if nameEnd > nameStart && strings.EqualFold(line[nameStart:nameEnd], tagName) {
				if closing {
					depth--
					if depth == 0 {
						return l
					}
				} else if !isSelfClosingTagOnLine(line, nameEnd) {
					depth++
				}

				col = nameEnd

				continue
			}

			col++
		}
	}

	return -1
}

func isSelfClosingTagOnLine(line string, from int) bool {
	var quote byte

	for i := from; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}

			continue
		}

		if c == '"' || c == '\'' {
			quote = c

			continue
		}

		if c == '>' {
			return i > from && line[i-1] == '/'
		}
	}

	return false
}

func isScriptComponentHeader(low string) bool {
	if !strings.HasPrefix(low, "component") {
		return false
	}

	return len(low) == len("component") || !isTagNameChar(low[len("component")])
}

func isScriptFunctionHeader(low string) bool {
	idx := strings.Index(low, "function")
	if idx < 0 {
		return false
	}

	if idx > 0 && isTagNameChar(low[idx-1]) {
		return false
	}

	after := idx + len("function")
	if after < len(low) && isTagNameChar(low[after]) {
		return false
	}

	return strings.Contains(low[after:], "(")
}

func findBraceBlockEndLine(lines []string, startIdx int) int {
	depth := 0
	opened := false

	for l := startIdx; l < len(lines); l++ {
		line := lines[l]
		for i := range len(line) {
			switch line[i] {
			case '{':
				depth++
				opened = true
			case '}':
				depth--
				if opened && depth == 0 {
					return l
				}
			}
		}
	}

	return startIdx
}

func (s *LineSuppressions) addFileWide(codes []string) {
	for _, c := range codes {
		s.fileWide[c] = true
	}
}

func isTagNameChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// findTagClosePos returns the 0-based line index, column of the closing `>`,
// and whether the opening tag starting on lines[startIdx] is self-closing (`/>`).
func findTagClosePos(lines []string, startIdx int) (endLine, closeCol int, selfClosing bool) {
	var quote byte

	for l := startIdx; l < len(lines); l++ {
		line := lines[l]
		startCol := 0

		if l == startIdx {
			if lt := strings.IndexByte(line, '<'); lt >= 0 {
				startCol = lt + 1
			}
		}

		for i := startCol; i < len(line); i++ {
			c := line[i]
			if quote != 0 {
				if c == quote {
					quote = 0
				}

				continue
			}

			if c == '"' || c == '\'' {
				quote = c

				continue
			}

			if c == '>' {
				selfClosing = i > startCol && line[i-1] == '/'

				return l, i, selfClosing
			}
		}
	}

	return startIdx, len(lines[startIdx]), false
}

func (s *LineSuppressions) parseMultilineBlockIgnores(content string, lines []string, openTok, closeTok string) {
	pos := 0
	lineNum := 1 // 1-based line at pos; advanced incrementally so scanning is O(N)

	for {
		openRel := strings.Index(content[pos:], openTok)
		if openRel < 0 {
			return
		}

		openIdx := pos + openRel
		startLine := lineNum + strings.Count(content[pos:openIdx], "\n")

		closeRel := strings.Index(content[openIdx+len(openTok):], closeTok)
		if closeRel < 0 {
			return
		}

		closeEnd := openIdx + len(openTok) + closeRel + len(closeTok)
		body := content[openIdx+len(openTok) : openIdx+len(openTok)+closeRel]
		endLine := startLine + strings.Count(content[openIdx:closeEnd], "\n")

		pos = closeEnd
		lineNum = endLine

		if !strings.Contains(body, "@CFLintIgnore") {
			continue
		}

		codes := parseTagIgnore(body)
		if len(codes) == 0 {
			continue
		}

		for l := startLine; l <= endLine; l++ {
			s.addLine(l, codes)
		}

		tag, fw, targetEnd := s.addNextNonBlank(lines, endLine, codes)
		s.updateBlockDirectives(startLine, endLine, codes, tag, fw, max(endLine, targetEnd))
	}
}

func (s *LineSuppressions) recordDirectives(line int, codes []string, targetTag string, fileWide bool, startLine, endLine int) {
	for _, code := range codes {
		updated := false

		for i := range s.directives {
			d := &s.directives[i]
			if d.Line == line && d.Code == code {
				if targetTag != "" && d.TargetTag == "" {
					d.TargetTag = targetTag
				}

				if fileWide {
					d.FileWide = true
				}

				if startLine < d.StartLine || d.StartLine == 0 {
					d.StartLine = startLine
				}

				if endLine > d.EndLine {
					d.EndLine = endLine
				}

				updated = true

				break
			}
		}

		if !updated {
			s.directives = append(s.directives, SuppressionDirective{
				Line:      line,
				Code:      code,
				TargetTag: targetTag,
				FileWide:  fileWide,
				StartLine: startLine,
				EndLine:   endLine,
			})
		}
	}
}

func (s *LineSuppressions) updateBlockDirectives(startLine, endLine int, codes []string, targetTag string, fileWide bool, coverEnd int) {
	for _, code := range codes {
		found := false

		for i := range s.directives {
			d := &s.directives[i]
			if d.Code == code && d.Line >= startLine && d.Line <= endLine {
				d.TargetTag = targetTag
				if fileWide {
					d.FileWide = true
				}

				if startLine < d.StartLine || d.StartLine == 0 {
					d.StartLine = startLine
				}

				if coverEnd > d.EndLine {
					d.EndLine = coverEnd
				}

				found = true
			}
		}

		if !found {
			s.recordDirectives(startLine, []string{code}, targetTag, fileWide, startLine, coverEnd)
		}
	}
}

func (s *LineSuppressions) addLine(line int, codes []string) {
	m := s.byLine[line]
	if m == nil {
		m = make(map[string]bool, len(codes))
		s.byLine[line] = m
	}

	for _, c := range codes {
		m[c] = true
	}
}

// IsSuppressed reports whether rule code is suppressed on 1-based line,
// and records the hit on any matching directive(s).
func (s *LineSuppressions) IsSuppressed(line int, code string) bool {
	if s == nil {
		return false
	}

	k := strings.ToUpper(strings.TrimSpace(code))

	suppressed := s.fileWide[k] || s.fileWide["LINE"]
	if !suppressed {
		if m := s.byLine[line]; m != nil {
			suppressed = m[k] || m["LINE"]
		}
	}

	if !suppressed {
		return false
	}

	for i := range s.directives {
		d := &s.directives[i]
		if d.Code != k && d.Code != "LINE" {
			continue
		}

		if d.FileWide || (line >= d.StartLine && line <= d.EndLine) {
			d.Matched++
		}
	}

	return true
}

func parseTagIgnore(line string) []string {
	const tag = "@CFLintIgnore"

	var out []string

	for i := 0; ; {
		at := strings.Index(line[i:], tag)
		if at < 0 {
			return out
		}

		at += i
		start := at + len(tag)
		space := lex.SkipRegexpSpace(line, start)

		if space > start {
			if list, end := readCodeList(line, space); list != "" {
				out = append(out, splitCodes(list)...)
				i = end

				continue
			}
		}

		i = at + 1
	}
}

// parseCFLintDisable parses `<!--- CFLINT-DISABLE [CODE1, CODE2] --->`
// matching CFLint's CFLINT_DISABLE_PATTERN. An empty code list disables all
// rules ("LINE") on the following element.
func parseCFLintDisable(line string) []string {
	_, rest, ok := strings.Cut(strings.ToUpper(line), "CFLINT-DISABLE")
	if !ok {
		return nil
	}

	if before, _, found := strings.Cut(rest, "---"); found {
		rest = before
	}

	rest = strings.TrimSpace(rest)
	if rest == "" {
		return []string{"LINE"}
	}

	var out []string

	for part := range strings.SplitSeq(rest, ",") {
		if code := strings.TrimSpace(part); code != "" {
			out = append(out, code)
		}
	}

	return out
}

func parseLineIgnore(line string) []string {
	var out []string

	for i := 0; ; {
		at := strings.Index(line[i:], "//")
		if at < 0 {
			return out
		}

		at += i
		j := lex.SkipRegexpSpace(line, at+2)

		rest, ok := strings.CutPrefix(line[j:], "cflint")
		if !ok {
			i = at + 2

			continue
		}

		j += len("cflint")
		after := lex.SkipRegexpSpace(line, j)

		if after == j || !strings.HasPrefix(line[after:], "ignore:") {
			_ = rest
			i = at + 2

			continue
		}

		start := after + len("ignore:")
		if list, end := readCodeList(line, start); list != "" {
			out = append(out, splitCodes(list)...)
			i = end

			continue
		}

		i = at + 2
	}
}

func readCodeList(s string, i int) (string, int) {
	end := i
	for end < len(s) && (lex.IsWord(s[end]) || s[end] == ',') {
		end++
	}

	return s[i:end], end
}

func splitCodes(list string) []string {
	var out []string

	for part := range strings.SplitSeq(list, ",") {
		if c := strings.ToUpper(strings.TrimSpace(part)); c != "" {
			out = append(out, c)
		}
	}

	return out
}
