package refs

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
)

// Uses of a function the parse records no call for, so that one used only this
// way was counted as not used:
//
//   - by name: <cfinvoke component="A" method="save">, invoke( o, "save" ) and
//     o[ "save" ](). A computed name (`method="get#x#"`) names no function;
//   - as a value: arrayMap( rows, save ), arrayEach( rows, o.save ). Such a word
//     is mostly a variable or a key, so it counts only when it is followed to
//     the function (matcher.match).

// addOtherUses adds the uses of the names searched for that are no call to
// calls, in the order they stand.
func (m *matcher) addOtherUses() {
	regions := parser.ClassifyRegions(m.content)
	b := byName{m: m, lines: parser.NewLineTable(m.content), regions: regions}

	for _, r := range regions {
		switch r.Kind {
		case parser.RegionScript:
			b.code(r.Text, r.Offset)
		case parser.RegionTag:
			pos := 0

			for _, tag := range parser.CFTags(r.Text) {
				if tag.Start > pos {
					b.markupHashes(r.Text[pos:tag.Start], r.Offset+pos)
				}

				pos = max(pos, tag.End)

				switch {
				case tag.Close:
				case tag.Name == "cfinvoke":
					b.tag(&tag, r.Offset+tag.Start)
				default:
					b.code(tag.Text(), r.Offset+tag.Start)
				}
			}

			if pos < len(r.Text) {
				b.markupHashes(r.Text[pos:], r.Offset+pos)
			}
		case parser.RegionSkip:
		}
	}

	if len(b.calls) == 0 {
		return
	}

	m.other = make(map[uint32]useKind, len(b.calls))
	for i := range b.calls {
		m.other[b.calls[i].StartByte] = b.kinds[i]
	}

	m.calls = append(slices.Clone(m.calls), b.calls...)

	slices.SortStableFunc(m.calls, func(x, y parser.CallSite) int { return int(x.Line) - int(y.Line) })
}

// wanted reports whether name is one of the functions searched for.
func (m *matcher) wanted(name string) bool {
	if m.known != nil {
		return m.known(strings.ToLower(name))
	}

	return slices.ContainsFunc(m.names, func(n string) bool { return strings.EqualFold(n, name) })
}

// OtherUse is a use of a function that is no call, followed to the function:
// it is called by name, or passed on as a value for something else to call.
type OtherUse struct {
	Line   uint32 // 0-based
	Target resolve.CallTarget
}

// OtherUses is the uses of functions in pr, the parse of file, that are no
// call, for a map of what uses what. known says whether a name, lowercased, is
// a function's at all, since most words passed on are data.
func OtherUses(r *resolve.Resolver, file string, pr *parser.ParseResult, known func(name string) bool) []OtherUse {
	m := &matcher{resolver: r, file: file, content: pr.Content, pr: pr, known: known}
	m.addOtherUses()

	var out []OtherUse

	for i := range m.calls {
		call := &m.calls[i]

		target, reason := r.ResolveCallTarget(call, pr, filepath.Dir(file))
		if reason == "" && target.Kind.Definite() && target.URI.IsFile() {
			out = append(out, OtherUse{Line: call.Line, Target: target})
		}
	}

	return out
}

// CallByName is the call of the function name, by name, whose name starts at
// byte at of pr, the parse of file: `method="save"` of a <cfinvoke>, or
// `invoke( o, "save" )`. nil when there is none.
func CallByName(file string, pr *parser.ParseResult, name string, at int) *parser.CallSite {
	m := &matcher{file: file, content: pr.Content, pr: pr, names: []string{name}}
	m.addOtherUses()

	for i := range m.calls {
		if call := &m.calls[i]; int(call.StartByte) == at && m.other[call.StartByte] == useByName {
			return call
		}
	}

	return nil
}

// NamedCalls is the calls by name in pr, the parse of file: the method of a
// <cfinvoke>, of invoke( o, "save" ) and of o[ "save" ]().
func NamedCalls(file string, pr *parser.ParseResult) []parser.CallSite {
	if lex.IndexFold(pr.Content, "invoke") < 0 && !hasQuotedKeyCall(pr.Content) {
		return nil
	}

	m := &matcher{file: file, content: pr.Content, pr: pr, known: func(string) bool { return true }, namedOnly: true}
	m.addOtherUses()

	var out []parser.CallSite

	for i := range m.calls {
		if call := &m.calls[i]; call.HasSpan && m.other[call.StartByte] == useByName {
			out = append(out, *call)
		}
	}

	return out
}

// hasQuotedKeyCall reports whether content holds a quote, a `]` and a `(`,
// spaces between them aside: what ends the name in o[ "save" ]().
func hasQuotedKeyCall(content string) bool {
	for from := 0; ; {
		i := strings.IndexByte(content[from:], ']')
		if i < 0 {
			return false
		}

		at := from + i
		from = at + 1

		if after := lex.SkipSpace(content, from); after >= len(content) || content[after] != '(' {
			continue
		}

		before := trimSpaceRight(content[max(0, at-maxKeySpace):at])
		if strings.HasSuffix(before, `"`) || strings.HasSuffix(before, "'") {
			return true
		}
	}
}

// maxKeySpace bounds the blanks looked past before a key's `]`.
const maxKeySpace = 64

// byName collects the calls by name of one file.
type byName struct {
	m       *matcher
	lines   parser.LineTable
	regions []parser.Region
	calls   []parser.CallSite
	kinds   []useKind

	// vars is whether the file gives each name a value, by the name lowercased.
	vars    map[string]bool
	scanned bool
}

// markupHashes reads the #expr# interpolations in markup outside CF tags (such
// as `<cfoutput>#invoke(svc, "save")#</cfoutput>`).
func (b *byName) markupHashes(text string, base int) {
	MarkupHashes(text, func(from, to int) bool {
		b.code(text[from:to], base+from)

		return true
	})
}

// MarkupHashes gives each #expr# in text, markup between two CF tags, by where
// the expression begins and ends, until yield returns false.
func MarkupHashes(text string, yield func(from, to int) bool) {
	for i := 0; i < len(text); i++ {
		if text[i] != '#' {
			continue
		}

		if i+1 < len(text) && text[i+1] == '#' {
			i++

			continue
		}

		start := i + 1
		end := -1
		quote := byte(0)

		for j := start; j < len(text); j++ {
			c := text[j]
			if quote != 0 {
				if c == quote {
					if j+1 < len(text) && text[j+1] == quote {
						j++
					} else {
						quote = 0
					}
				}

				continue
			}

			if c == '"' || c == '\'' {
				quote = c

				continue
			}

			if c == '#' {
				end = j

				break
			}
		}

		if end < 0 {
			break
		}

		if end > start && !yield(start, end) {
			return
		}

		i = end
	}
}

// isVariable reports whether the file gives name a value anywhere: a word of
// that name passed on is then the variable, not the function.
func (b *byName) isVariable(name string) bool {
	if b.vars == nil {
		b.vars = make(map[string]bool)
		for _, v := range b.m.pr.AllVars() {
			b.vars[strings.ToLower(v.Name)] = true
		}
	}

	lower := strings.ToLower(name)
	if b.vars[lower] {
		return true
	}

	if !b.scanned {
		b.scanned = true

		collectAssignedInRegions(b.regions, b.vars)
	}

	return b.vars[lower]
}

// collectAssignedInRegions records every variable name given a value in
// regions that the parse's variables do not show: `variables.name =`, a loop's
// `name in`, a CF tag attribute that names it (`item="local.name"`), or a
// closure's parameter. Comments and HTML tags are ignored.
func collectAssignedInRegions(regions []parser.Region, out map[string]bool) {
	for _, r := range regions {
		switch r.Kind {
		case parser.RegionScript:
			collectAssignedInScript(r.Text, out)
		case parser.RegionTag:
			for _, tag := range parser.CFTags(r.Text) {
				if tag.Close || tag.Name == "cffunction" {
					continue
				}

				switch tag.Name {
				case "cfset", "cfif", "cfelseif":
					collectAssignedInScript(tag.Text(), out)
				default:
					collectAssignedInTagAttrs(&tag, out)
				}
			}
		case parser.RegionSkip:
		}
	}
}

func recordAssignedAttrVal(val string, out map[string]bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}

	out[strings.ToLower(val)] = true

	if dot := strings.LastIndexByte(val, '.'); dot >= 0 && dot+1 < len(val) {
		out[strings.ToLower(val[dot+1:])] = true
	}
}

// collectAssignedInTagAttrs records any non-method attribute on a CF tag that
// names a variable (directly or under a dotted prefix like `local.name`).
func collectAssignedInTagAttrs(tag *parser.CFTag, out map[string]bool) {
	for k, v := range tag.Attrs() {
		if strings.EqualFold(k, "method") && tag.Name == "cfinvoke" {
			continue
		}

		recordAssignedAttrVal(v, out)
	}
}

// collectAssignedInScript scans script tokens once (skipping comments) and
// records all assignments, loop variables, script-tag output attributes, and
// closure parameters.
func collectAssignedInScript(text string, out map[string]bool) {
	sc := parser.NewSourceScanner(text)

	var toks []parser.Token

	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; t = sc.NextSkipComments() {
		toks = append(toks, t)
	}

	type parenFrame struct {
		open   int
		isFunc bool
	}

	var parens []parenFrame

	for i, t := range toks {
		switch t.Kind {
		case parser.TokLParen:
			parens = append(parens, parenFrame{open: i, isFunc: isFunctionParamOpen(toks, i)})
		case parser.TokRParen:
			if len(parens) == 0 {
				continue
			}

			top := parens[len(parens)-1]
			parens = parens[:len(parens)-1]

			isArrow := i+2 < len(toks) && toks[i+1].Kind == parser.TokEquals &&
				toks[i+2].Kind == parser.TokGT && toks[i+2].Offset == toks[i+1].Offset+1
			if top.isFunc || isArrow {
				recordParamNames(toks[top.open+1:i], out)
			}
		case parser.TokIdent:
			if isKeyOfAnother(toks, i) {
				continue
			}

			if i+1 < len(toks) {
				next := toks[i+1]
				if next.Kind == parser.TokEquals && (next.Offset+1 >= len(text) || text[next.Offset+1] != '=') {
					out[strings.ToLower(t.Value)] = true

					continue
				}

				if next.Kind == parser.TokIdent && strings.EqualFold(next.Value, "in") {
					out[strings.ToLower(t.Value)] = true

					continue
				}
			}
		case parser.TokString:
			if len(t.Value) < 2 || i < 2 || toks[i-1].Kind != parser.TokEquals || toks[i-2].Kind != parser.TokIdent {
				continue
			}

			if strings.EqualFold(toks[i-2].Value, "method") || beginsStatement(toks, i-2) {
				continue
			}

			recordAssignedAttrVal(t.Value[1:len(t.Value)-1], out)
		default:
		}
	}
}

// isFunctionParamOpen reports whether the `(` at toks[open] opens a function
// declaration or expression parameter list (`function(...)` or `function name(...)`).
func isFunctionParamOpen(toks []parser.Token, open int) bool {
	j := open - 1
	if j < 0 || toks[j].Kind != parser.TokIdent {
		return false
	}

	if strings.EqualFold(toks[j].Value, "function") {
		return true
	}

	j--
	for j >= 1 && toks[j].Kind == parser.TokDot && toks[j-1].Kind == parser.TokIdent {
		j -= 2
	}

	return j >= 0 && toks[j].Kind == parser.TokIdent && strings.EqualFold(toks[j].Value, "function")
}

// recordParamNames extracts declared parameter names from the tokens between
// `(` and `)` of a function or arrow parameter list.
func recordParamNames(params []parser.Token, out map[string]bool) {
	depth := 0
	inDefault := false
	lastIdent := ""

	flush := func() {
		if lastIdent != "" {
			out[strings.ToLower(lastIdent)] = true
			lastIdent = ""
		}
	}

	for _, t := range params {
		if depth > 0 {
			switch t.Kind {
			case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
				depth++
			case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
				depth--
			default:
			}

			continue
		}

		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokComma:
			flush()

			inDefault = false
		case parser.TokEquals:
			flush()

			inDefault = true
		case parser.TokSemicolon:
			return
		case parser.TokIdent:
			if !inDefault {
				lastIdent = t.Value
			}
		default:
		}
	}

	flush()
}

// isKeyOfAnother reports whether toks[i] is a key of something other than a
// scope: `controller.save = save` gives no variable of this file a value.
func isKeyOfAnother(toks []parser.Token, i int) bool {
	if i < 2 || toks[i-1].Kind != parser.TokDot {
		return false
	}

	if _, scope := parser.ScopeForPrefix(toks[i-2].Value); toks[i-2].Kind != parser.TokIdent || !scope {
		return true
	}

	return i > 2 && toks[i-3].Kind == parser.TokDot
}

// beginsStatement reports whether toks[i], a word an `=` follows, is a variable
// assigned to, `action = "save";`, and so no attribute of a script tag.
func beginsStatement(toks []parser.Token, i int) bool {
	if i == 0 {
		return true
	}

	switch prev := toks[i-1]; prev.Kind {
	case parser.TokSemicolon, parser.TokLBrace, parser.TokRBrace, parser.TokDot:
		return true
	case parser.TokIdent:
		return strings.EqualFold(prev.Value, "var")
	default:
		return false
	}
}

// useKind is how a use that is no call names the function.
type useKind uint8

const (
	useCall useKind = iota
	useByName
	useAsValue
)

// add records a call of name, which stands at the offset at, on target: a
// component's path or, with isPath false, an expression. "" is the page itself.
func (b *byName) add(kind useKind, name, target string, isPath bool, at int) {
	if !b.m.wanted(name) {
		return
	}

	line := b.lines.LineOf(at)
	call := parser.CallSite{
		FuncName: name, Line: conv.Uint32(line), Caller: b.m.pr.FuncScopeAt(line).Name,
		StartByte: conv.Uint32(at), EndByte: conv.Uint32(at + len(name)), HasSpan: true,
	}

	if isPath {
		call.Component = target
	} else {
		call.Variable = target
	}

	call.Resolved = target != ""

	b.calls = append(b.calls, call)
	b.kinds = append(b.kinds, kind)
}

// otherInvokeTargets are the attributes, lowercased, that give a <cfinvoke>
// something other than a component to call, or may.
var otherInvokeTargets = []string{"webservice", "object", "attributecollection"}

// tag reads a <cfinvoke>, which starts at the offset start.
func (b *byName) tag(tag *parser.CFTag, start int) {
	method, _ := tag.Attr("method")
	component, _ := tag.Attr("component")

	name := strings.TrimSpace(method)
	if name == "" || strings.Contains(name, "#") {
		return
	}

	// Without a component the page's own function is called, unless another
	// attribute says what is.
	if strings.TrimSpace(component) == "" && slices.ContainsFunc(otherInvokeTargets, func(a string) bool {
		_, given := tag.Attr(a)

		return given
	}) {
		return
	}

	target := strings.TrimSpace(component)
	isPath := !strings.Contains(target, "#")

	if !isPath {
		target = strings.TrimSpace(strings.Trim(target, "#"))
	}

	text := tag.Text()

	for from := 0; ; {
		i := lex.IndexFold(text[from:], name)
		if i < 0 {
			return
		}

		at := from + i
		if isMethodAttr(strings.TrimRight(text[:at], "\"' \t\r\n")) {
			b.add(useByName, name, target, isPath, start+at)

			return
		}

		from = at + 1
	}
}

// code reads the uses in script, or in a tag's expressions. base is where text
// stands in the file.
func (b *byName) code(text string, base int) {
	if b.m.known == nil && !slices.ContainsFunc(b.m.names, func(n string) bool { return lex.IndexFold(text, n) >= 0 }) {
		return
	}

	sc := parser.NewSourceScanner(text)

	// The last tokens read, the newest last.
	var win [3]parser.Token

	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; {
		next := sc.NextSkipComments()
		prev := win[2]

		switch {
		case t.Kind == parser.TokIdent && prev.Kind != parser.TokDot &&
			(strings.EqualFold(t.Value, "cfinvoke") && (next.Kind == parser.TokLParen || next.Kind == parser.TokIdent) ||
				strings.EqualFold(t.Value, "invoke") && next.Kind == parser.TokIdent):
			b.scriptInvoke(text[t.Offset+len(t.Value):], base+t.Offset+len(t.Value))
		case t.Kind == parser.TokIdent && next.Kind == parser.TokLParen:
			if strings.EqualFold(t.Value, "invoke") && prev.Kind != parser.TokDot {
				win[1] = next
				win[2], t = b.invoke(sc, text, base)

				continue
			}
		case t.Kind == parser.TokIdent && !b.m.namedOnly && b.passed(prev, t, next, text):
			b.value(t, prev, text, base)
		case t.Kind == parser.TokRBracket && next.Kind == parser.TokLParen && win[1].Kind == parser.TokLBracket:
			if name, ok := literal(prev); ok {
				if recv := receiverBefore(text, win[1].Offset); recv != "" {
					b.add(useByName, name, recv, false, base+prev.Offset+1)
				} else if strings.HasSuffix(text[:win[1].Offset], "::") {
					if comp := receiverBefore(text, win[1].Offset-2); comp != "" {
						b.add(useByName, name, comp, true, base+prev.Offset+1)
					}
				}
			}
		}

		win[0], win[1], win[2], t = win[1], win[2], t, next
	}
}

// passed reports whether the word t between prev and next stands as a whole
// value: an argument, what is assigned or returned, or one side of a `? :`.
func (b *byName) passed(prev, t, next parser.Token, text string) bool {
	switch next.Kind {
	case parser.TokRParen, parser.TokComma, parser.TokSemicolon, parser.TokRBracket, parser.TokRBrace, parser.TokEOF:
	case parser.TokColon:
		// `ok ? save : skip`, but not the key of `{ a: 1, save: 2 }`.
		if prev.Kind != parser.TokQuestion {
			return false
		}
	case parser.TokQuestion:
		// `save ?: skip`
		if !strings.HasPrefix(text[next.Offset+1:], ":") {
			return false
		}
	default:
		// The `>` or `/>` that ends a <cfset> or <cfreturn>.
		isTagEnd := next.Kind == parser.TokGT && next.Offset == len(text)-1 ||
			next.Kind == parser.TokSlash && next.Offset+2 == len(text) && text[next.Offset+1] == '>'
		if !isTagEnd && !parser.NewlineEndsStatement(text, t, next) {
			return false
		}
	}

	switch prev.Kind {
	case parser.TokDot, parser.TokLParen, parser.TokComma, parser.TokEquals, parser.TokColon, parser.TokLBracket, parser.TokQuestion:
		return true
	case parser.TokIdent:
		return strings.EqualFold(prev.Value, "return") || strings.EqualFold(prev.Value, "cfreturn")
	default:
		return false
	}
}

// value records the word t as a function passed on. A bare one that the file
// also gives a value is that variable.
func (b *byName) value(t, prev parser.Token, text string, base int) {
	if !b.m.wanted(t.Value) {
		return
	}

	target := ""

	if prev.Kind == parser.TokDot {
		if target = receiverBefore(text, prev.Offset); target == "" {
			return
		}
	} else if _, scope := parser.ScopeForPrefix(t.Value); scope {
		return // `structKeyExists( session, "user" )`, whatever function is named session
	}

	if strings.EqualFold(target, "this") || strings.EqualFold(target, "variables") {
		target = ""
	}

	if target == "" && b.isVariable(t.Value) {
		return
	}

	b.add(useAsValue, t.Value, target, false, base+t.Offset)
}

// dottedStart is where the dotted name that ends s starts, or len(s).
func dottedStart(s string) int {
	from := len(s)
	for from > 0 && (lex.IsIdent(s[from-1]) || s[from-1] == '.') {
		from--
	}

	return from
}

// receiverBefore is the dotted name that ends at end, or "" when what stands
// there is anything else.
func receiverBefore(text string, end int) string {
	from := dottedStart(text[:end])

	name := text[from:end]
	if name == "" || name[0] == '.' || name[0] >= '0' && name[0] <= '9' || from > 0 && (text[from-1] == ')' || text[from-1] == ']' || text[from-1] == '?') {
		return ""
	}

	return name
}

// invoke reads the arguments of an invoke( as far as the method, and returns
// the last two tokens read.
func (b *byName) invoke(sc *parser.Scanner, text string, base int) (prev, t parser.Token) {
	first := sc.NextSkipComments()
	depth := 0

	for prev, t = first, first; ; prev, t = t, sc.NextSkipComments() {
		switch t.Kind {
		case parser.TokEOF:
			return prev, t
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--

			if depth < 0 {
				return prev, t
			}
		case parser.TokComma:
			if depth > 0 {
				continue
			}

			target := strings.TrimSpace(text[first.Offset:t.Offset])

			method := sc.NextSkipComments()
			if name, ok := literal(method); ok && endsArgument(text[method.Offset+len(method.Value):]) {
				path, isPath := literal(first)
				if isPath && len(first.Value) == len(target) {
					target = path
				} else if path, isPath = constructed(target); isPath {
					target = path
				}

				b.add(useByName, name, target, isPath, base+method.Offset+1)
			}

			return t, method
		default:
		}
	}
}

// endsArgument reports whether the argument before after ends there. The name in
// invoke( o, "get" & key ) is computed: it is not the function get.
func endsArgument(after string) bool {
	next := parser.NewScanner(after).NextSkipComments()

	return next.Kind == parser.TokComma || next.Kind == parser.TokRParen
}

// scriptInvoke reads the attributes of a <cfinvoke> written in script, which
// start text: `component="A" method="save";` or `( component = o, method =
// "save" )`.
func (b *byName) scriptInvoke(text string, base int) {
	sc := parser.NewSourceScanner(text)

	var (
		method    parser.Token
		component string
		isPath    = true
		other     bool // calls something that is no component
	)

	t := sc.NextSkipComments()
	paren := t.Kind == parser.TokLParen

	if paren {
		t = sc.NextSkipComments()
	}

	for t.Kind == parser.TokIdent {
		name := t.Value

		if sc.NextSkipComments().Kind != parser.TokEquals {
			break
		}

		first := sc.NextSkipComments()

		var end parser.Token

		if end, t = attributeEnd(sc, first, paren); t.Kind == parser.TokComma {
			t = sc.NextSkipComments()
		}

		switch {
		case slices.Contains(otherInvokeTargets, strings.ToLower(name)):
			other = true
		case strings.EqualFold(name, "method"):
			method = parser.Token{}
			if end.Offset == first.Offset { // not `method = "get" & key`
				method = first
			}
		case strings.EqualFold(name, "component"):
			component, isPath = literal(first)
			if !isPath {
				component = strings.TrimSpace(strings.Trim(text[first.Offset:end.Offset+len(end.Value)], "\"'#"))
				if path, ok := constructed(component); ok {
					component, isPath = path, true
				}
			}
		}
	}

	if name, ok := literal(method); ok && (component != "" || !other) {
		b.add(useByName, name, component, isPath, base+method.Offset+1)
	}
}

// attributeEnd is the last token of the value that starts with first, and the
// one after it: a comma between parentheses, and the next attribute's name
// outside them.
func attributeEnd(sc *parser.Scanner, first parser.Token, paren bool) (last, next parser.Token) {
	last = first
	depth := 0

	for {
		switch last.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--
		default:
		}

		next = sc.NextSkipComments()

		switch {
		case next.Kind == parser.TokEOF, next.Kind == parser.TokSemicolon, depth < 0:
			return last, next
		case depth > 0:
		case next.Kind == parser.TokComma, next.Kind == parser.TokRParen, next.Kind == parser.TokLBrace,
			!paren && next.Kind == parser.TokIdent && last.Kind != parser.TokDot && !strings.EqualFold(last.Value, "new"):
			return last, next
		}

		last = next
	}
}

// constructed is the component text creates, when it is `new a.b.C( … )` and
// no more.
func constructed(text string) (string, bool) {
	sc := parser.NewSourceScanner(text)
	if t := sc.NextSkipComments(); t.Kind != parser.TokIdent || !strings.EqualFold(t.Value, "new") {
		return "", false
	}

	var path strings.Builder

	t := sc.NextSkipComments()
	for ; t.Kind == parser.TokIdent || t.Kind == parser.TokDot; t = sc.NextSkipComments() {
		path.WriteString(t.Value)
	}

	for depth := 0; ; t = sc.NextSkipComments() {
		switch t.Kind {
		case parser.TokLParen:
			depth++
		case parser.TokRParen:
			depth--
		case parser.TokEOF:
			return "", false
		default:
		}

		if depth == 0 {
			return path.String(), t.Kind == parser.TokRParen && path.Len() > 0 && sc.NextSkipComments().Kind == parser.TokEOF
		}
	}
}

// literal is the text of a string token that computes nothing.
func literal(t parser.Token) (string, bool) {
	if t.Kind != parser.TokString || len(t.Value) < 2 || strings.Contains(t.Value, "#") {
		return "", false
	}

	return t.Value[1 : len(t.Value)-1], true
}
