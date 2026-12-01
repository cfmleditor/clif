package lint

import (
	"fmt"
	"iter"
	"path/filepath"
	"regexp"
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

	params := unscopedParams(src)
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
		if !paramAt[w.offset] {
			low := strings.ToLower(w.name)
			writes[low] = append(writes[low], w.offset)
		}
	}

	// A chain whose every branch writes a name writes it where the chain
	// ends, repeated so an outer chain sees its inner ones.
	for range 3 {
		for low, ws := range writes {
			for _, c := range chains {
				if chainWrites(c, ws, segs) && !slices.Contains(ws, c.end) {
					ws = append(ws, c.end)
				}
			}

			writes[low] = ws
		}
	}

	// The first read of each name that no earlier write always precedes.
	unsafeRead := map[string]identUse{}

	qLoops := queryLoops(src)
	funcs := functionLocals(src)
	seeds := newRequestSeeds(src)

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

		for _, w := range writes[low] {
			if w < r.offset && segs.dominates(w, r.offset) {
				covered = true

				break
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

	return seedRe(name).MatchString(maskCFMLComments(src[:offset]))
}

func seedRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\w.])(?:variables\s*\.\s*)?` + regexp.QuoteMeta(name) + `\s*=\s*(?:url|form)\s*\.\s*` + regexp.QuoteMeta(name) + `\b`)
}

// requestSeeds is seededFromRequest for one page, read many times. It masks
// the page's comments once and searches it once per name, rather than
// compiling a pattern and masking and searching everything before the offset
// for every read, which grew with the square of the page's length.
//
// A match in the text before offset is one in the whole text ending by
// offset, and the first match is the one ending first, as two matches cannot
// nest: each holds one '=', and two holding the same one end alike. A cut
// through a comment changes nothing: the text before it masks the unclosed
// comment to its end, as the whole text masks it past the cut, and a cut
// through the opener leaves `<!-`, which the pattern reads as it reads
// spaces. A cut between two word characters does, as the pattern's closing \b
// holds before it and not in the whole text, and seededFromRequest answers
// that one.
type requestSeeds struct {
	src, masked string
	first       map[string]int // name -> where its first match ends, or -1
}

func newRequestSeeds(src string) *requestSeeds {
	return &requestSeeds{src: src, masked: maskCFMLComments(src), first: map[string]int{}}
}

func (r *requestSeeds) seeded(name string, offset int) bool {
	offset = min(offset, len(r.src))

	if offset > 0 && offset < len(r.src) && lex.IsWord(r.masked[offset-1]) && lex.IsWord(r.masked[offset]) {
		return seededFromRequest(r.src, name, offset)
	}

	end, ok := r.first[name]
	if !ok {
		end = -1
		if loc := seedRe(name).FindStringIndex(r.masked); loc != nil {
			end = loc[1]
		}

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

var (
	// unscopedDefinedScan finds isDefined("x") and ParameterExists(x):
	// `(?i)\b(?:isDefined|ParameterExists)\s*\(\s*["']?([A-Za-z_][\w.]*)["']?\s*\)`.
	unscopedDefinedScan = &anchoredScan{
		full:  regexp.MustCompile(`(?i)\b(?:isDefined|ParameterExists)\s*\(\s*["']?([A-Za-z_][\w.]*)["']?\s*\)`),
		words: []string{"isdefined", "parameterexists"},
		tail:  regexp.MustCompile(`(?i)\A(?:isDefined|ParameterExists)\s*\(\s*["']?([A-Za-z_][\w.]*)["']?\s*\)`),
		at:    atWordBoundary,
	}

	// unscopedParamScan finds script params, `param name="x"` and `param x=`:
	// `(?i)(?:^|[;{}\s])param\s+(?:name\s*=\s*["']([A-Za-z_][\w.]*)["']|([A-Za-z_][\w.]*)\s*=)`.
	unscopedParamScan = &anchoredScan{
		full:  regexp.MustCompile(`(?i)(?:^|[;{}\s])param\s+(?:name\s*=\s*["']([A-Za-z_][\w.]*)["']|([A-Za-z_][\w.]*)\s*=)`),
		words: []string{"param"},
		tail:  regexp.MustCompile(`(?i)\Aparam\s+(?:name\s*=\s*["']([A-Za-z_][\w.]*)["']|([A-Za-z_][\w.]*)\s*=)`),
		at: func(s string, i int) (int, bool) {
			if i == 0 {
				return 0, true
			}

			c := s[i-1]

			// A match ends on '=' or a quote, so c is never the end of the
			// match before.
			return i - 1, c == ';' || c == '{' || c == '}' || lex.IsRegexpSpace(c)
		},
	}
)

// unscopedParams finds the unscoped cfparam, param and isDefined sites in src
// outside comments. A cfparam whose default reads the same name from URL or
// FORM (`<cfparam name="x" default="#URL.x#">`) already takes the request
// value and is left out.
func unscopedParams(src string) []unscopedSite {
	masked := maskCFMLComments(src)

	var out []unscopedSite

	for _, tag := range parser.CFTags(masked, "cfparam") {
		if tag.Close {
			continue
		}

		name, ok := tag.Attr("name")
		if !ok || strings.Contains(name, "#") || !unscopedRoot(name) {
			continue
		}

		root := rootName(name)
		if def, ok := tag.Attr("default"); ok && regexp.MustCompile(`(?i)\b(?:url|form)\s*\.\s*`+regexp.QuoteMeta(root)+`\b`).MatchString(def) {
			continue
		}

		out = append(out, unscopedSite{"cfparam", root, tag.Start})
	}

	for _, r := range parser.ClassifyRegions(masked) {
		if r.Kind != parser.RegionScript {
			continue
		}

		for _, m := range unscopedParamScan.findAll(r.Text, -1) {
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

	for _, m := range unscopedDefinedScan.findAll(masked, -1) {
		if name := masked[m[2]:m[3]]; unscopedRoot(name) {
			out = append(out, unscopedSite{"isDefined", rootName(name), m[0]})
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].offset < out[j].offset })

	return out
}

// maskCFMLComments blanks every <!--- ---> comment in s to spaces, keeping
// line breaks and offsets, so commented-out code is not read.
func maskCFMLComments(s string) string {
	i := strings.Index(s, "<!---")
	if i < 0 {
		return s
	}

	b := []byte(s)

	for i >= 0 {
		end := parser.SkipCFMLComment(s, i)
		for k := i; k < end; k++ {
			if b[k] != '\n' && b[k] != '\r' {
				b[k] = ' '
			}
		}

		next := strings.Index(s[end:], "<!---")
		if next < 0 {
			break
		}

		i = end + next
	}

	return string(b)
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

	for _, m := range selfRequestScan.findAll(src, -1) {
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

// selfRequestScan finds URL.x, FORM.x, URL["x"] and FORM['x']:
// `(?i)\b(?:url|form)\s*(?:\.\s*([A-Za-z_]\w*)|\[\s*["']([A-Za-z_]\w*)["']\s*\])`.
var selfRequestScan = &anchoredScan{
	full:  regexp.MustCompile(`(?i)\b(?:url|form)\s*(?:\.\s*([A-Za-z_]\w*)|\[\s*["']([A-Za-z_]\w*)["']\s*\])`),
	words: []string{"url", "form"},
	tail:  regexp.MustCompile(`(?i)\A(?:url|form)\s*(?:\.\s*([A-Za-z_]\w*)|\[\s*["']([A-Za-z_]\w*)["']\s*\])`),
	at:    atWordBoundary,
}

// atFormTag is pageFormScan's test of a '<': the tag's name, the letters, digits,
// '_' and ':' after it, must hold "form" for <form>, <cfform> or <x:form>.
func atFormTag(s string, i int) (int, bool) {
	j := i + 1
	for j < len(s) && (lex.IsWord(s[j]) || s[j] == ':') {
		j++
	}

	return i, parser.IndexFold(s[i+1:j], "form") >= 0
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

var (
	requestIndexes sync.Map // *resolve.Resolver -> *requestIndexEntry
	pageFormScan   = &anchoredScan{
		full:  regexp.MustCompile(`(?is)<(?:form|cfform|[a-z]+:form)\b[^>]*\baction\s*=\s*["']([^"'?#]*?([\w\-]+\.cfm))[^"']*["'][^>]*>(.*?)(?:</form>|</cfform>|</[a-z]+:form>)`),
		words: []string{"<"},
		tail:  regexp.MustCompile(`(?is)\A<(?:form|cfform|[a-z]+:form)\b[^>]*\baction\s*=\s*["']([^"'?#]*?([\w\-]+\.cfm))[^"']*["'][^>]*>(.*?)(?:</form>|</cfform>|</[a-z]+:form>)`),
		at:    atFormTag,
	}
	pageTagRe     = regexp.MustCompile(`(?is)<([A-Za-z]\w*(?::\w+)?)\b([^>]*)>`)
	idFieldNameRe = regexp.MustCompile(`(?i)<cfparam\s[^>]*name\s*=\s*["']attributes\.fieldname["'][^>]*default\s*=\s*["']#attributes\.id#["']`)
	queryKeyRe    = regexp.MustCompile(`^[A-Za-z_]\w*$`)

	// formAttrRes read the attributes formFields takes a field's name from.
	formAttrRes = map[string]*regexp.Regexp{
		"name":      formAttrRe("name"),
		"fieldname": formAttrRe("fieldname"),
		"id":        formAttrRe("id"),
	}
)

func formAttrRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + name + `\s*=\s*["']([A-Za-z_]\w*)["']`)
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

	attr := func(attrs, name string) string {
		m := formAttrRes[name].FindStringSubmatch(attrs)
		if m == nil {
			return ""
		}

		return m[1]
	}

	for _, t := range pageTagRe.FindAllStringSubmatch(body, -1) {
		tag := strings.ToLower(t[1])

		prefix, local, custom := strings.Cut(tag, ":")
		if !custom {
			switch prefix {
			case "input", "select", "textarea", "button":
				if n := attr(t[2], "name"); n != "" {
					out = append(out, n)
				}
			}

			continue
		}

		if n := attr(t[2], "fieldname"); n != "" {
			out = append(out, n)
		} else if idFields[local] {
			if n := attr(t[2], "id"); n != "" {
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

		if b, err := res.FS.ReadFile(p); err == nil && idFieldNameRe.Match(b) {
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
				if k, _, _ := strings.Cut(kv, "="); queryKeyRe.MatchString(k) {
					out = append(out, [2]string{page, k})
				}
			}
		}

		for _, m := range pageFormScan.findAll(s, -1) {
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

// chainWrites reports whether every branch of c holds a write in ws that runs
// whenever that branch does: one inside no conditional stretch nested in it.
func chainWrites(c ifChain, ws []int, segs segments) bool {
	for _, b := range c.branches {
		found := false

		for _, w := range ws {
			if w < b[0] || w >= b[1] {
				continue
			}

			nested := false

			for _, s := range segs {
				if s != b && s[0] >= b[0] && s[1] <= b[1] && s[0] <= w && w < s[1] {
					nested = true

					break
				}
			}

			if !nested {
				found = true

				break
			}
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

// dominates reports whether a write at w always runs before code at r runs:
// every conditional stretch holding w also holds r.
func (s segments) dominates(w, r int) bool {
	for _, seg := range s {
		if seg[0] <= w && w < seg[1] && (r < seg[0] || r >= seg[1]) {
			return false
		}
	}

	return true
}

// ifChain is a <cfif> with a <cfelse>: its branches, and where it ends. One
// of its branches always runs, so a name each branch writes is written when
// the chain ends.
type ifChain struct {
	branches [][2]int
	end      int
}

func blockSegments(fc *FileContext) (segments, []ifChain) {
	src := fc.Text()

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

	// switches are the open <cfswitch>es' cases, and whether one is a
	// <cfdefaultcase>: with one, a case always runs.
	type switchFrame struct {
		cases      [][2]int
		hasDefault bool
	}

	var switches []switchFrame

	for _, tag := range parser.CFTags(src, "cfif", "cfelseif", "cfelse", "cfloop", "cfswitch", "cfcase", "cfdefaultcase", "cfcatch") {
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
		default:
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

					stack = stack[:n]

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
func queryLoops(src string) queryLoopSet {
	if parser.IndexFold(src, "query") < 0 {
		return nil
	}

	cols := queryColumnsByName(src)

	type frame struct {
		openEnd int
		query   string
	}

	var (
		loops, outs []frame
		out         queryLoopSet
	)

	for _, tag := range parser.CFTags(src, "cfloop", "cfoutput") {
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

var (
	selectWordRe  = regexp.MustCompile(`(?i)\bselect\b`)
	fromWordRe    = regexp.MustCompile(`(?i)\bfrom\b`)
	selectLeadRe  = regexp.MustCompile(`(?i)^\s*(?:distinct\b|all\b|top\s*\(?\s*\d+\s*\)?(?:\s+percent)?(?:\s+with\s+ties)?)\s*`)
	columnAliasRe = regexp.MustCompile(`^\s*([A-Za-z_]\w*)\s*=[^=]`)
	columnTailRe  = regexp.MustCompile(`(?:\[([^\]]+)\]|"([^"]+)"|([A-Za-z_]\w*))\s*$`)
)

// queryColumnsByName maps each <cfquery name> in src to the lowercased
// columns it selects. A name with any query whose columns cannot be read maps
// to nil.
func queryColumnsByName(src string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	unknown := map[string]bool{}

	var openName string

	openEnd := -1

	for _, tag := range parser.CFTags(src, "cfquery") {
		if !tag.Close {
			n, _ := tag.Attr("name")
			openName, openEnd = strings.ToLower(strings.TrimSpace(n)), tag.End

			continue
		}

		if openEnd < 0 || openName == "" {
			continue
		}

		name := openName
		cols := selectColumns(src[openEnd:tag.Start])
		openEnd = -1

		if cols == nil {
			unknown[name] = true

			continue
		}

		if out[name] == nil {
			out[name] = map[string]bool{}
		}

		for c := range cols {
			out[name][c] = true
		}
	}

	for n := range unknown {
		delete(out, n)
	}

	return out
}

// selectColumns reads the result columns of a query body's first top-level
// SELECT: each item's alias, or its column name without the table. It returns
// nil when the list cannot be read.
func selectColumns(body string) map[string]bool {
	body = maskCFMLComments(body)
	if strings.Contains(body, "<cf") || strings.Contains(body, "<CF") {
		// A <cfif> or <cfqueryparam> may sit in the WHERE clause; only the
		// SELECT list itself must be plain.
		body = cutAtFrom(body)
		if body == "" || strings.Contains(strings.ToLower(body), "<cf") {
			return nil
		}
	}

	loc := firstTopLevel(body, selectWordRe)
	if loc < 0 {
		return nil
	}

	list := cutAtFrom(body[loc+len("select"):])
	list = selectLeadRe.ReplaceAllString(list, "")

	if strings.ContainsAny(list, "#*") || strings.TrimSpace(list) == "" {
		return nil
	}

	out := map[string]bool{}

	for _, item := range splitTopLevel(list) {
		if m := columnAliasRe.FindStringSubmatch(item); m != nil {
			out[strings.ToLower(m[1])] = true

			continue
		}

		if m := columnTailRe.FindStringSubmatch(item); m != nil {
			out[strings.ToLower(strings.TrimSpace(m[1]+m[2]+m[3]))] = true
		}
	}

	return out
}

// cutAtFrom returns s up to its first top-level FROM (all of s when none).
func cutAtFrom(s string) string {
	if i := firstTopLevel(s, fromWordRe); i >= 0 {
		return s[:i]
	}

	return s
}

// firstTopLevel returns the offset of re's first match in s outside
// parentheses and quotes, or -1.
func firstTopLevel(s string, re *regexp.Regexp) int {
	for _, m := range re.FindAllStringIndex(s, -1) {
		if depthAt(s, m[0]) == 0 {
			return m[0]
		}
	}

	return -1
}

func depthAt(s string, end int) int {
	depth := 0

	var quote byte

	for i := range end {
		c := s[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		}
	}

	if quote != 0 {
		return -1
	}

	return depth
}

// splitTopLevel splits a SELECT list at the commas outside parentheses and
// quotes.
func splitTopLevel(list string) []string {
	var (
		out   []string
		quote byte
	)

	depth, start := 0, 0

	for i := range len(list) {
		c := list[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			out = append(out, list[start:i])
			start = i + 1
		}
	}

	return append(out, list[start:])
}

// funcLocals are a template's <cffunction> bodies and the names each declares
// for itself: `var` locals and <cfargument>s. Inside one, an unscoped read of
// such a name is the function's own, never the request value of that name.
type funcLocals []struct {
	span  [2]int
	names map[string]bool
}

var varDeclRe = regexp.MustCompile(`(?i)\bvar\s+([A-Za-z_]\w*)`)

func functionLocals(src string) funcLocals {
	if parser.IndexFold(src, "cffunction") < 0 {
		return nil
	}

	var (
		out  funcLocals
		open []int
	)

	for _, tag := range parser.CFTags(src, "cffunction") {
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

		for _, m := range varDeclRe.FindAllStringSubmatch(maskCFMLComments(body), -1) {
			names[strings.ToLower(m[1])] = true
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
