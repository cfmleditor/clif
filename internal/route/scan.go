package route

import (
	"slices"
	"sort"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
)

// Source says which syntax a route was written in.
type Source string

// The syntaxes a route can appear in.
const (
	// SourceAttribute is an HTML attribute: data-view="a.b.c".
	SourceAttribute Source = "attribute"

	// SourceQueryParam is a URL parameter: href="index.cfm?do=a.b.c".
	SourceQueryParam Source = "query"

	// SourceProperty is a JavaScript object key: { view: "a.b.c" }.
	SourceProperty Source = "property"

	// SourceFunctionArg is a function's first string argument: redirect("a.b.c").
	SourceFunctionArg Source = "function"
)

// Ref is one route string found in source, with enough position for an editor to
// put a link on it.
type Ref struct {
	Source Source // which syntax it was written in
	Name   string // the attribute, parameter or property name, lower-cased
	Value  string // the route, as written
	Line   uint32 // 0-based, as the parser numbers lines
	Start  uint32 // byte offset of the value's first character, from the file start
	End    uint32 // byte offset one past its last character
	Col    uint32 // 0-based byte column of the value's first character

	// Module is the call's module argument, view( view = "x", module = "shop" ),
	// or ComputedModule where that is no literal.
	Module string

	// Route is what is resolved where that is not Value: `users/show`, of
	// either string in redirectTo( controller = "users", action = "show" ).
	// One that starts with a dot is of the controller the file belongs to.
	Route string

	// NamedRoute marks a Value that is a route's name, linkTo( route =
	// "users" ), and Verb is the HTTP method it is for, in upper case: "" where
	// that is an expression.
	NamedRoute bool
	Verb       string

	// Unsure marks a value under the name of a URL parameter in what may be
	// anything, { event : "user.created" }: a route only where it has a target.
	Unsure bool
}

// ActionStart is where the route spells action, its last word, as an offset in
// Value: ok is false where it leaves the action to a default, or names only the
// controller of a pair.
func (r *Ref) ActionStart(action string) (at int, ok bool) {
	at = len(r.Value) - len(action)
	if action == "" || at < 0 || !strings.EqualFold(r.Value[at:], action) || at > 0 && strings.IndexByte("./:#", r.Value[at-1]) < 0 {
		return 0, false
	}

	return at, r.Route == "" || r.Route == "."+r.Value || strings.HasSuffix(r.Route, "/"+r.Value)
}

// ComputedModule is the Ref.Module of a call whose module is an expression.
const ComputedModule = "#"

// notRoutes are the arguments of the presets' functions that name no route.
var notRoutes = []string{
	"args", "eventarguments", "module", "layout", "querystring", "params", "url", "uri", "baseurl",
	"append", "preserve", "path", "text", "anchor", "host", "protocol", "key", "default", "controller",
	"suffix", "cachesuffix", "cacheprovider", "defaultcacheprovider", "persist", "persiststruct",
}

// Scan finds every route in content.
//
// A byte scan rather than a tree-sitter walk on purpose. Routes live in HTML
// interleaved with CFML tags, in URLs inside attribute values, and in JavaScript
// object literals inside <script> blocks — places where the CST either has no node
// for the thing or hands back the whole run as one opaque token. A scan finds them
// all, and the cost of a wrong one is a route that resolves to nothing and
// produces no edge, so over-reaching here is cheap and under-reaching is not.
//
// Matching is done first and positions are assigned afterwards, in one pass over
// the matches in offset order. Tracking lines inside the matchers meant every one
// of them had to remember to count the newlines inside a value it skipped over,
// which is the sort of bookkeeping that is right until a fourth syntax is added.
func Scan(content string, cfg *Config) []Ref {
	if content == "" {
		return nil
	}

	found := make([]Ref, 0, 8)
	found = append(found, scanAttributes(content, normalise(cfg.Attributes))...)
	found = append(found, scanQueryParams(content, normalise(cfg.QueryParams))...)
	found = append(found, scanFields(content, normalise(cfg.QueryParams))...)
	found = append(found, scanProperties(content, normalise(cfg.Properties))...)
	found = append(found, scanFunctionArgs(content, normalise(cfg.Functions), cfg)...)

	if len(found) == 0 {
		return nil
	}

	sort.Slice(found, func(i, j int) bool {
		return found[i].Start < found[j].Start || found[i].Start == found[j].Start && !found[i].Unsure && found[j].Unsure
	})

	// An attribute value can hold a query parameter — href="x.cfm?do=a.b.c" is
	// matched by both an attribute rule for href and a query rule for do — so of
	// two overlapping matches the shorter wins. The inner one is the route; the
	// outer is the URL that carries it, and keeping that instead would leave every
	// link on the page as an unresolvable ref.
	deduped := found[:0]

	for i := range found {
		r := &found[i]
		if n := len(deduped); n > 0 && r.Start < deduped[n-1].End {
			if r.End-r.Start < deduped[n-1].End-deduped[n-1].Start {
				deduped[n-1] = *r
			}

			continue
		}

		deduped = append(deduped, *r)
	}

	assignPositions(content, deduped)

	return deduped
}

// assignPositions fills Line and Col from each match's byte offset, walking the
// content once. The refs must already be sorted by Start.
func assignPositions(content string, refs []Ref) {
	line := uint32(0)
	lineStart := 0
	at := 0

	for i := range refs {
		for ; at < int(refs[i].Start) && at < len(content); at++ {
			if content[at] == '\n' {
				line++
				lineStart = at + 1
			}
		}

		refs[i].Line = line
		refs[i].Col = refs[i].Start - uint32(lineStart)
	}
}

// scanAttributes finds name="value" and name='value'.
// firstBytes is the set of bytes any of these names can begin with, both cases.
//
// The scanners below used to test every position in the document for the start
// of an identifier and then hand it to a matcher. But a name can only match
// where its own first byte is, and a convention configures a handful of names —
// "data-view", "data-read", "data-process" share one. One array lookup rejects
// almost every byte in the file before any of that runs.
func firstBytes(names []string) *[256]bool {
	var set [256]bool

	for _, n := range names {
		if n == "" {
			continue
		}

		c := n[0]
		set[c] = true

		// Matching is case-insensitive, so both spellings of the first byte have
		// to be in the set or the fast path would reject the very thing the slow
		// path was going to accept.
		if c >= 'a' && c <= 'z' {
			set[c-32] = true
		}

		if c >= 'A' && c <= 'Z' {
			set[c+32] = true
		}
	}

	return &set
}

func scanAttributes(content string, names []string) []Ref {
	if len(names) == 0 {
		return nil
	}

	var out []Ref

	first := firstBytes(names)

	for i := 0; i < len(content); i++ {
		if !first[content[i]] {
			continue
		}

		if !lex.IsWordStart(content[i]) || (i > 0 && isNamePart(content[i-1])) {
			continue
		}

		name, start, end, next := matchNamedValue(content, i, names, true)
		if name == "" {
			continue
		}

		if value := content[start:end]; value != "" {
			out = append(out, Ref{
				Source: SourceAttribute, Name: name, Value: value,
				Start: conv.Uint32(start), End: conv.Uint32(end),
			})
		}

		i = next - 1
	}

	return out
}

// scanProperties finds key: "value", "key": "value" and 'key': 'value'.
func scanProperties(content string, names []string) []Ref {
	if len(names) == 0 {
		return nil
	}

	var out []Ref

	first := firstBytes(names)

	for i := 0; i < len(content); i++ {
		// A quoted key starts at the quote, so those open a candidate too.
		if !first[content[i]] && content[i] != '"' && content[i] != '\'' {
			continue
		}

		at := i

		// A quoted key: step over the opening quote so the name matcher sees the
		// name, and require the matching quote before the colon.
		quoted := byte(0)
		if content[i] == '"' || content[i] == '\'' {
			quoted = content[i]
			at = i + 1
		}

		if at >= len(content) || !lex.IsWordStart(content[at]) {
			continue
		}

		if quoted == 0 && at > 0 && isPropNamePart(content[at-1]) {
			continue
		}

		name, start, end, next := matchPropertyValue(content, at, names, quoted)
		if name == "" {
			continue
		}

		if value := content[start:end]; value != "" {
			out = append(out, Ref{
				Source: SourceProperty, Name: name, Value: value,
				Start: conv.Uint32(start), End: conv.Uint32(end),
			})
		}

		i = next - 1
	}

	return out
}

// scanQueryParams finds ?name=value and &name=value.
//
// The value is unquoted — it sits inside the enclosing href's quotes — so it runs
// to the next URL delimiter. "&amp;" is treated as a delimiter too, because that
// is how an ampersand is written in the markup these links live in and a value
// that swallowed it would never resolve.
func scanQueryParams(content string, names []string) []Ref {
	if len(names) == 0 {
		return nil
	}

	var out []Ref

	// Straight to the next delimiter. This tested every byte in the file for two
	// values; IndexAny is vectorised and the delimiters are sparse.
	for i := 0; i < len(content); i++ {
		j := strings.IndexAny(content[i:], "?&")
		if j < 0 {
			break
		}

		i += j

		at := i + 1
		// Four bytes, compared where they sit.
		//
		// This lowercased the whole of the rest of the file to test a prefix of
		// four characters, once per '?' or '&' in the document. On a 64,000-line
		// component that was 1.8GB allocated and 64% of the scan's time — three
		// seconds for a single textDocument/documentLink, and the same three
		// seconds behind every go-to-definition before the scan was narrowed to
		// the cursor. The cost was not the scanning; it was this line.
		if at+4 <= len(content) && strings.EqualFold(content[at:at+4], "amp;") {
			at += 4
		}

		name, start, end, next := matchNamedValue(content, at, names, false)
		if name == "" {
			continue
		}

		if value := content[start:end]; value != "" {
			out = append(out, Ref{
				Source: SourceQueryParam, Name: name, Value: value,
				Start: conv.Uint32(start), End: conv.Uint32(end),
			})
		}

		i = next - 1
	}

	return out
}

// scanFields finds the route a form sends under a URL parameter's name:
// <input type="hidden" name="muraAction" value="cArch.list">, and what a script
// gives it, form.muraAction.value = 'cArch.list', or sends with a request,
// { muraAction : "cArch.list" } or "muraAction=cArch.list&id=1". The name of one is often
// `action` or `event`, and of no route, so one word is not taken for one.
func scanFields(content string, names []string) []Ref {
	var out []Ref

	for _, name := range names {
		for from := 0; ; {
			at := lex.IndexFold(content[from:], name)
			if at < 0 {
				break
			}

			at += from
			from = at + len(name)

			if at == 0 || from >= len(content) {
				continue
			}

			start, unsure := -1, false

			after := from
			if (content[from] == '"' || content[from] == '\'') && content[from] == content[at-1] {
				after++
			}

			switch colon := lex.SkipSpace(content, after); {
			case colon < len(content) && content[colon] == ':' && content[at-1] != '.' && !lex.IsWord(content[at-1]):
				// $.post( url, { event : "main.save" } ).
				start, unsure = lex.SkipSpace(content, colon+1), true
			case (content[at-1] == '"' || content[at-1] == '\'') && content[from] == '=':
				// $.get( url, "event=main.save&id=" + id ).
				if end := from + 1 + strings.IndexAny(content[from+1:], "&\"' \t\r\n<>#()"); end > from+1 {
					if value := content[from+1 : end]; strings.ContainsAny(value, ".:") {
						out = append(out, Ref{
							Source: SourceQueryParam, Name: name, Value: value, Unsure: true,
							Start: conv.Uint32(from + 1), End: conv.Uint32(end),
						})
					}
				}

				continue
			case (content[at-1] == '"' || content[at-1] == '\'') && content[from] == content[at-1]:
				start = fieldValue(content, at-1)
			case content[at-1] == '.' && lex.HasPrefixFold(content[from:], ".value"):
				if eq := lex.SkipSpace(content, from+len(".value")); eq+1 < len(content) && content[eq] == '=' && content[eq+1] != '=' {
					start = lex.SkipSpace(content, eq+1)
				}
			}

			if start < 0 || start >= len(content) || content[start] != '"' && content[start] != '\'' {
				continue
			}

			length := strings.IndexByte(content[start+1:], content[start])
			if length < 0 {
				continue
			}

			value := content[start+1 : start+1+length]
			if !strings.ContainsAny(value, ".:") || strings.ContainsAny(value, "# \t\r\n<>()") {
				continue
			}

			out = append(out, Ref{
				Source: SourceQueryParam, Name: name, Value: value, Unsure: unsure,
				Start: conv.Uint32(start + 1), End: conv.Uint32(start + 1 + length),
			})
		}
	}

	return out
}

// maxFieldTag is the longest <input> tag a field is looked for in.
const maxFieldTag = 2048

// fieldValue is where the value attribute's quote is, of the field whose name
// attribute's opening quote is at quote, or -1.
func fieldValue(content string, quote int) int {
	base := max(0, quote-maxFieldTag)
	before := strings.TrimRight(content[base:quote], " \t\r\n")

	before, named := strings.CutSuffix(before, "=")
	if before = strings.TrimRight(before, " \t\r\n"); !named || len(before) < 4 || !strings.EqualFold(before[len(before)-4:], "name") {
		return -1
	}

	open := strings.LastIndexByte(before, '<')
	if open < 0 || !slices.ContainsFunc([]string{"<input", "<cfinput", "<button"}, func(tag string) bool { return lex.HasPrefixFold(before[open:], tag) }) {
		return -1
	}

	open += base
	attr := ""

	for i, limit := open+1, min(len(content), open+maxFieldTag); i < limit; {
		switch c := content[i]; {
		case c == '>':
			return -1
		case c == '"' || c == '\'':
			if strings.EqualFold(attr, "value") {
				return i
			}

			length := strings.IndexByte(content[i+1:limit], c)
			if length < 0 {
				return -1
			}

			i += length + 2
			attr = ""
		case lex.IsWordStart(c):
			start := i
			for i < limit && isNamePart(content[i]) {
				i++
			}

			attr = content[start:i]
		default:
			i++
		}
	}

	return -1
}

// matchNamedValue reads `name=value` at i. With quotedOnly the value must be
// quoted; otherwise an unquoted value runs to the next URL delimiter.
func matchNamedValue(content string, i int, names []string, quotedOnly bool) (key string, valueStart, valueEnd, next int) {
	for _, name := range names {
		if len(content)-i < len(name)+2 || !strings.EqualFold(content[i:i+len(name)], name) {
			continue
		}

		// The name must end here, or "do" would match inside "domain".
		j := i + len(name)
		if j < len(content) && isNamePart(content[j]) {
			continue
		}

		j = lex.SkipSpace(content, j)
		if j >= len(content) || content[j] != '=' {
			continue
		}

		j = lex.SkipSpace(content, j+1)
		if j >= len(content) {
			continue
		}

		if content[j] == '"' || content[j] == '\'' {
			quote := content[j]
			j++
			start := j

			for j < len(content) && content[j] != quote && content[j] != '\n' {
				j++
			}

			if j >= len(content) || content[j] != quote {
				continue
			}

			return name, start, j, j + 1
		}

		if quotedOnly {
			continue
		}

		start := j
		for j < len(content) && !isURLDelimiter(content[j]) {
			j++
		}

		return name, start, j, j
	}

	return "", 0, 0, 0
}

// matchPropertyValue reads `name: "value"` at i, where quote is the quote that
// opened the key name, or 0 when the key is bare.
func matchPropertyValue(content string, i int, names []string, keyQuote byte) (key string, valueStart, valueEnd, next int) {
	for _, name := range names {
		if len(content)-i < len(name)+3 || !strings.EqualFold(content[i:i+len(name)], name) {
			continue
		}

		// isNamePart is not used here: it counts ":" as part of a name, which is
		// right for an attribute like xlink:href and exactly wrong for an object
		// key, where the colon is the thing that ends the name.
		j := i + len(name)
		if j < len(content) && isPropNamePart(content[j]) {
			continue
		}

		if keyQuote != 0 {
			if j >= len(content) || content[j] != keyQuote {
				continue
			}

			j++
		}

		j = lex.SkipSpace(content, j)
		if j >= len(content) || content[j] != ':' {
			continue
		}

		j = lex.SkipSpace(content, j+1)
		if j >= len(content) || (content[j] != '"' && content[j] != '\'') {
			continue
		}

		quote := content[j]
		j++
		start := j

		for j < len(content) && content[j] != quote && content[j] != '\n' {
			j++
		}

		if j >= len(content) || content[j] != quote {
			continue
		}

		return name, start, j, j + 1
	}

	return "", 0, 0, 0
}

// scanFunctionArgs finds name("value") and name('value'), taking the first
// argument.
//
// The value is cut at the first URL delimiter, because a route passed to a
// redirect routinely carries what follows it in the URL:
// redirect('intranet.client.detail&customercode=x') names the route
// intranet.client.detail. Rejecting the whole string for containing an ampersand
// would lose every one of those.
//
// Of a preset's functions, whose arguments are known, a string that is no
// route is left out: one of an argument that names none (notRoutes), or in a
// struct or an array.
func scanFunctionArgs(content string, names []string, cfg *Config) []Ref {
	if len(names) == 0 {
		return nil
	}

	var out []Ref

	first := firstBytes(names)

	for i := 0; i < len(content); i++ {
		if !first[content[i]] {
			continue
		}

		if !lex.IsWordStart(content[i]) || (i > 0 && isPropNamePart(content[i-1])) {
			continue
		}

		name, spans, next := matchCallArgs(content, i, names)
		if name == "" {
			continue
		}

		if name == "to" && mapsObject(content[max(0, i-callArgBudget):i]) {
			i = next - 1

			continue
		}

		var module, pair string
		if cfg.PerApplication {
			module, pair = argValue(spans, "module"), actionPair(cfg, spans)
		}

		for i := range spans {
			span := &spans[i]
			if span.start == span.end {
				continue
			}

			route := ""

			if cfg.ControllerActions && !span.nested && (span.arg == "controller" || span.arg == "action") {
				if route = pair; route == "" {
					continue
				}
			} else if cfg.PerApplication && !mayNameRoute(cfg, name, span, i) {
				continue
			}

			// Trim at the delimiter, keeping Start/End on what is left so an editor
			// underlines the route and not the query string after it.
			value := content[span.start:span.end]
			for j := 0; j < len(value); j++ {
				if isURLDelimiter(value[j]) {
					value = value[:j]

					break
				}
			}

			if value == "" {
				continue
			}

			ref := Ref{
				Source: SourceFunctionArg, Name: name, Value: value,
				Start: conv.Uint32(span.start), End: conv.Uint32(span.start + len(value)),
				Module: module, Route: route,
			}

			if cfg.ControllerActions && route == "" && !NamesView(name) {
				ref.NamedRoute, ref.Verb = true, verbOf(name, spans)
			}

			out = append(out, ref)
		}

		i = next - 1
	}

	return out
}

// mapsObject reports whether before, the text up to a to(, ends in the chain
// of a WireBox mapping: map( "Users" ).to( "models.UserService" ) names a
// component, where a route's .to( "users.list" ) names an action.
func mapsObject(before string) bool {
	for {
		before = strings.TrimRight(before, " \t\r\n")

		called := strings.HasSuffix(before, ".")
		if called {
			before = strings.TrimRight(before[:len(before)-1], " \t\r\n")
		}

		if !called || !strings.HasSuffix(before, ")") {
			return false
		}

		open, depth := len(before)-1, 0

		for ; open >= 0; open-- {
			if before[open] == ')' {
				depth++
			} else if before[open] == '(' {
				depth--

				if depth == 0 {
					break
				}
			}
		}

		if open < 0 {
			return false
		}

		before = strings.TrimRight(before[:open], " \t\r\n")
		start := len(before)

		for start > 0 && isNamePart(before[start-1]) {
			start--
		}

		if lex.HasPrefixFold(before[start:], "map") {
			return true
		}

		before = before[:start]
	}
}

// callArgBudget bounds how far past a call's opening paren the scan will look for
// its close. A missing or mismatched paren — in generated code, in a fragment
// inside a string, in a file the scan reached mid-write — would otherwise walk to
// the end of the file for every call. The budget is generous enough for the
// longest real argument list and finite, which is the property that matters.
const callArgBudget = 4000

// matchCallArgs reads `name(...)` at i and returns the bounds of every quoted
// string in the argument list.
//
// Every argument, not the first, and regardless of how it is named. A route may
// be passed positionally, or as route="a.b.c", or as r="a.b.c" — the parameter
// name is the caller's business and a scanner that had to be told it would need a
// config entry per function per codebase. Taking every string literal and letting
// Plausible and resolution reject the rest costs an unresolvable route, which
// produces no edge; requiring the name costs every call that spells it
// differently.
//
// Nested calls are included: redirect(buildRoute("a.b.c")) puts the route one
// level down, and there is no reading of that where the string is not the route.
func matchCallArgs(content string, i int, names []string) (string, []argString, int) {
	for _, name := range names {
		if len(content)-i < len(name)+3 || !strings.EqualFold(content[i:i+len(name)], name) {
			continue
		}

		j := i + len(name)
		if j < len(content) && isPropNamePart(content[j]) {
			continue
		}

		j = lex.SkipSpace(content, j)
		if j >= len(content) || content[j] != '(' {
			continue
		}

		spans, next, ok := stringsInCall(content, j)
		if !ok {
			continue
		}

		return name, spans, next
	}

	return "", nil, 0
}

// mayNameRoute reports whether a string given to a preset's function can be a
// route. Wheels' functions take any argument, a flash message or a parameter
// of the URL, so only those that name a template or a route can there.
func mayNameRoute(cfg *Config, function string, span *argString, at int) bool {
	if span.nested || slices.Contains(notRoutes, span.arg) {
		return false
	}

	switch {
	case !cfg.ControllerActions:
		return true
	case NamesView(function):
		return span.arg == "" || span.arg == "template" || span.arg == "partial"
	default:
		return span.arg == "route" || span.arg == "" && at == 0 && function == "urlfor"
	}
}

// verbOf is the HTTP method a call's route is for: what it says, else a form's
// or a button's POST and a link's GET.
func verbOf(function string, spans []argString) string {
	switch verb := argValue(spans, "method"); {
	case verb == ComputedModule:
		return ""
	case verb != "":
		return strings.ToUpper(verb)
	case function == "buttonto" || function == "startformtag":
		return "POST"
	default:
		return "GET"
	}
}

// argValue is the value of the argument name among a call's: "" where it is
// not given, ComputedModule where it is no literal.
func argValue(spans []argString, name string) string {
	for i := range spans {
		if spans[i].start == spans[i].end && spans[i].arg == name {
			return spans[i].value
		}
	}

	return ""
}

// actionPair is the route of a call that names its controller and action in
// an argument each (Config.ControllerActions), or "" where it names neither, or
// one is no literal. The action is index where only the controller is given,
// and the controller is the file's where only the action is.
func actionPair(cfg *Config, spans []argString) string {
	if !cfg.ControllerActions {
		return ""
	}

	controller, action := argValue(spans, "controller"), argValue(spans, "action")

	switch {
	case controller == ComputedModule || action == ComputedModule || controller == "" && action == "":
		return ""
	case controller == "":
		return "." + action
	case action == "":
		action = "index"
	}

	return strings.ReplaceAll(strings.Trim(controller, "/"), ".", "/") + "/" + action
}

// argString is a quoted string in a call's argument list.
type argString struct {
	start, end int    // the string's text
	arg        string // the named argument it is in, lowercased
	nested     bool   // in a struct or an array
	value      string // of an argument in valuedArgs, whose span is empty
}

func isBlank(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

// argNameAt is the name of the argument whose `=` or `:` is at i, lowercased,
// or "" where that is an operator: a name follows the call's ( or a comma.
func argNameAt(content string, open, i int) string {
	end := i
	for end > open+1 && isBlank(content[end-1]) {
		end--
	}

	start := end
	for start > open+1 && lex.IsWord(content[start-1]) {
		start--
	}

	at := start
	for at > open+1 && isBlank(content[at-1]) {
		at--
	}

	if start == end || content[at-1] != '(' && content[at-1] != ',' {
		return ""
	}

	return strings.ToLower(content[start:end])
}

// valuedArgs are the arguments that say something of the call's others.
var valuedArgs = []string{"module", "controller", "action", "method"}

// literalAt is the argument's value that starts at i, or ComputedModule.
func literalAt(content string, i int) string {
	i = lex.SkipSpace(content, i)
	if i < len(content) && (content[i] == '"' || content[i] == '\'') {
		if n := strings.IndexByte(content[i+1:], content[i]); n > 0 && !strings.ContainsAny(content[i+1:i+1+n], "#\n") {
			return content[i+1 : i+1+n]
		}
	}

	return ComputedModule
}

// stringsInCall walks from the opening paren to its match, collecting quoted
// strings. It reports false when the call does not close within the budget.
func stringsInCall(content string, open int) ([]argString, int, bool) {
	var spans []argString

	depth, brackets, arg := 0, 0, ""
	limit := min(open+callArgBudget, len(content))

	for j := open; j < limit; j++ {
		switch c := content[j]; c {
		case '/':
			if next, ok := skipCallComment(content, j, limit); ok {
				j = next

				continue
			}
		case '(':
			depth++
		case ')':
			depth--

			if depth == 0 {
				return spans, j + 1, true
			}
		case '{', '[':
			brackets++
		case '}', ']':
			brackets--
		case ',':
			if depth == 1 && brackets == 0 {
				arg = ""
			}
		case '=', ':':
			if depth != 1 || brackets != 0 {
				continue
			}

			if name := argNameAt(content, open, j); name != "" {
				arg = name
				if slices.Contains(valuedArgs, name) {
					spans = append(spans, argString{arg: name, value: literalAt(content, j+1)})
				}
			}
		case '"', '\'':
			start := j + 1

			k, ok := scanCallString(content, start, limit, c)
			if !ok {
				return nil, 0, false
			}

			if k > start {
				spans = append(spans, argString{start: start, end: k, arg: arg, nested: brackets > 0})
			}

			j = k
		}
	}

	return nil, 0, false
}

// skipCallComment advances past a // or /* ... */ comment starting at j,
// returning the index of its final byte (so the caller's j++ moves past it).
func skipCallComment(content string, j, limit int) (int, bool) {
	if j+1 >= limit {
		return j, false
	}

	if content[j+1] == '/' {
		j += 2
		for j < limit && content[j] != '\n' {
			j++
		}

		return j, true
	}

	if content[j+1] == '*' {
		j += 2
		for j+1 < limit && (content[j] != '*' || content[j+1] != '/') {
			j++
		}

		if j+1 < limit {
			return j + 1, true
		}

		return limit, true
	}

	return j, false
}

// scanCallString finds the closing unescaped quote for a single-line CFML
// string literal (handling doubled-quote escapes) starting at start.
func scanCallString(content string, start, limit int, quote byte) (int, bool) {
	for k := start; k < limit && content[k] != '\n'; k++ {
		if content[k] != quote {
			continue
		}

		if k+1 < limit && content[k+1] == quote {
			k++

			continue
		}

		return k, true
	}

	return 0, false
}

func isURLDelimiter(c byte) bool {
	switch c {
	case '&', '?', '"', '\'', '#', '<', '>', ' ', '\t', '\r', '\n', ')', '}':
		return true
	default:
		return false
	}
}

func isNamePart(c byte) bool {
	return isPropNamePart(c) || c == ':'
}

// isPropNamePart is isNamePart without the colon, for JavaScript object keys.
func isPropNamePart(c byte) bool {
	return lex.IsWordStart(c) || c >= '0' && c <= '9' || c == '-' || c == '$'
}
