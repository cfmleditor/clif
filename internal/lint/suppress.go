package lint

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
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
	// at finds a directive by its line and code, and index those covering a
	// line: looked for one by one, a file of directives cost their square.
	at    map[lineCode]int
	index map[string]*codeDirectives
	// starts is the offset of each line of src, made when first needed.
	starts []int
	// src is the text being read, and code its lines with CFML comments
	// blanked, made when a directive first needs a closing tag.
	src  string
	code []string
	// path is the file's, which settles how its regions are read; "" is read
	// as a .cfm template.
	path string
}

// maxStrayOpeners is how many unclosed "<!---" are read past in one file.
const maxStrayOpeners = 16

type lineCode struct {
	line int
	code string
}

// codeDirectives are one code's directives, for IsSuppressed: those for the
// whole file, and the rest by where they start, with the furthest any of them
// up to each one reaches.
type codeDirectives struct {
	fileWide    []int
	ranged      []int
	reach       []int
	fileWideHit int // findings the file-wide ones have yet to be told of
}

// Directives returns the parsed suppression directives in source order.
func (s *LineSuppressions) Directives() []SuppressionDirective {
	if s == nil {
		return nil
	}

	for _, c := range s.index {
		for _, i := range c.fileWide {
			s.directives[i].Matched += c.fileWideHit
		}

		c.fileWideHit = 0
	}

	return s.directives
}

// ParseFileSuppressions reads the suppressions written in the file at path, whose
// extension says which parts of it are script.
func ParseFileSuppressions(path, content string) *LineSuppressions {
	// Every suppression form (// cflint ignore:, @CFLintIgnore, CFLINT-DISABLE)
	// contains "cflint" (ASCII case-insensitive). Skip allocating maps and
	// splitting lines on files with no suppression directives.
	if lex.IndexFold(content, "cflint") < 0 {
		return &LineSuppressions{
			path: path,
			src:  content,
		}
	}

	s := &LineSuppressions{
		byLine:   make(map[int]map[string]bool),
		fileWide: make(map[string]bool),
		path:     path,
	}

	s.src = content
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

		return targetTag, fileWide, max(next+1, endLine, s.extendOverHash(lines, next, codes))
	}

	return "", false, 0
}

// extendOverHash extends a suppression above a line that opens a #...# written
// over several lines to all of it: a comment cannot stand among the arguments
// of the call it holds. It answers with the 1-based line the expression ends
// on, or 0.
func (s *LineSuppressions) extendOverHash(lines []string, startIdx int, codes []string) int {
	if !strings.Contains(lines[startIdx], "#") {
		return 0
	}

	from := s.lineStart(lines, startIdx)
	at := from + len(lines[startIdx])

	_, end, ok := parser.OpenHashExpr(s.src, from, at)
	if !ok {
		return 0
	}

	last := startIdx + strings.Count(s.src[from:end], "\n")
	for l := startIdx + 1; l <= last; l++ {
		s.addLine(l+1, codes)
	}

	return last + 1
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
		endIdx := findBraceBlockEndLine(s.src, s.lineStart(lines, startIdx), startIdx)
		for l := startIdx; l <= endIdx; l++ {
			s.addLine(l+1, codes)
		}

		return "function", false, endIdx + 1
	}

	if !strings.HasPrefix(trimmed, "<") || strings.HasPrefix(trimmed, "</") || strings.HasPrefix(trimmed, "<!") {
		return "", false, startIdx + 1
	}

	// 1. Cover all lines of a multi-line opening tag `<tag \n ... >`.
	endTagIdx, closeCol, selfClosing := findTagClosePos(s.src, s.lineStart(lines, startIdx), startIdx)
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

	if closeLine := findMatchingCloseTagLine(s.codeLines(), endTagIdx, closeCol+1, tagName); closeLine >= startIdx {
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

	for l := startLine; l < len(lines); l++ {
		line := lines[l]

		col := 0
		if l == startLine {
			col = startCol
		}

		for col < len(line) {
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
	at := findMarkupTagEnd(line, from)

	return at > from && line[at-1] == '/'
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

// findBraceBlockEndLine is the line closing the first brace block opened from
// content[from], the start of line startIdx. Braces in strings and comments
// are text.
func findBraceBlockEndLine(content string, from, startIdx int) int {
	depth, line := 0, startIdx
	opened := false

	for i := from; i < len(content); {
		if next := parser.SkipOpaque(content, i); next > i {
			line += strings.Count(content[i:next], "\n")
			i = next

			continue
		}

		switch content[i] {
		case '\n':
			line++
		case '{':
			depth++
			opened = true
		case '}':
			depth--
			if opened && depth == 0 {
				return line
			}
		}

		i++
	}

	return startIdx
}

// lineStart is the offset of line n in the text lines were split from.
func (s *LineSuppressions) lineStart(lines []string, n int) int {
	if len(s.starts) != len(lines)+1 {
		s.starts = make([]int, len(lines)+1)
		for i, l := range lines {
			s.starts[i+1] = s.starts[i] + len(l) + 1
		}
	}

	return s.starts[n]
}

// codeLines is the lines of src with its CFML comments blanked.
func (s *LineSuppressions) codeLines() []string {
	if s.code == nil {
		s.code = strings.Split(blankCFML(classifyRegions(s.path, s.src), s.src, maxStrayOpeners), "\n")
	}

	return s.code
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
// and whether it self-closes, of the tag opening on line startIdx, which
// starts at content[from].
func findTagClosePos(content string, from, startIdx int) (endLine, closeCol int, selfClosing bool) {
	first, _, _ := strings.Cut(content[from:], "\n")
	lt := strings.IndexByte(first, '<')

	gt := findMarkupTagEnd(content, from+max(lt, -1)+1)
	if gt < 0 {
		return startIdx, len(first), false
	}

	before := content[from:gt]

	return startIdx + strings.Count(before, "\n"), len(before) - strings.LastIndexByte(before, '\n') - 1, gt > from && content[gt-1] == '/'
}

func (s *LineSuppressions) parseMultilineBlockIgnores(content string, lines []string, openTok, closeTok string) {
	if !strings.Contains(content, "@CFLintIgnore") {
		return
	}

	// An opener inside a string or comment of script opens nothing. In markup
	// only a "/*" is judged, by its own line (opaqueOver).
	regions := classifyRegions(s.path, content)
	kept := scriptOpaqueSpans(regions, true)
	script := scriptRanges(regions)

	pos := 0
	lineNum := 1 // 1-based line at pos; advanced incrementally so scanning is O(N)
	strays := 0

	for {
		openRel := strings.Index(content[pos:], openTok)
		if openRel < 0 {
			return
		}

		openIdx := pos + openRel

		// past is where to look next when the opener at openIdx opens nothing.
		past := 0

		for len(kept) > 0 && kept[0][1] <= openIdx {
			kept = kept[1:]
		}

		if len(kept) > 0 && kept[0][0] < openIdx {
			past = kept[0][1]
		}

		for len(script) > 0 && script[0][1] <= openIdx {
			script = script[1:]
		}

		if openTok == "/*" && (len(script) == 0 || openIdx < script[0][0]) {
			past = opaqueOver(content, pos, openIdx)
		}

		if past > 0 {
			lineNum += strings.Count(content[pos:past], "\n")
			pos = past

			continue
		}

		startLine := lineNum + strings.Count(content[pos:openIdx], "\n")

		var closeEnd int

		if openTok == "<!---" {
			// CFML comments nest.
			end, closed := parser.CFMLCommentEnd(content, openIdx)
			if !closed {
				// Most likely a "<!---" in a tag's string, with real comments
				// after it. Each is read to the end of the file to find that
				// out, so only so many are.
				strays++
				if strays > maxStrayOpeners {
					return
				}

				lineNum = startLine
				pos = openIdx + len(openTok)

				continue
			}

			closeEnd = end
		} else {
			closeRel := strings.Index(content[openIdx+len(openTok):], closeTok)
			if closeRel < 0 {
				return
			}

			closeEnd = openIdx + len(openTok) + closeRel + len(closeTok)
		}

		body := content[openIdx+len(openTok) : max(openIdx+len(openTok), closeEnd-len(closeTok))]
		endLine := startLine + strings.Count(content[openIdx:closeEnd], "\n")

		pos = closeEnd
		lineNum = endLine

		if openTok == "<!---" {
			body = outsideNested(body, openTok)
		}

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

// outsideNested is a CFML comment's own text, without the comments nested in
// it. A directive in one of those is that comment's: a block of commented-out
// code holding one directs nothing at the code after the block.
func outsideNested(body, open string) string {
	var out strings.Builder

	for {
		at := strings.Index(body, open)
		if at < 0 {
			out.WriteString(body)

			return out.String()
		}

		out.WriteString(body[:at])
		body = body[parser.SkipCFMLComment(body, at):]
	}
}

// scriptRanges is where the script regions lie, in order.
func scriptRanges(regions []parser.Region) [][2]int {
	var out [][2]int

	for _, r := range regions {
		if r.Kind == parser.RegionScript {
			out = append(out, [2]int{r.Offset, r.Offset + len(r.Text)})
		}
	}

	slices.SortFunc(out, func(a, b [2]int) int { return a[0] - b[0] })

	return out
}

// opaqueOver is where the string or comment holding the "/*" at at in markup
// ends, or 0 when that "/*" begins a comment. from is a place outside both.
//
// Markup is page text as much as code, so a quote opens a string there only
// when it does not follow a word (the apostrophe of "don't") and closes on its
// line.
func opaqueOver(content string, from, at int) int {
	if nl := strings.LastIndexByte(content[from:at], '\n'); nl >= 0 {
		from += nl + 1
	}

	line := content
	if nl := strings.IndexByte(content[at:], '\n'); nl >= 0 {
		line = content[:at+nl]
	}

	for i := from; i < at; {
		// The "//" of "http://" is no comment.
		if strings.HasPrefix(content[i:], "://") {
			i += 3

			continue
		}

		var next int

		switch {
		case !lex.IsQuote(content[i]):
			next = parser.SkipOpaque(content, i)
		case i == 0 || !lex.IsWord(content[i-1]):
			next = parser.SkipOpaque(line, i)
		}

		switch {
		case next > at:
			return next
		case next > i:
			i = next
		default:
			i++
		}
	}

	return 0
}

func (s *LineSuppressions) recordDirectives(line int, codes []string, targetTag string, fileWide bool, startLine, endLine int) {
	for _, code := range codes {
		if i, ok := s.at[lineCode{line, code}]; ok {
			d := &s.directives[i]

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

			continue
		}

		if s.at == nil {
			s.at = map[lineCode]int{}
		}

		s.at[lineCode{line, code}] = len(s.directives)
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

func (s *LineSuppressions) updateBlockDirectives(startLine, endLine int, codes []string, targetTag string, fileWide bool, coverEnd int) {
	for _, code := range codes {
		found := false

		for line := startLine; line <= endLine; line++ {
			if i, ok := s.at[lineCode{line, code}]; ok {
				d := &s.directives[i]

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

	s.match(line, k)

	if k != "LINE" {
		s.match(line, "LINE")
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
	idx := lex.IndexFold(line, "CFLINT-DISABLE")
	if idx < 0 {
		return nil
	}

	rest := line[idx+len("CFLINT-DISABLE"):]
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
			out = append(out, strings.ToUpper(code))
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

// match counts a finding on line against code's directives that cover it.
func (s *LineSuppressions) match(line int, code string) {
	if s.index == nil {
		s.buildIndex()
	}

	c := s.index[code]
	if c == nil {
		return
	}

	c.fileWideHit++

	// Those starting at or before line, latest first, while one of them or
	// an earlier one still reaches it.
	n, _ := slices.BinarySearchFunc(c.ranged, line+1, func(i, start int) int { return s.directives[i].StartLine - start })
	for n--; n >= 0 && c.reach[n] >= line; n-- {
		if d := &s.directives[c.ranged[n]]; line <= d.EndLine {
			d.Matched++
		}
	}
}

func (s *LineSuppressions) buildIndex() {
	s.index = map[string]*codeDirectives{}

	for i := range s.directives {
		d := &s.directives[i]

		c := s.index[d.Code]
		if c == nil {
			c = &codeDirectives{}
			s.index[d.Code] = c
		}

		if d.FileWide {
			c.fileWide = append(c.fileWide, i)
		} else {
			c.ranged = append(c.ranged, i)
		}
	}

	for _, c := range s.index {
		slices.SortStableFunc(c.ranged, func(a, b int) int { return s.directives[a].StartLine - s.directives[b].StartLine })

		reach := 0
		for _, i := range c.ranged {
			reach = max(reach, s.directives[i].EndLine)
			c.reach = append(c.reach, reach)
		}
	}
}
