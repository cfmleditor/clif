package lint

import (
	"cmp"
	"container/heap"
	"fmt"
	"iter"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
)

func init() {
	DefaultRegistry.Register(Rule{
		Code:            "UNSCOPED_REQUEST_VARIABLE",
		DefaultSeverity: "WARNING",
		Check:           checkUnscopedRequestVariable,
	})
}

// checkUnscopedRequestVariable flags, in a .cfm page, a name the page receives
// in the request (URL, FORM or CGI) but handles unscoped, where Adobe
// ColdFusion's searchImplicitScopes=false (the default since the 2024
// updates) changes what happens:
//
//   - an unscoped `<cfparam name="x">` (or script `param x`) no longer finds
//     URL.x or FORM.x, so it sets variables.x to its default and the submitted
//     value is silently ignored, wherever x is then read;
//   - an unscoped `isDefined("x")` no longer sees the request value;
//   - an unscoped read of x with no write of x that always runs before it now
//     throws, x being undefined.
//
// "Receives" needs evidence: the page itself reads URL.x or FORM.x; x is a CGI
// variable; or, with the workspace resolver, a link or redirect to the page
// carries x= in its query string, or a form posting to it has a field named x.
// A write of x counts only when it always runs before the read: one inside an
// if branch, a loop or a case the read is not also in does not.
func checkUnscopedRequestVariable(fc *FileContext) []report.Issue {
	if !strings.EqualFold(filepath.Ext(fc.Path), ".cfm") {
		return nil
	}

	src := fc.Text()
	a := analyzeCFMScope(fc)
	recordCallerWrites(fc, a)
	recordIncludedWrites(fc, a)

	params := unscopedParams(fc)
	received := requestEvidence(fc, src)

	if len(received) == 0 {
		return nil
	}

	segs, chains := blockSegments(fc)
	paramAt := map[int]bool{}

	for _, p := range params {
		paramAt[p.offset] = true
	}

	writes := map[string][]int{}

	for _, w := range a.bareWrites {
		if paramAt[w.offset] {
			continue
		}

		low := strings.ToLower(w.name)
		if !received[low] {
			continue
		}

		writes[low] = append(writes[low], w.offset)
	}

	writeDomMax := buildWriteDominance(writes, chains, segs)

	// The first read of each name that no earlier write always precedes.
	unsafeRead := map[string]identUse{}

	qLoops := queryLoops(fc)
	funcs := functionLocals(fc)
	seeds := newRequestSeedsWithMasked(src, fc.BlankedText())

	for _, r := range a.implicitReads {
		low := strings.ToLower(r.name)
		if !received[low] || qLoops.column(r.offset, low) || funcs.local(r.offset, low) {
			continue
		}

		if _, seen := unsafeRead[low]; seen {
			continue
		}

		// A write taking the value from the request scope (`x = FORM.x`),
		// however guarded, is the page handling the request value itself.
		covered := seeds.seeded(low, r.offset)
		if !covered {
			if ws := writes[low]; len(ws) > 0 {
				k := sort.Search(len(ws), func(i int) bool { return ws[i] >= r.offset })
				if k > 0 && writeDomMax[low][k-1] > r.offset {
					covered = true
				}
			}
		}

		if !covered {
			unsafeRead[low] = r
		}
	}

	var out []report.Issue

	reported := map[string]bool{}

	for _, p := range params {
		low := strings.ToLower(p.name)
		if !received[low] || reported[low] {
			continue
		}

		switch p.kind {
		case "isDefined":
			reported[low] = true

			out = append(out, fc.IssueAt(p.offset, fmt.Sprintf("isDefined(\"%s\") does not see URL.%s or FORM.%s when searchImplicitScopes is false; name the scope.", p.name, p.name, p.name), p.name))
		default:
			if _, unsafe := unsafeRead[low]; !unsafe {
				continue
			}

			reported[low] = true

			out = append(out, fc.IssueAt(p.offset, fmt.Sprintf("Unscoped %s %s ignores URL.%s and FORM.%s when searchImplicitScopes is false, and its default is read instead; take the default from the request scope.", p.kind, p.name, p.name, p.name), p.name))
		}
	}

	names := make([]string, 0, len(unsafeRead))
	for n := range unsafeRead {
		names = append(names, n)
	}

	sort.Strings(names)

	for _, n := range names {
		if reported[n] {
			continue
		}

		r := unsafeRead[n]
		out = append(out, fc.IssueAt(r.offset, fmt.Sprintf("Variable %s arrives in the request but is read unscoped; it is undefined when searchImplicitScopes is false. Read it as URL.%s, FORM.%s or CGI.%s.", r.name, r.name, r.name, r.name), r.name))
	}

	return out
}

// seededFromRequest reports whether src assigns name from URL.name or
// FORM.name before offset: `<cfset x = FORM.x>`, `variables.x = URL.x;`.
// requestSeeds answers it for many reads of one page.
func seededFromRequest(src, name string, offset int) bool {
	if offset > len(src) {
		offset = len(src)
	}

	return findSeedEnd(parser.BlankCFMLComments(src[:offset]), name) >= 0
}

// findSeedEnd returns the end offset of the first `(?:variables.)?name =
// (?:url|form).name\b` match in masked, or -1 if none.
func findSeedEnd(masked, name string) int {
	if name == "" {
		return -1
	}

	for pos := 0; pos < len(masked); {
		i := parser.IndexFoldFrom(masked, name, pos)
		if i < 0 {
			return -1
		}

		pos = i + 1
		if !isVarAssignLeftBoundary(masked, i) {
			continue
		}

		j := lex.SkipRegexpSpace(masked, i+len(name))
		if j >= len(masked) || masked[j] != '=' {
			continue
		}

		j = lex.SkipRegexpSpace(masked, j+1)
		if end, ok := lex.MatchWordFoldAt(masked, j, "url"); ok {
			j = end
		} else if end, ok := lex.MatchWordFoldAt(masked, j, "form"); ok {
			j = end
		} else {
			continue
		}

		j = lex.SkipRegexpSpace(masked, j)
		if j >= len(masked) || masked[j] != '.' {
			continue
		}

		j = lex.SkipRegexpSpace(masked, j+1)
		if end, ok := lex.MatchWordFoldAt(masked, j, name); ok {
			return end
		}
	}

	return -1
}

// hasURLOrFormDotRef reports whether s contains `\b(?:url|form)\s*\.\s*<name>\b`
// (case-insensitive).
func hasURLOrFormDotRef(s, name string) bool {
	if name == "" {
		return false
	}

	for pos := 0; pos < len(s); {
		i := parser.IndexFoldFrom(s, name, pos)
		if i < 0 {
			return false
		}

		pos = i + 1

		end := i + len(name)
		if end < len(s) && lex.IsWord(s[end]) {
			continue
		}

		j := i
		for j > 0 && lex.IsRegexpSpace(s[j-1]) {
			j--
		}

		if j == 0 || s[j-1] != '.' {
			continue
		}

		j--
		for j > 0 && lex.IsRegexpSpace(s[j-1]) {
			j--
		}

		if j >= 3 && strings.EqualFold(s[j-3:j], "url") && lex.AtWordBoundary(s, j-3) {
			return true
		}

		if j >= 4 && strings.EqualFold(s[j-4:j], "form") && lex.AtWordBoundary(s, j-4) {
			return true
		}
	}

	return false
}

// requestSeeds is seededFromRequest for one page, read many times. It masks
// the page's comments once and searches it once per name, rather than
// masking and searching everything before the offset for every read, which
// grew with the square of the page's length.
//
// A match in the text before offset is one in the whole text ending by
// offset, and the first match is the one ending first, as two matches cannot
// nest: each holds one '=', and two holding the same one end alike. A cut
// through a comment changes nothing: the text before it masks the unclosed
// comment to its end, as the whole text masks it past the cut, and a cut
// through the opener leaves `<!-`, which the scan reads as it reads spaces.
// A cut between two word characters does, as the closing word boundary holds
// before it and not in the whole text, and seededFromRequest answers that one.
type requestSeeds struct {
	src, masked string
	first       map[string]int // name -> where its first match ends, or -1
}

func newRequestSeeds(src string) *requestSeeds {
	return newRequestSeedsWithMasked(src, parser.BlankCFMLComments(src))
}

func newRequestSeedsWithMasked(src, masked string) *requestSeeds {
	return &requestSeeds{src: src, masked: masked, first: map[string]int{}}
}

func (r *requestSeeds) seeded(name string, offset int) bool {
	offset = min(offset, len(r.src))

	if offset > 0 && offset < len(r.src) && lex.IsWord(r.masked[offset-1]) && lex.IsWord(r.masked[offset]) {
		return seededFromRequest(r.src, name, offset)
	}

	end, ok := r.first[name]
	if !ok {
		end = findSeedEnd(r.masked, name)
		r.first[name] = end
	}

	return end >= 0 && end <= offset
}

// unscopedSite is an unscoped cfparam, script param or isDefined in a page.
type unscopedSite struct {
	kind   string // "cfparam", "param" or "isDefined"
	name   string // the root name: "x" for "x.y"
	offset int
}

// scanDottedIdent scans `[A-Za-z_][\w.]*` starting at s[i].
func scanDottedIdent(s string, i int) (int, bool) {
	if i >= len(s) || !lex.IsWordStart(s[i]) {
		return i, false
	}

	j := i + 1
	for j < len(s) && (lex.IsWord(s[j]) || s[j] == '.') {
		j++
	}

	return j, true
}

// findUnscopedDefined finds `isDefined("x")` and `ParameterExists(x)` calls in
// s, returning [start, end, nameStart, nameEnd] per match.
func findUnscopedDefined(s string) [][]int {
	var out [][]int

	nextIsDef, nextParam := -2, -2

	for pos := 0; pos < len(s); {
		if nextIsDef != -1 && nextIsDef < pos {
			nextIsDef = parser.IndexFoldFrom(s, "isdefined", pos)
		}

		if nextParam != -1 && nextParam < pos {
			nextParam = parser.IndexFoldFrom(s, "parameterexists", pos)
		}

		var i, wordLen int

		switch {
		case nextIsDef >= 0 && (nextParam < 0 || nextIsDef <= nextParam):
			i, wordLen = nextIsDef, len("isdefined")
		case nextParam >= 0:
			i, wordLen = nextParam, len("parameterexists")
		default:
			return out
		}

		pos = i + 1
		if !lex.AtWordBoundary(s, i) {
			continue
		}

		j := lex.SkipRegexpSpace(s, i+wordLen)
		if j >= len(s) || s[j] != '(' {
			continue
		}

		j = lex.SkipRegexpSpace(s, j+1)
		if j < len(s) && lex.IsQuote(s[j]) {
			j++
		}

		nameStart := j

		nameEnd, ok := scanDottedIdent(s, nameStart)
		if !ok {
			continue
		}

		j = nameEnd
		if j < len(s) && lex.IsQuote(s[j]) {
			j++
		}

		j = lex.SkipRegexpSpace(s, j)
		if j >= len(s) || s[j] != ')' {
			continue
		}

		end := j + 1
		out = append(out, []int{i, end, nameStart, nameEnd})
		pos = end
	}

	return out
}

// findUnscopedParams finds script params (`param name="x"` and `param x=`) in
// s, returning [start, end, nameAttrS, nameAttrE, bareS, bareE] per match.
func findUnscopedParams(s string) [][]int {
	var out [][]int

	for pos := 0; pos < len(s); {
		i := parser.IndexFoldFrom(s, "param", pos)
		if i < 0 {
			return out
		}

		pos = i + 1

		start := i
		if i > 0 {
			c := s[i-1]
			if c != ';' && c != '{' && c != '}' && !lex.IsRegexpSpace(c) {
				continue
			}

			start = i - 1
		}

		j := i + len("param")
		if j >= len(s) || !lex.IsRegexpSpace(s[j]) {
			continue
		}

		j = lex.SkipRegexpSpace(s, j)

		// Branch 1: `name = "ident"` or `name = 'ident'`.
		if end, ok := lex.MatchWordFoldAt(s, j, "name"); ok {
			k := lex.SkipRegexpSpace(s, end)
			if k < len(s) && s[k] == '=' {
				k = lex.SkipRegexpSpace(s, k+1)
				if k < len(s) && lex.IsQuote(s[k]) {
					nameStart := k + 1
					if nameEnd, ok := scanDottedIdent(s, nameStart); ok && nameEnd < len(s) && lex.IsQuote(s[nameEnd]) {
						matchEnd := nameEnd + 1
						out = append(out, []int{start, matchEnd, nameStart, nameEnd, -1, -1})
						pos = matchEnd

						continue
					}
				}
			}
		}

		// Branch 2: `ident =`.
		nameEnd, ok := scanDottedIdent(s, j)
		if !ok {
			continue
		}

		k := lex.SkipRegexpSpace(s, nameEnd)
		if k >= len(s) || s[k] != '=' {
			continue
		}

		matchEnd := k + 1
		out = append(out, []int{start, matchEnd, -1, -1, j, nameEnd})
		pos = matchEnd
	}

	return out
}

// unscopedParams finds the unscoped cfparam, param and isDefined sites in src
// outside comments. A cfparam whose default reads the same name from URL or
// FORM (`<cfparam name="x" default="#URL.x#">`) already takes the request
// value and is left out.
func unscopedParams(fc *FileContext) []unscopedSite {
	masked := fc.BlankedText()

	var out []unscopedSite

	for _, tag := range fc.Tags("cfparam") {
		if tag.Close {
			continue
		}

		name, ok := tag.Attr("name")
		if !ok || strings.Contains(name, "#") || !unscopedRoot(name) {
			continue
		}

		root := rootName(name)
		if def, ok := tag.Attr("default"); ok && hasURLOrFormDotRef(def, root) {
			continue
		}

		out = append(out, unscopedSite{"cfparam", root, tag.Start})
	}

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		r.Text = masked[r.Offset : r.Offset+len(r.Text)]

		for _, m := range findUnscopedParams(r.Text) {
			name := ""
			if m[2] >= 0 {
				name = r.Text[m[2]:m[3]]
			} else if m[4] >= 0 {
				name = r.Text[m[4]:m[5]]
			}

			if name != "" && unscopedRoot(name) {
				out = append(out, unscopedSite{"param", rootName(name), r.Offset + m[0]})
			}
		}
	}

	for _, m := range findUnscopedDefined(masked) {
		if name := masked[m[2]:m[3]]; unscopedRoot(name) {
			out = append(out, unscopedSite{"isDefined", rootName(name), m[0]})
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].offset < out[j].offset })

	return out
}

func rootName(name string) string {
	root, _, _ := strings.Cut(strings.TrimSpace(name), ".")

	return root
}

func unscopedRoot(name string) bool {
	root := strings.ToLower(rootName(name))

	return root != "" && !cfmlScopes[root] && root != "attributes" && root != "caller" && root != "thistag"
}

// cgiVariables are the CGI variables a page may read unscoped.
var cgiVariables = map[string]bool{
	"remote_addr": true, "remote_host": true, "remote_user": true, "auth_user": true, "auth_type": true,
	"http_host": true, "http_referer": true, "http_user_agent": true, "http_accept": true,
	"http_accept_language": true, "http_cookie": true, "http_x_forwarded_for": true, "https": true,
	"server_name": true, "server_port": true, "server_protocol": true, "server_software": true,
	"script_name": true, "query_string": true, "path_info": true, "path_translated": true,
	"request_method": true, "content_type": true, "content_length": true, "cf_template_path": true,
	"local_addr": true, "local_host": true,
}

// requestEvidence returns the lowercased names the page at fc receives in the
// request, by the evidence checkUnscopedRequestVariable describes.
func requestEvidence(fc *FileContext, src string) map[string]bool {
	out := map[string]bool{}

	for n := range cgiVariables {
		if parser.IndexFold(src, n) >= 0 {
			out[n] = true
		}
	}

	for _, m := range findSelfRequestRefs(src) {
		for k := 2; k < len(m); k += 2 {
			if m[k] < m[k+1] {
				out[strings.ToLower(src[m[k]:m[k+1]])] = true
			}
		}
	}

	if fc.Resolver != nil {
		idx := requestParamIndexFor(fc.Resolver, fc.Path)
		for n := range idx.forPage(filepath.Base(fc.Path)) {
			out[n] = true
		}
	}

	return out
}

// findSelfRequestRefs finds `URL.x`, `FORM.x`, `URL["x"]` and `FORM['x']` in
// s, returning [start, end, dotS, dotE, bracketS, bracketE] per match.
func findSelfRequestRefs(s string) [][]int {
	var out [][]int

	nextURL, nextForm := -2, -2

	for pos := 0; pos < len(s); {
		if nextURL != -1 && nextURL < pos {
			nextURL = parser.IndexFoldFrom(s, "url", pos)
		}

		if nextForm != -1 && nextForm < pos {
			nextForm = parser.IndexFoldFrom(s, "form", pos)
		}

		var i, wordLen int

		switch {
		case nextURL >= 0 && (nextForm < 0 || nextURL <= nextForm):
			i, wordLen = nextURL, len("url")
		case nextForm >= 0:
			i, wordLen = nextForm, len("form")
		default:
			return out
		}

		pos = i + 1
		if !lex.AtWordBoundary(s, i) {
			continue
		}

		j := lex.SkipRegexpSpace(s, i+wordLen)
		if j >= len(s) {
			continue
		}

		switch s[j] {
		case '.':
			k := lex.SkipRegexpSpace(s, j+1)

			end, ok := lex.ScanWord(s, k)
			if !ok {
				continue
			}

			out = append(out, []int{i, end, k, end, -1, -1})
			pos = end
		case '[':
			k := lex.SkipRegexpSpace(s, j+1)
			if k >= len(s) || !lex.IsQuote(s[k]) {
				continue
			}

			nameStart := k + 1

			nameEnd, ok := lex.ScanWord(s, nameStart)
			if !ok || nameEnd >= len(s) || !lex.IsQuote(s[nameEnd]) {
				continue
			}

			k = lex.SkipRegexpSpace(s, nameEnd+1)
			if k >= len(s) || s[k] != ']' {
				continue
			}

			end := k + 1
			out = append(out, []int{i, end, -1, -1, nameStart, nameEnd})
			pos = end
		}
	}

	return out
}

// matchFormOpenTag reports whether s[i:] begins with `<form`, `<cfform`, or
// `<[a-z]+:form` (case-insensitive) followed by a word boundary, returning the
// offset immediately after the tag name.
func matchFormOpenTag(s string, i int) (int, bool) {
	if i >= len(s) || s[i] != '<' {
		return 0, false
	}

	j := i + 1
	if end, ok := lex.MatchWordFoldAt(s, j, "form"); ok {
		return end, true
	}

	if end, ok := lex.MatchWordFoldAt(s, j, "cfform"); ok {
		return end, true
	}

	k := j
	for k < len(s) && lex.IsASCIILetter(s[k]) {
		k++
	}

	if k > j && k < len(s) && s[k] == ':' {
		if end, ok := lex.MatchWordFoldAt(s, k+1, "form"); ok {
			return end, true
		}
	}

	return 0, false
}

// findFormCloseTag finds the earliest `</form>`, `</cfform>`, or
// `</[a-z]+:form>` (case-insensitive) at or after start in s, returning its
// [start, end] offsets or (-1, -1).
func findFormCloseTag(s string, start int) (closeStart, closeEnd int) {
	for pos := start; pos < len(s); {
		rel := strings.Index(s[pos:], "</")
		if rel < 0 {
			return -1, -1
		}

		i := pos + rel
		j := i + 2

		if lex.HasPrefixFold(s[j:], "form>") {
			return i, j + len("form>")
		}

		if lex.HasPrefixFold(s[j:], "cfform>") {
			return i, j + len("cfform>")
		}

		k := j
		for k < len(s) && lex.IsASCIILetter(s[k]) {
			k++
		}

		if k > j && k < len(s) && s[k] == ':' && lex.HasPrefixFold(s[k+1:], "form>") {
			return i, k + 1 + len("form>")
		}

		pos = i + 2
	}

	return -1, -1
}

// findFormActionPage searches openAttrs (between `<form` and `>`) for
// `\baction\s*=\s*["']([^"'?#]*?([\w\-]+\.cfm))[^"']*["']`, returning the
// [actionS, actionE, pageS, pageE] offsets relative to openAttrs, or ok=false.
func findFormActionPage(openAttrs string) (actionS, actionE, pageS, pageE int, ok bool) {
	for pos := 0; pos < len(openAttrs); {
		i := parser.IndexFoldFrom(openAttrs, "action", pos)
		if i < 0 {
			break
		}

		pos = i + 1
		if !lex.AtWordBoundary(openAttrs, i) {
			continue
		}

		endAction := i + len("action")
		if endAction < len(openAttrs) && lex.IsWord(openAttrs[endAction]) {
			continue
		}

		j := lex.SkipRegexpSpace(openAttrs, endAction)
		if j >= len(openAttrs) || openAttrs[j] != '=' {
			continue
		}

		j = lex.SkipRegexpSpace(openAttrs, j+1)
		if j >= len(openAttrs) || !lex.IsQuote(openAttrs[j]) {
			continue
		}

		valStart := j + 1
		// Value ends at the next `"` or `'` (matching `[^"']*["']`).
		valEnd := valStart
		for valEnd < len(openAttrs) && !lex.IsQuote(openAttrs[valEnd]) {
			valEnd++
		}

		if valEnd >= len(openAttrs) {
			continue
		}

		// Search for `([\w\-]+\.cfm)` inside the prefix before `?` or `#`.
		prefixEnd := valStart
		for prefixEnd < valEnd && openAttrs[prefixEnd] != '?' && openAttrs[prefixEnd] != '#' {
			prefixEnd++
		}

		prefix := openAttrs[valStart:prefixEnd]
		for p := 0; p < len(prefix); {
			cfm := parser.IndexFoldFrom(prefix, ".cfm", p)
			if cfm < 0 {
				break
			}

			ps := cfm
			for ps > 0 && pageNameByte(prefix[ps-1]) {
				ps--
			}

			if ps < cfm {
				pe := cfm + len(".cfm")
				actionS, actionE, pageS, pageE, ok = valStart, valStart+pe, valStart+ps, valStart+pe, true

				break
			}

			p = cfm + 1
		}
	}

	return actionS, actionE, pageS, pageE, ok
}

// findPageForms finds `<form|cfform|ns:form ... action="...file.cfm...">...</form>`
// blocks in s, returning [start, end, actionS, actionE, pageS, pageE, bodyS, bodyE]
// per match.
func findPageForms(s string) [][]int {
	var out [][]int

	for pos := 0; pos < len(s); {
		rel := strings.IndexByte(s[pos:], '<')
		if rel < 0 {
			return out
		}

		i := pos + rel
		pos = i + 1

		tagEnd, ok := matchFormOpenTag(s, i)
		if !ok {
			continue
		}

		gtRel := strings.IndexByte(s[tagEnd:], '>')
		if gtRel < 0 {
			return out
		}

		gt := tagEnd + gtRel
		openAttrs := s[tagEnd:gt]

		aS, aE, pS, pE, ok := findFormActionPage(openAttrs)
		if !ok {
			continue
		}

		bodyStart := gt + 1

		closeStart, closeEnd := findFormCloseTag(s, bodyStart)
		if closeStart < 0 {
			return out
		}

		out = append(out, []int{i, closeEnd, tagEnd + aS, tagEnd + aE, tagEnd + pS, tagEnd + pE, bodyStart, closeStart})
		pos = closeEnd
	}

	return out
}

// requestParamIndex holds, for each page name (lowercased base name), the
// parameter names workspace links send it and the field names forms post it.
type requestParamIndex struct {
	params map[string]map[string]bool
}

func (x *requestParamIndex) forPage(base string) map[string]bool {
	if x == nil {
		return nil
	}

	return x.params[strings.ToLower(base)]
}

var requestIndexes sync.Map // *resolve.Resolver -> *requestIndexEntry

// findFormAttr extracts the identifier value of `\b<name>\s*=\s*["']([A-Za-z_]\w*)["']`
// (case-insensitive) from a tag's attribute text.
func findFormAttr(attrs, name string) string {
	for pos := 0; pos < len(attrs); {
		i := parser.IndexFoldFrom(attrs, name, pos)
		if i < 0 {
			return ""
		}

		pos = i + 1
		if !lex.AtWordBoundary(attrs, i) {
			continue
		}

		endName := i + len(name)
		if endName < len(attrs) && lex.IsWord(attrs[endName]) {
			continue
		}

		j := lex.SkipRegexpSpace(attrs, endName)
		if j >= len(attrs) || attrs[j] != '=' {
			continue
		}

		j = lex.SkipRegexpSpace(attrs, j+1)
		if j >= len(attrs) || !lex.IsQuote(attrs[j]) {
			continue
		}

		valStart := j + 1

		valEnd, ok := lex.ScanWord(attrs, valStart)
		if !ok || valEnd >= len(attrs) || attrs[valEnd] != attrs[j] {
			continue
		}

		return attrs[valStart:valEnd]
	}

	return ""
}

// hasIDFieldNameDefault reports whether a custom-tag template declares
// `<cfparam name="attributes.fieldname" default="#attributes.id#">`.
func hasIDFieldNameDefault(b []byte) bool {
	s := string(b)
	if parser.IndexFold(s, "attributes.fieldname") < 0 {
		return false
	}

	for _, tag := range parser.CFTags(s, "cfparam") {
		if tag.Close {
			continue
		}

		name, okName := tag.Attr("name")

		def, okDef := tag.Attr("default")
		if okName && okDef &&
			strings.EqualFold(strings.TrimSpace(name), "attributes.fieldname") &&
			strings.EqualFold(strings.TrimSpace(def), "#attributes.id#") {
			return true
		}
	}

	return false
}

// pageLinks yields each `page.cfm?query` link in s: the page name, a run of
// letters, digits, underscores and hyphens ending in .cfm (any case), and the
// query after the ?, up to a quote, whitespace or angle bracket. It finds what
// the regular expression `(?i)([\w\-]+\.cfm)\?([^"'\s<>]*)` finds, match for
// match, by searching for ".cfm?" and walking out from it: that expression's
// open-ended leading run made the engine try a match at every word character
// of every file, the largest single cost of building the request index.
func pageLinks(s string) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		pos := 0 // where the next match may start: the end of the last one

		for {
			i := parser.IndexFoldFrom(s, ".cfm?", pos)
			if i < 0 {
				return
			}

			start := i
			for start > pos && pageNameByte(s[start-1]) {
				start--
			}

			if start == i {
				pos = i + 1

				continue
			}

			end := i + len(".cfm?")
			for end < len(s) && !strings.ContainsRune("\"'\t\n\f\r <>", rune(s[end])) {
				end++
			}

			if !yield(s[start:i+len(".cfm")], s[i+len(".cfm?"):end]) {
				return
			}

			pos = end
		}
	}
}

// pageNameByte reports whether b may be part of a linked page's name: \w or
// a hyphen, ASCII only, as in the regular expression pageLinks replaces.
func pageNameByte(b byte) bool {
	return b == '_' || b == '-' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

type requestIndexEntry struct {
	once sync.Once
	idx  *requestParamIndex
}

// formFields are the names a form body submits: an HTML control's name, a
// custom tag's fieldname, or its id when its template makes the id the
// field's name.
func formFields(body string, idFields map[string]bool) []string {
	var out []string

	for pos := 0; pos < len(body); {
		rel := strings.IndexByte(body[pos:], '<')
		if rel < 0 {
			break
		}

		i := pos + rel
		pos = i + 1

		if i+1 >= len(body) || !lex.IsASCIILetter(body[i+1]) {
			continue
		}

		j := i + 2
		for j < len(body) && lex.IsWord(body[j]) {
			j++
		}

		if j < len(body) && body[j] == ':' {
			k := j + 1
			for k < len(body) && lex.IsWord(body[k]) {
				k++
			}

			if k > j+1 {
				j = k
			}
		}

		// Word boundary after tag name.
		if j < len(body) && lex.IsWord(body[j]) {
			continue
		}

		// The tag is taken to end at its first '>', so a stray quote cannot
		// hide the controls after it.
		gtRel := strings.IndexByte(body[j:], '>')
		if gtRel < 0 {
			break
		}

		tag := strings.ToLower(body[i+1 : j])
		attrs := body[j : j+gtRel]
		pos = j + gtRel + 1

		// A quoted '>' ends that short (value="a>b" name="x"): read on to the
		// quote-aware end when that runs over no other tag.
		if at := findMarkupTagEnd(body, j); at >= pos && strings.IndexByte(body[j:at], '<') < 0 {
			attrs = body[j:at]
			pos = at + 1
		}

		prefix, local, custom := strings.Cut(tag, ":")
		if !custom {
			switch prefix {
			case "input", "select", "textarea", "button":
				if n := findFormAttr(attrs, "name"); n != "" {
					out = append(out, n)
				}
			}

			continue
		}

		if n := findFormAttr(attrs, "fieldname"); n != "" {
			out = append(out, n)
		} else if idFields[local] {
			if n := findFormAttr(attrs, "id"); n != "" {
				out = append(out, n)
			}
		}
	}

	return out
}

// requestParamIndexFor builds, once per resolver, the index of the parameters
// the workspace's links and forms send each page. An editor's resolver keeps
// the index it built first; a page linked anew is seen when the server
// restarts.
func requestParamIndexFor(res *resolve.Resolver, file string) *requestParamIndex {
	v, _ := requestIndexes.LoadOrStore(res, &requestIndexEntry{})
	e, _ := v.(*requestIndexEntry)

	e.once.Do(func() {
		roots := res.WorkspaceFolders
		if len(roots) == 0 {
			roots = []string{filepath.Dir(file)}
		}

		e.idx = buildRequestParamIndex(res, roots)
	})

	return e.idx
}

func buildRequestParamIndex(res *resolve.Resolver, roots []string) *requestParamIndex {
	idx := &requestParamIndex{params: map[string]map[string]bool{}}
	add := func(page, name string) {
		page = strings.ToLower(page)
		if idx.params[page] == nil {
			idx.params[page] = map[string]bool{}
		}

		idx.params[page][strings.ToLower(name)] = true
	}

	keep := func(p string) bool {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".cfm", ".cfc", ".js", ".htm", ".html":
			return true
		}

		return false
	}

	files := cfpath.Collect(res.FS, roots, keep)

	// Custom tag templates whose fieldName defaults to their id submit the
	// id as the field's name (<ui:hidden id="batch_id">); others, like a
	// button, submit nothing under it.
	isIDField := make([]bool, len(files))

	forEachParallel(len(files), func(i int) {
		p := files[i]
		if !strings.EqualFold(filepath.Ext(p), ".cfm") {
			return
		}

		if b, err := res.FS.ReadFile(p); err == nil && hasIDFieldNameDefault(b) {
			isIDField[i] = true
		}
	})

	idFields := map[string]bool{}

	for i, p := range files {
		if isIDField[i] {
			idFields[strings.ToLower(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)))] = true
		}
	}

	// Each file's page and parameter pairs, found in parallel and added in
	// file order.
	pairs := make([][][2]string, len(files))

	forEachParallel(len(files), func(i int) {
		b, err := res.FS.ReadFile(files[i])
		if err != nil {
			return
		}

		s := string(b)
		if parser.IndexFold(s, ".cfm") < 0 {
			return
		}

		var out [][2]string

		for page, query := range pageLinks(s) {
			for kv := range strings.SplitSeq(strings.ReplaceAll(query, "&amp;", "&"), "&") {
				if k, _, _ := strings.Cut(kv, "="); lex.IsWordIdent(k) {
					out = append(out, [2]string{page, k})
				}
			}
		}

		for _, m := range findPageForms(s) {
			for _, f := range formFields(s[m[6]:m[7]], idFields) {
				out = append(out, [2]string{s[m[4]:m[5]], f})
			}
		}

		pairs[i] = out
	})

	for _, ps := range pairs {
		for _, pr := range ps {
			add(pr[0], pr[1])
		}
	}

	return idx
}

// scriptBlockSegments are the { } blocks of the file's script regions.
func scriptBlockSegments(fc *FileContext) segments {
	var out segments

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		var opens []int

		for _, t := range scanCFMLScriptTokens(r.Text) {
			switch t.Kind {
			case parser.TokLBrace:
				opens = append(opens, r.Offset+t.Offset)
			case parser.TokRBrace:
				if n := len(opens); n > 0 {
					out = append(out, [2]int{opens[n-1], r.Offset + t.Offset})
					opens = opens[:n-1]
				}
			default:
			}
		}
	}

	return out
}

type segHeap [][2]int

func (h *segHeap) Len() int { return len(*h) }

func (h *segHeap) Less(i, j int) bool {
	s := *h
	if s[i][1] != s[j][1] {
		return s[i][1] < s[j][1]
	}

	return s[i][0] > s[j][0]
}

func (h *segHeap) Swap(i, j int) {
	s := *h
	s[i], s[j] = s[j], s[i]
}

func (h *segHeap) Push(x any) {
	if seg, ok := x.([2]int); ok {
		*h = append(*h, seg)
	}
}

func (h *segHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]

	return item
}

// segmentIndex stores the innermost enclosing segment for each queried offset,
// computed in a single O((S + P) log S) sweep over sorted segments and points.
type segmentIndex struct {
	inner map[int][2]int
}

func newSegmentIndex(segs segments, pts []int) segmentIndex {
	idx := segmentIndex{inner: make(map[int][2]int, len(pts))}
	if len(segs) == 0 || len(pts) == 0 {
		return idx
	}

	sortedSegs := make([][2]int, len(segs))
	copy(sortedSegs, segs)
	slices.SortFunc(sortedSegs, func(a, b [2]int) int {
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}

		return cmp.Compare(b[1], a[1])
	})

	sortedPts := make([]int, len(pts))
	copy(sortedPts, pts)
	slices.Sort(sortedPts)

	var h segHeap

	si := 0

	for i, p := range sortedPts {
		if i > 0 && p == sortedPts[i-1] {
			continue
		}

		for si < len(sortedSegs) && sortedSegs[si][0] <= p {
			if sortedSegs[si][1] > p {
				heap.Push(&h, sortedSegs[si])
			}

			si++
		}

		for h.Len() > 0 && h[0][1] <= p {
			heap.Pop(&h)
		}

		if h.Len() > 0 {
			idx.inner[p] = h[0]
		}
	}

	return idx
}

func (idx segmentIndex) minEnd(w int) int {
	if seg, ok := idx.inner[w]; ok {
		return seg[1]
	}

	return math.MaxInt
}

// buildWriteDominance propagates guaranteed if/else and switch/default writes
// across chains and returns, for each variable's sorted write slice, the
// prefix maximum of minEnd(w) so read-dominance queries run in O(log W).
func buildWriteDominance(writes map[string][]int, chains []ifChain, segs segments) map[string][]int {
	var sweepPts []int
	for _, ws := range writes {
		sweepPts = append(sweepPts, ws...)
	}

	for _, c := range chains {
		sweepPts = append(sweepPts, c.end)
	}

	segIdx := newSegmentIndex(segs, sweepPts)

	for low, ws := range writes {
		slices.Sort(ws)
		writes[low] = ws
	}

	for range 3 {
		for low, ws := range writes {
			var added []int

			for _, c := range chains {
				if chainWritesIndexed(c, ws, segIdx) {
					if _, found := slices.BinarySearch(ws, c.end); !found {
						added = append(added, c.end)
					}
				}
			}

			if len(added) > 0 {
				ws = append(ws, added...)
				slices.Sort(ws)
				ws = slices.Compact(ws)
				writes[low] = ws
			}
		}
	}

	writeDomMax := make(map[string][]int, len(writes))
	for low, ws := range writes {
		dom := make([]int, len(ws))
		best := 0

		for i, w := range ws {
			if end := segIdx.minEnd(w); end > best {
				best = end
			}

			dom[i] = best
		}

		writeDomMax[low] = dom
	}

	return writeDomMax
}

// chainWritesIndexed reports whether every branch of c holds a write in sorted
// ws that runs whenever that branch does: one inside no conditional stretch
// nested in it.
func chainWritesIndexed(c ifChain, ws []int, segIdx segmentIndex) bool {
	for _, b := range c.branches {
		found := false
		lo := sort.Search(len(ws), func(i int) bool { return ws[i] >= b[0] })

		for i := lo; i < len(ws) && ws[i] < b[1]; i++ {
			w := ws[i]
			if inner, ok := segIdx.inner[w]; ok && inner != b && inner[0] >= b[0] && inner[1] <= b[1] {
				continue
			}

			found = true

			break
		}

		if !found {
			return false
		}
	}

	return true
}

// segments are the conditional stretches of a page: each branch of a
// <cfif>/<cfelseif>/<cfelse>, a <cfloop> body, a <cfcase>/<cfdefaultcase>, a
// <cfcatch>, and every { } block in script.
type segments [][2]int

// ifChain is a <cfif> with a <cfelse>: its branches, and where it ends. One
// of its branches always runs, so a name each branch writes is written when
// the chain ends.
type ifChain struct {
	branches [][2]int
	end      int
}

func blockSegments(fc *FileContext) (segments, []ifChain) {
	var (
		out    segments
		chains []ifChain
	)

	type open struct {
		name     string
		segStart int
		branches [][2]int
		hasElse  bool
	}

	var stack []open

	openCount := map[string]int{}

	// switches are the open <cfswitch>es' cases, and whether one is a
	// <cfdefaultcase>: with one, a case always runs.
	type switchFrame struct {
		cases      [][2]int
		hasDefault bool
	}

	var switches []switchFrame

	popFrom := func(n int) {
		for k := n; k < len(stack); k++ {
			openCount[stack[k].name]--
		}

		stack = stack[:n]
	}

	for _, tag := range fc.Tags("cfif", "cfelseif", "cfelse", "cfloop", "cfswitch", "cfcase", "cfdefaultcase", "cfcatch") {
		if tag.Name == "cfswitch" {
			if !tag.Close {
				switches = append(switches, switchFrame{})
			} else if n := len(switches); n > 0 {
				if sw := switches[n-1]; sw.hasDefault && len(sw.cases) > 0 {
					chains = append(chains, ifChain{branches: sw.cases, end: tag.End})
				}

				switches = switches[:n-1]
			}

			continue
		}

		switch {
		case !tag.Close && (tag.Name == "cfelseif" || tag.Name == "cfelse"):
			if n := len(stack); n > 0 && stack[n-1].name == "cfif" {
				seg := [2]int{stack[n-1].segStart, tag.Start}
				out = append(out, seg)
				stack[n-1].branches = append(stack[n-1].branches, seg)
				stack[n-1].segStart = tag.End
				stack[n-1].hasElse = stack[n-1].hasElse || tag.Name == "cfelse"
			}
		case !tag.Close:
			if strings.HasSuffix(strings.TrimSpace(tag.Text()), "/>") {
				continue
			}

			stack = append(stack, open{name: tag.Name, segStart: tag.End})
			openCount[tag.Name]++
		default:
			if openCount[tag.Name] == 0 {
				continue
			}

			for n, top := range slices.Backward(stack) {
				if top.name == tag.Name {
					seg := [2]int{top.segStart, tag.Start}
					out = append(out, seg)

					if tag.Name == "cfif" && top.hasElse {
						chains = append(chains, ifChain{branches: append(top.branches, seg), end: tag.End})
					}

					if (tag.Name == "cfcase" || tag.Name == "cfdefaultcase") && len(switches) > 0 {
						sw := &switches[len(switches)-1]
						sw.cases = append(sw.cases, seg)
						sw.hasDefault = sw.hasDefault || tag.Name == "cfdefaultcase"
					}

					popFrom(n)

					break
				}
			}
		}
	}

	out = append(out, scriptBlockSegments(fc)...)

	return out, chains
}

// queryLoop is the body of a <cfloop query> or <cfoutput query>, and the
// columns of its query when the template's own <cfquery> names them all.
type queryLoop struct {
	span    [2]int
	columns map[string]bool // nil: not known, so any name may be a column
}

type queryLoopSet []queryLoop

// column reports whether a read of name at offset may be a column of a query
// loop around it: inside a loop whose columns are unknown, or one whose query
// selects name.
func (qs queryLoopSet) column(offset int, name string) bool {
	for _, q := range qs {
		if offset >= q.span[0] && offset < q.span[1] && (q.columns == nil || q.columns[name]) {
			return true
		}
	}

	return false
}

// queryLoops finds the query loops in src and, for each, the columns of the
// query it loops over: those of every <cfquery> of that name in src, when
// each SELECT list can be read (no *, no #...#, no CFML tags).
func queryLoops(fc *FileContext) queryLoopSet {
	src := fc.Text()
	if parser.IndexFold(src, "query") < 0 {
		return nil
	}

	cols := queryColumnsByName(fc)

	type frame struct {
		openEnd int
		query   string
	}

	var (
		loops, outs []frame
		out         queryLoopSet
	)

	for _, tag := range fc.Tags("cfloop", "cfoutput") {
		stack := &loops
		if tag.Name == "cfoutput" {
			stack = &outs
		}

		if tag.Close {
			if n := len(*stack); n > 0 {
				top := (*stack)[n-1]
				*stack = (*stack)[:n-1]

				if top.query != "" && tag.Start > top.openEnd {
					out = append(out, queryLoop{span: [2]int{top.openEnd, tag.Start}, columns: cols[top.query]})
				}
			}

			continue
		}

		if strings.HasSuffix(strings.TrimSpace(tag.Text()), "/>") {
			continue
		}

		q, _ := tag.Attr("query")
		q = strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(q), "#")))
		*stack = append(*stack, frame{openEnd: tag.End, query: q})
	}

	return out
}

// queryColumnsByName maps each <cfquery name> in src to the lowercased
// columns it selects. A name with any query whose columns cannot be read maps
// to nil.
func queryColumnsByName(fc *FileContext) map[string]map[string]bool {
	masked := fc.BlankedText()
	out := map[string]map[string]bool{}
	unknown := map[string]bool{}

	var openName string

	openEnd := -1

	for _, tag := range fc.Tags("cfquery") {
		if !tag.Close {
			n, _ := tag.Attr("name")
			openName, openEnd = strings.ToLower(strings.TrimSpace(n)), tag.End

			continue
		}

		if openEnd < 0 || openName == "" {
			continue
		}

		name := openName
		cols, ok := parser.SQLSelectColumns(masked[openEnd:tag.Start])
		openEnd = -1

		if !ok {
			unknown[name] = true

			continue
		}

		if out[name] == nil {
			out[name] = map[string]bool{}
		}

		for _, c := range cols {
			out[name][strings.ToLower(c)] = true
		}
	}

	for n := range unknown {
		delete(out, n)
	}

	return out
}

// funcLocals are a template's <cffunction> bodies and the names each declares
// for itself: `var` locals and <cfargument>s. Inside one, an unscoped read of
// such a name is the function's own, never the request value of that name.
type funcLocals []struct {
	span  [2]int
	names map[string]bool
}

// findVarDecls returns every lowercased identifier declared by `\bvar\s+([A-Za-z_]\w*)`
// (case-insensitive) in s.
func findVarDecls(s string) []string {
	var out []string

	for pos := 0; pos < len(s); {
		i := parser.IndexFoldFrom(s, "var", pos)
		if i < 0 {
			return out
		}

		pos = i + 1
		if !lex.AtWordBoundary(s, i) {
			continue
		}

		j := i + len("var")
		if j >= len(s) || !lex.IsRegexpSpace(s[j]) {
			continue
		}

		j = lex.SkipRegexpSpace(s, j)

		end, ok := lex.ScanWord(s, j)
		if !ok {
			continue
		}

		out = append(out, strings.ToLower(s[j:end]))
		pos = end
	}

	return out
}

func functionLocals(fc *FileContext) funcLocals {
	src := fc.Text()
	if parser.IndexFold(src, "cffunction") < 0 {
		return nil
	}

	masked := fc.BlankedText()

	var (
		out  funcLocals
		open []int
	)

	for _, tag := range fc.Tags("cffunction") {
		if !tag.Close {
			open = append(open, tag.End)

			continue
		}

		if len(open) == 0 {
			continue
		}

		start := open[len(open)-1]
		open = open[:len(open)-1]
		body := src[start:tag.Start]
		names := map[string]bool{}

		for _, name := range findVarDecls(masked[start:tag.Start]) {
			names[name] = true
		}

		for _, arg := range parser.CFTags(body, "cfargument") {
			if n, ok := arg.Attr("name"); ok {
				names[strings.ToLower(strings.TrimSpace(n))] = true
			}
		}

		out = append(out, struct {
			span  [2]int
			names map[string]bool
		}{[2]int{start, tag.Start}, names})
	}

	return out
}

// local reports whether a read of name at offset is inside a function that
// declares name for itself.
func (f funcLocals) local(offset int, name string) bool {
	for _, fn := range f {
		if offset >= fn.span[0] && offset < fn.span[1] && fn.names[name] {
			return true
		}
	}

	return false
}

// forEachParallel calls fn for each index below n, on as many goroutines as
// GOMAXPROCS allows, and returns when every call has.
func forEachParallel(n int, fn func(i int)) {
	var (
		next atomic.Int64
		wg   sync.WaitGroup
	)

	for range min(max(runtime.GOMAXPROCS(0), 1), n) {
		wg.Go(func() {
			for i := int(next.Add(1) - 1); i < n; i = int(next.Add(1) - 1) {
				fn(i)
			}
		})
	}

	wg.Wait()
}
