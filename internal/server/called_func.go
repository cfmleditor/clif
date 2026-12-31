package server

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/uri"
)

// calledParse is a document parsed for its calls, kept for the next question
// about one: an editor asks for the hover, the definition and the signature of
// a call in turn, and for a hover at each place the mouse rests.
type calledParse struct {
	docURI     uri.URI
	content    string
	generation uint64
	resolver   *resolve.Resolver // what typed it, where a change of it matters
	pr         *parser.ParseResult
	found      bool // the call asked about, by callIn's parse of the whole file
}

// calledFunc is the function the call whose name starts at byte at of content
// reaches, as the unresolved report, the code map and find-references follow it
// (ResolveCallTarget), or nil when at holds no call or the call is not followed
// to a declaration. The features that point at a call ask here first. Each had
// a lookup of its own, by the text before the name, which answered for the
// wrong component on `a.getRole().getRole()` and not at all on much the report
// resolves.
//
// The caller holds the document's lock (lockDoc): the parse is kept, and
// resolving a call memoises into it.
func (s *Server) calledFunc(docURI uri.URI, content string, at int) *parser.FunctionDef {
	return s.callsOf(docURI, content).funcAt(at)
}

// docCalls answers what the calls in one document reach, keeping the calls of
// each function it was asked about: parameter hints ask about a screenful.
type docCalls struct {
	s       *Server
	docURI  uri.URI
	file    string
	content string
	lines   parser.LineTable
	scopes  map[int]*scopeCalls // by the line a function starts on; -1 outside
}

// scopeCalls is one function's calls, by where the method's name starts.
type scopeCalls struct {
	pr    *parser.ParseResult
	calls map[int]*parser.CallSite
}

func newScopeCalls(pr *parser.ParseResult, calls []parser.CallSite) *scopeCalls {
	found := &scopeCalls{pr: pr, calls: make(map[int]*parser.CallSite, len(calls))}

	for i := range calls {
		if calls[i].HasSpan {
			found.calls[int(calls[i].StartByte)] = &calls[i]
		}
	}

	return found
}

func (s *Server) callsOf(docURI uri.URI, content string) *docCalls {
	return &docCalls{
		s: s, docURI: docURI, file: cfpath.FromURI(string(docURI)), content: content,
		scopes: map[int]*scopeCalls{},
	}
}

func (d *docCalls) lineTable() parser.LineTable {
	if d.lines == nil {
		if live := d.s.parseResultOf(d.docURI); live != nil && live.Content == d.content {
			d.lines = live.LineTable()
		} else {
			d.lines = parser.NewLineTable(d.content)
		}
	}

	return d.lines
}

// around is the calls of the function around byte at, or those outside any.
func (d *docCalls) around(at int) *scopeCalls {
	line := d.lineTable().LineOf(at)
	start := -1

	live := d.s.parseResultOf(d.docURI)
	if live != nil && live.Content == d.content {
		start = live.FuncScopeAt(line).Start
	}

	if found := d.scopes[start]; found != nil {
		return found
	}

	pr, calls := d.s.callsAround(d.docURI, d.file, d.content, line)
	found := newScopeCalls(pr, calls)

	// Without the live parse there is no telling which function was meant by
	// the next question.
	if start >= 0 || live != nil && live.Content == d.content {
		d.scopes[start] = found
	}

	return found
}

// callAt is the call whose name starts at byte at of content, and the parse it
// is from; nil where the parse found none.
func (s *Server) callAt(docURI uri.URI, content string, at int) (*parser.CallSite, *parser.ParseResult) {
	found := s.callsOf(docURI, content).around(at)

	return found.calls[at], found.pr
}

// outside is the calls outside any function when byte at is in a function's
// parameters: a default's calls are not the function's own. None otherwise.
func (d *docCalls) outside(at int) *scopeCalls {
	spans := d.s.functionSpansOfDoc(d.docURI, d.content)
	for i := range spans {
		if spans[i].Params <= at && at < spans[i].ParamsEnd {
			pr := d.s.callsParse(d.docURI, d.file, d.content)

			return newScopeCalls(pr, pr.Calls)
		}
	}

	return &scopeCalls{}
}

// callee is what a call reaches: a function declared in the project, or a
// method of a built-in value, `rows.append( 1 )` where rows is an array.
type callee struct {
	def   *parser.FunctionDef
	value string // the value's native component
	name  string // the method's name, on a value
}

func (c callee) known() bool { return c.def != nil || c.value != "" }

// member is the built-in function a method of a CFML value is, or nil when the
// docs have none: a method of the Java object underneath, or a Java object's.
func (c callee) member() *docs.Entry {
	if c.value == "" {
		return nil
	}

	return docs.ValueMember(c.value, c.name)
}

// calleeOf is what call reaches, by the resolution the report gives it. With
// values, a call the report tells by its name alone is resolved once more for
// the value it is made on.
func (s *Server) calleeOf(call *parser.CallSite, pr *parser.ParseResult, dir string, values bool) callee {
	target, reason := s.getResolver().ResolveCallTarget(call, pr, dir)
	if reason == "" {
		if target.Kind == resolve.TargetBuiltin && strings.HasPrefix(target.Component, "$builtin.") {
			return callee{value: target.Component, name: call.FuncName}
		}

		if def := s.targetDeclaration(target, dir); def != nil {
			return callee{def: def}
		}
	}

	// A method told by its name alone, which the value may have:
	// `name.reFindNoCase( … )` on an argument declared a string. Not one the
	// code itself puts there, `opts.append = save`.
	if !values || pr.AssignsMember(call.Variable, call.FuncName, call.Line) {
		return callee{}
	}

	receiver := *call
	receiver.FuncName = resolve.AnyMethod

	value := s.getResolver().ReceiverOf(&receiver, pr, dir).Value
	if value == "" && len(call.Chain) == 0 && isScopeStruct(call.Variable) &&
		(!strings.EqualFold(call.Variable, "variables") || !pr.HasScopedAssignment(parser.ScopeVariables, call.FuncName)) {
		value = nativetype.Type("struct")
	}

	if value == "" || docs.ValueMember(value, call.FuncName) == nil {
		return callee{}
	}

	return callee{value: value, name: call.FuncName}
}

// isScopeStruct reports whether name is a scope that is a struct, whose
// methods `server.keyExists( "lucee" )` calls.
func isScopeStruct(name string) bool {
	switch strings.ToLower(name) {
	case "variables", "local", "arguments", "server", "application", "session", "request", "form", "url", "cgi", "cookie", "client":
		return true
	default:
		return false
	}
}

// funcAt is calledFunc for this document.
func (d *docCalls) funcAt(at int) *parser.FunctionDef { return d.calleeAt(at, false).def }

// calleeAt is what the call whose name starts at byte at reaches (calleeOf).
func (d *docCalls) calleeAt(at int, values bool) callee {
	content := d.content

	// Callers pass -1 where the text around the cursor is no call.
	if d.file == "" || at < 0 {
		return callee{}
	}

	end := at
	for end < len(content) && lex.IsIdent(content[end]) {
		end++
	}

	if end == at || !strings.HasPrefix(strings.TrimLeft(content[end:], " \t\r\n"), "(") {
		return callee{}
	}

	found := d.around(at)

	call := found.calls[at]
	if call == nil {
		found = d.outside(at)
		call = found.calls[at]
	}

	if call == nil {
		return callee{}
	}

	// `var widget.render()` is recorded as a bare render: what is written
	// before the dot says otherwise.
	if call.Variable == "" && call.Component == "" && len(call.Chain) == 0 && at > 0 && content[at-1] == '.' {
		if q := qualifierBeforeOffset(content, at); !strings.EqualFold(q, "super") && !isVariableScope(q) {
			return callee{}
		}
	}

	dir := filepath.Dir(d.file)

	reached := d.s.calleeOf(call, found.pr, dir, values)
	if !reached.known() && d.onCallbackParameter(call.Variable, at) {
		reached = d.s.calleeOf(call, d.s.callsParse(d.docURI, d.file, content), dir, values)
	}

	return reached
}

// onCallbackParameter reports whether variable, or what it begins with, may be
// a parameter of a callback written in the function around byte at:
// `items.each( function( item ){ item.save(); } )`. What such a parameter holds
// is read from the call the callback is passed to, and the document's own parse,
// which records no calls, does not know it.
func (d *docCalls) onCallbackParameter(variable string, at int) bool {
	name := strings.ToLower(variable)
	name = strings.TrimPrefix(name, "arguments.")
	name, _, _ = strings.Cut(name, ".")

	if name == "" || !lex.IsWordIdent(name) {
		return false
	}

	pr := d.s.parseResultOf(d.docURI)
	if pr == nil || pr.Content != d.content {
		return false
	}

	lines := d.lineTable()

	scope := pr.FuncScopeAt(lines.LineOf(at))
	if scope.Start < 0 {
		return false
	}

	from, to := lines.Span(scope.Start, scope.End, len(d.content))

	return namesCallbackParameter(d.content[from:min(to, at)], name)
}

// namesCallbackParameter reports whether name, in lower case, stands in the
// parameters of an anonymous function in text: `function( name )`,
// `( name ) =>` or `name =>`.
func namesCallbackParameter(text, name string) bool {
	for from := 0; ; {
		i := lex.IndexFold(text[from:], name)
		if i < 0 {
			return false
		}

		start, end := from+i, from+i+len(name)
		from = end

		if start > 0 && lex.IsIdent(text[start-1]) || end < len(text) && lex.IsIdent(text[end]) {
			continue
		}

		// The parameters end at the first parenthesis after the name.
		rest := text[end:]
		if closing := strings.IndexAny(rest, "()"); closing >= 0 && rest[closing] == ')' && !strings.HasPrefix(strings.TrimLeft(rest, " \t\r\n"), "=>") {
			rest = rest[closing+1:]
		}

		if strings.HasPrefix(strings.TrimLeft(rest, " \t\r\n"), "=>") {
			return true
		}

		open := strings.LastIndexAny(text[:start], "()")
		if open < 0 || text[open] != '(' {
			continue
		}

		before := strings.TrimRight(text[:open], " \t\r\n")
		if n := len(before) - len("function"); n >= 0 && strings.EqualFold(before[n:], "function") && (n == 0 || !lex.IsIdent(before[n-1])) {
			return true
		}
	}
}

// receiverBefore is what the expression before the dot at byte dot holds: a variable (`variables.svc.`), or what a call returns
// (`a.getRole( x ).`). It asks about a call to a method no component has, so
// the answer is the one the call about to be written will get.
func (d *docCalls) receiverBefore(dot int) resolve.Receiver {
	found := d.receiverAt(dot)
	if !found.Known() {
		found = d.receiverWhenFinished(dot)
	}

	return found
}

// inComment reports whether byte at of the text is in a comment.
func (d *docCalls) inComment(at int) bool {
	pr := d.s.parseResultOf(d.docURI)
	line, _ := parser.PositionAt(d.content, at)

	return pr != nil && pr.InComment(d.content, line, at-strings.LastIndexByte(d.content[:at], '\n')-1)
}

// receiverAt is receiverBefore from the calls of the text as it is.
func (d *docCalls) receiverAt(dot int) resolve.Receiver {
	end := len(strings.TrimRight(d.content[:dot], " \t\r\n"))
	if d.file == "" || end == 0 {
		return resolve.Receiver{}
	}

	line := d.lineTable().LineOf(dot)

	// The word that ends a comment is not what the chain goes on from.
	if last := d.lineTable().LineOf(end - 1); last < line && d.inComment(end-1) {
		return resolve.Receiver{}
	}

	found := d.around(end - 1)

	call := parser.CallSite{
		FuncName: resolve.AnyMethod, Resolved: true, HasSpan: true,
		Line: conv.Uint32(line), Caller: found.pr.FuncScopeAt(line).Name,
	}

	if d.content[end-1] == ')' {
		last := found.endingAt(end)
		if last == nil {
			found = d.outside(end - 1)
			last = found.endingAt(end)
		}

		if last == nil {
			return resolve.Receiver{Files: d.constructedBefore(line, dot)}
		}

		call.Variable, call.Component, call.This = last.Variable, last.Component, last.This
		call.Line, call.Caller, call.Text = last.Line, last.Caller, last.Text
		call.Chain = append(slices.Clone(last.Chain), parser.CallHop(d.content[last.StartByte:last.EndByte]))
	} else {
		start := end
		for start > 0 && (lex.IsIdent(d.content[start-1]) || d.content[start-1] == '.') {
			start--
		}

		call.Variable = strings.TrimPrefix(d.content[start:end], "...") // `{ ...svc.`
		if call.Variable == "" || call.Variable[0] == '.' {
			return resolve.Receiver{}
		}
	}

	call.StartByte, call.EndByte = conv.Uint32(dot+1), conv.Uint32(dot+1)

	receiver := d.s.getResolver().ReceiverOf(&call, found.pr, filepath.Dir(d.file))
	if !receiver.Known() && d.onCallbackParameter(call.Variable, dot) {
		receiver = d.s.getResolver().ReceiverOf(&call, d.s.callsParse(d.docURI, d.file, d.content), filepath.Dir(d.file))
	}

	return receiver
}

// constructedBefore is the file of the component made by the `new X()` or
// createObject( "component", "X" ) that ends before byte dot.
func (d *docCalls) constructedBefore(line, dot int) []string {
	start, _ := d.lineTable().Start(line)

	comp, ok := strings.CutPrefix(parser.QualifierBeforeWord(d.content, line, dot+1-start), "~")
	if !ok || comp == "" || comp[0] == '?' {
		return nil
	}

	file := d.s.getResolver().ComponentPath(comp, filepath.Dir(d.file))
	if file == "" {
		return nil
	}

	return []string{file}
}

// endingAt is the call that ends at byte end; of two, the later is the last of
// a chain.
func (c *scopeCalls) endingAt(end int) *parser.CallSite {
	var last *parser.CallSite

	for _, call := range c.calls {
		if int(call.EndByte) == end && (last == nil || call.StartByte > last.StartByte) {
			last = call
		}
	}

	return last
}

// returnedFile is the file of the component def returns, or "" when that is
// not one component.
func (s *Server) returnedFile(def *parser.FunctionDef) string {
	r := s.getResolver()

	comp := r.ReturnComponentOf(def)
	if comp == "" || strings.HasPrefix(comp, "$") || strings.Contains(comp, "|") {
		return ""
	}

	return r.ComponentPath(comp, filepath.Dir(cfpath.FromURI(string(def.URI))))
}

// callsAround is the calls of the function around a line, or, outside any,
// those of the file outside its functions, with the parse they are typed by.
//
// In a function they come from the document's own parse, which every edit keeps
// up to date and which reads that one body: signature help asks at each
// keystroke. It records no calls outside functions, so those take a parse of
// their own, kept until the text or the index changes.
func (s *Server) callsAround(docURI uri.URI, file, content string, line int) (*parser.ParseResult, []parser.CallSite) {
	if pr := s.parseResultOf(docURI); pr != nil && pr.Content == content {
		if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
			calls := pr.FuncCalls(scope.Start, scope.End)

			return pr, calls
		}
	}

	pr := s.callsParse(docURI, file, content)
	if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
		calls := pr.FuncCalls(scope.Start, scope.End)

		return pr, calls
	}

	return pr, pr.Calls
}

// callsParse parses content for its calls, or answers with the last such parse
// while neither the text nor anything indexed has changed.
func (s *Server) callsParse(docURI uri.URI, file, content string) *parser.ParseResult {
	generation := s.index.Generation()
	resolver := s.getResolver()

	s.mu.RLock()
	last := s.lastCalled
	s.mu.RUnlock()

	if last.pr != nil && last.docURI == docURI && last.generation == generation && last.resolver == resolver && last.content == content {
		return last.pr
	}

	s.ensureBeansLoaded()

	text := content
	if cfpath.IsBinary(text) {
		text = ""
	}

	pr := resolver.ParseFile(file, text, resolve.ParseSpec{Calls: true})

	s.mu.Lock()
	s.lastCalled = calledParse{docURI: docURI, content: content, generation: generation, resolver: resolver, pr: pr}
	s.mu.Unlock()

	return pr
}

// targetFunc is the declaration call resolves to, or nil.
func (s *Server) targetFunc(call *parser.CallSite, pr *parser.ParseResult, dir string) *parser.FunctionDef {
	target, reason := s.getResolver().ResolveCallTarget(call, pr, dir)
	if reason != "" {
		return nil
	}

	return s.targetDeclaration(target, dir)
}

// targetDeclaration is the declaration target names, or nil when it names none.
func (s *Server) targetDeclaration(target resolve.CallTarget, dir string) *parser.FunctionDef {
	if !target.Kind.Definite() || target.URI == "" {
		return nil
	}

	if def := s.index.FunctionInFile(target.URI, target.FuncName); def != nil {
		return def
	}

	// A bundled framework's API, or a file outside what is indexed.
	path := cfpath.FromURI(string(target.URI))

	def := s.getResolver().ResolveFunc(path, target.FuncName, dir)
	if def != nil && def.URI != target.URI {
		return nil
	}

	return def
}

// calledFuncAt is calledFunc for the word at a line and byte column.
func (s *Server) calledFuncAt(docURI uri.URI, content string, line, char int) *parser.FunctionDef {
	return s.calledFunc(docURI, content, wordStart(content, line, char))
}

// calledAt is what the call to the word at a line and byte column reaches.
func (s *Server) calledAt(docURI uri.URI, content string, line, char int) callee {
	return s.callsOf(docURI, content).calleeAt(wordStart(content, line, char), true)
}

// calledByName is the function that the string at a line and byte column names
// for something to call: the method of a <cfinvoke>, `invoke( o, "save" )` or
// `o[ "save" ]()`. nil where it names none.
func (s *Server) calledByName(docURI uri.URI, content string, line, char int) *parser.FunctionDef {
	at := wordStart(content, line, char)
	if at < 1 || content[at-1] != '"' && content[at-1] != '\'' {
		return nil
	}

	file := cfpath.FromURI(string(docURI))
	pr := s.callsParse(docURI, file, content)

	call := refs.CallByName(file, pr, parser.WordAtPosition(content, line, char), at)
	if call == nil {
		return nil
	}

	return s.calleeOf(call, pr, filepath.Dir(file), false).def
}

// wordStart is the byte the word at a line and byte column starts at, or -1
// past the end of content.
func wordStart(content string, line, char int) int {
	at := parser.PositionToOffset(content, line, 0) + char
	if at > len(content) {
		return -1
	}

	for at > 0 && lex.IsIdent(content[at-1]) {
		at--
	}

	return at
}
