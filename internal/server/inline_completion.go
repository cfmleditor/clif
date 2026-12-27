package server

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// Inline completion: ghost text the editor shows after the cursor and the
// user accepts with Tab. The server has no model to guess with, so it offers
// only what the index shows is right, and nothing where it is not sure:
//
//   - after a call's `(`, the function's required arguments, as tab stops,
//     for a function this file, its extends chain or a resolved receiver
//     declares;
//   - after a `<cfinvoke ... method="x"`, the required arguments of x that
//     the tag does not already pass, as attributes;
//   - after `name = new `, the component a property called `name` is typed
//     as.
//
// A wrong suggestion costs more than none: ghost text sits in the line the
// user is typing. So every shape refuses where it would have to choose.

// clientShowsInlineCompletions reports whether the editor asks for inline
// completions. One that does not would never send the request, and a server
// that advertises it anyway only adds a capability nothing reads.
func clientShowsInlineCompletions(caps protocol.ClientCapabilities) bool {
	return caps.TextDocument != nil && caps.TextDocument.InlineCompletion != nil
}

// inlineCompletionProvider is the capability: on when the editor takes
// inline completions and the feature is on.
func (s *Server) inlineCompletionProvider() protocol.InlineCompletionProvider {
	if !s.inlineCompletion || !s.Features.InlineCompletion {
		return nil
	}

	return &protocol.InlineCompletionOptions{}
}

func (s *Server) handleInlineCompletion(_ context.Context, rawParams []byte) (any, error) {
	if !s.Features.InlineCompletion {
		return nil, nil
	}

	var params protocol.InlineCompletionParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	// The completion list is open: its selected item is what Tab accepts,
	// and ghost text of the server's own would contradict it.
	if params.Context.SelectedCompletionInfo.Text != "" {
		return nil, nil
	}

	docURI := params.TextDocument.URI

	defer s.lockDoc(docURI)()

	content, ok := s.getDocument(docURI)
	if !ok {
		return nil, nil
	}

	line := int(params.Position.Line)
	text := parser.LineTextAt(content, line)

	col := lineByteCol(text, params.Position.Character)
	if col > len(text) {
		return nil, nil
	}

	at := inlineAt{
		docURI:  docURI,
		line:    params.Position.Line,
		content: content,
		prefix:  text[:col],
		suffix:  text[col:],
	}

	snippet := s.inlineArguments(content, &at, params.Position.Character)
	if snippet == "" {
		snippet = s.inlineCfinvoke(&at)
	}

	if snippet == "" {
		snippet = s.inlineNew(&at)
	}

	if snippet == "" {
		return nil, nil
	}

	return []protocol.InlineCompletionItem{{
		InsertText: &protocol.StringValue{Kind: "snippet", Value: snippet},
		Range:      &protocol.Range{Start: params.Position, End: params.Position},
	}}, nil
}

// inlineAt is the cursor's line, split at the cursor.
type inlineAt struct {
	docURI  uri.URI
	line    uint32
	content string
	prefix  string
	suffix  string
}

// inlineArguments is the snippet of a call's required arguments, when the
// cursor sits just after the call's `(` with nothing typed between the
// parentheses.
func (s *Server) inlineArguments(content string, at *inlineAt, char uint32) string {
	open := strings.TrimRight(at.prefix, " \t")
	if !strings.HasSuffix(open, "(") {
		return ""
	}

	spaced := len(open) < len(at.prefix)

	rest := strings.TrimLeft(at.suffix, " \t")
	if rest != "" && rest[0] != ')' {
		return ""
	}

	call := s.parseResultOf(at.docURI).SignatureCallAt(content, int(at.line), char)
	if call.Name == "" || call.ArgumentIndex != 0 || call.ArgumentName != "" {
		return ""
	}

	// The `(` must be this call's: SignatureCallAt answers for the innermost
	// call the cursor is in, which after `foo(bar(` is bar, but after
	// `foo(x, (` is foo.
	before := strings.TrimRight(open[:len(open)-1], " \t")
	if len(before) < len(call.Name) || !strings.EqualFold(before[len(before)-len(call.Name):], call.Name) {
		return ""
	}

	head := before[:len(before)-len(call.Name)]

	// The name must stand alone: in `it("init(` the cursor is in a string,
	// SignatureCallAt answers it(, and "init" ends with "it".
	if head != "" && lex.IsIdent(head[len(head)-1]) {
		return ""
	}

	// A declaration's parameter list, or a constructor's: neither takes the
	// function's arguments here.
	switch strings.ToLower(lastWord(head)) {
	case "function", "new":
		return ""
	}

	names := s.requiredArguments(&call, at)
	if len(names) == 0 {
		return ""
	}

	var b strings.Builder

	for i, name := range names {
		if i > 0 {
			b.WriteString(", ")
		}

		b.WriteString("${" + strconv.Itoa(i+1) + ":" + escapeSnippet(name) + "}")
	}

	switch {
	case rest == "" && spaced:
		b.WriteString(" )")
	case rest == "":
		b.WriteString(")")
	case spaced && !strings.HasPrefix(at.suffix, " ") && !strings.HasPrefix(at.suffix, "\t"):
		// `foo( |)`: the spaced style closes with a space too.
		b.WriteString(" ")
	}

	return b.String()
}

// requiredArguments names a call's required arguments in order, when the
// call can be told apart from every other function of its name and its
// required arguments come first, so that positions alone pass them.
func (s *Server) requiredArguments(call *parser.SignatureCall, at *inlineAt) []string {
	type arg struct {
		name     string
		required bool
	}

	var args []arg

	switch call.Qualifier {
	case "":
		if e, ok := docs.LookupFunction(call.Name); ok {
			for i := range e.Params {
				args = append(args, arg{e.Params[i].Name, e.Params[i].Required})
			}

			break
		}

		// A bare call is to this file's function or, in a component, one its
		// extends chain declares. A function some other file declares is no
		// answer even when it is the only one: a mailer's bare deliver() is
		// the framework's, not a CLI service's deliver(opts) that happens to
		// be the one of that name indexed.
		def := s.index.FunctionInFile(at.docURI, call.Name)
		if def == nil && isComponentThis("this", at.docURI) {
			def = s.resolveUserFunc("this", call.Name, at.docURI, at.line)
		}

		if def == nil || overloaded(def) {
			return nil
		}

		for i := range def.Arguments {
			args = append(args, arg{def.Arguments[i].Name, needsPassing(&def.Arguments[i])})
		}
	default:
		def := s.calledFunc(at.docURI, at.content, call.NameStart)
		if def == nil {
			def = s.resolveUserFunc(call.Qualifier, call.Name, at.docURI, at.line)
		}

		if def == nil || overloaded(def) {
			return nil
		}

		for i := range def.Arguments {
			args = append(args, arg{def.Arguments[i].Name, needsPassing(&def.Arguments[i])})
		}
	}

	last := -1

	for i := range args {
		if args[i].required {
			last = i
		}
	}

	names := make([]string, 0, last+1)

	for i := range last + 1 {
		// An optional argument ahead of a required one: positions cannot
		// pass the one without the other.
		if !args[i].required || args[i].name == "" {
			return nil
		}

		names = append(names, args[i].name)
	}

	return names
}

// inlineCfinvoke is the snippet of the required arguments a cfinvoke does
// not pass, when the cursor sits just after its method attribute's value.
func (s *Server) inlineCfinvoke(at *inlineAt) string {
	start := lastIndexFold(at.prefix, "<cfinvoke")
	if start < 0 || strings.ContainsRune(at.prefix[start:], '>') {
		return ""
	}

	method := methodBeforeCursor(at.prefix[start+len("<cfinvoke"):])
	if method == "" {
		return ""
	}

	tag := at.prefix[start:] + at.suffix
	if end := strings.IndexByte(at.suffix, '>'); end >= 0 {
		tag = at.prefix[start:] + at.suffix[:end]
	}

	passed := parser.TagAttributes(tag[len("<cfinvoke"):])

	// Every argument may arrive in the collection.
	if _, ok := passed["argumentcollection"]; ok || !strings.EqualFold(passed["method"], method) {
		return ""
	}

	component := passed["component"]

	var def *parser.FunctionDef

	switch {
	case len(component) > 2 && strings.HasPrefix(component, "#") && strings.HasSuffix(component, "#") &&
		!strings.Contains(component[1:len(component)-1], "#"):
		def = s.resolveUserFunc(component[1:len(component)-1], method, at.docURI, at.line)
	case component != "" && !parser.IsRuntimePath(component):
		def = s.getResolver().ResolveFunc(component, method, filepath.Dir(fileuri.Path(at.docURI)))
	}

	if def == nil || !s.passedByChildTags(at, start, passed) {
		return ""
	}

	var b strings.Builder

	stop := 0

	for i := range def.Arguments {
		a := &def.Arguments[i]
		if _, given := passed[strings.ToLower(a.Name)]; !needsPassing(a) || a.Name == "" || given {
			continue
		}

		stop++

		if stop > 1 || !strings.HasSuffix(at.prefix, " ") {
			b.WriteByte(' ')
		}

		b.WriteString(escapeSnippet(a.Name) + `="${` + strconv.Itoa(stop) + `}"`)
	}

	return b.String()
}

// passedByChildTags adds to passed the arguments the <cfinvokeargument> tags
// inside the cfinvoke at tagStart of the cursor's line pass. It is false for a
// tag in a comment, which calls nothing.
func (s *Server) passedByChildTags(at *inlineAt, tagStart int, passed map[string]string) bool {
	line := parser.PositionToOffset(at.content, int(at.line), 0)
	text := parser.BlankCFMLComments(at.content)

	if text[line+tagStart] != '<' {
		return false
	}

	body := text[line+len(at.prefix):]

	end := lex.IndexFold(body, "</cfinvoke>")
	if end < 0 {
		return true
	}

	const child = "<cfinvokeargument"

	for body = body[:end]; ; {
		next := lex.IndexFold(body, "<cfinvoke")
		// Another cfinvoke before the closing tag: that one's, not this one's.
		if next < 0 || !lex.HasPrefixFold(body[next:], child) {
			return true
		}

		body = body[next+len(child):]
		if name := parser.TagAttributes(body[:max(0, strings.IndexByte(body, '>'))])["name"]; name != "" {
			passed[strings.ToLower(name)] = ""
		}
	}
}

// methodBeforeCursor is the method a tag's attributes end with, as
// `method="name"` with the cursor after its closing quote, or "".
func methodBeforeCursor(attrs string) string {
	text := strings.TrimRight(attrs, " \t")
	if text == "" || text[len(text)-1] != '"' && text[len(text)-1] != '\'' {
		return ""
	}

	open := strings.LastIndexByte(text[:len(text)-1], text[len(text)-1])
	if open < 0 {
		return ""
	}

	name := text[open+1 : len(text)-1]
	if !lex.IsWordIdent(name) {
		return ""
	}

	before := strings.TrimRight(text[:open], " \t")
	if !strings.HasSuffix(before, "=") {
		return ""
	}

	before = strings.TrimRight(before[:len(before)-1], " \t")
	if !strings.EqualFold(lastWord(before), "method") {
		return ""
	}

	return name
}

// newTarget is the variable a line assigns a `new` to, with the cursor
// after `new` and its space: `x = new `, `var x = new `, `<cfset a.x = new `.
// "" for any other line.
func newTarget(prefix string) string {
	text := strings.TrimRight(prefix, " \t")
	if len(text) == len(prefix) || !strings.EqualFold(lastWord(text), "new") {
		return ""
	}

	text = strings.TrimRight(text[:len(text)-len("new")], " \t")
	if !strings.HasSuffix(text, "=") {
		return ""
	}

	text = strings.TrimRight(text[:len(text)-1], " \t")

	i := len(text)
	for i > 0 && (lex.IsIdent(text[i-1]) || text[i-1] == '.') {
		i--
	}

	target := text[i:]
	if target == "" || target[0] == '.' || target[0] >= '0' && target[0] <= '9' {
		return ""
	}

	switch strings.ToLower(strings.Join(strings.Fields(text[:i]), " ")) {
	case "", "var", "<cfset", "<cfset var":
		return target
	default:
		return ""
	}
}

// inlineNew is the component a `name = new ` names: the type of a property
// called name, as the property spells it, when it resolves from this file.
//
// A component found by name alone (`auth = new ` and the one Auth.cfc) was
// tried and dropped: over seven framework and CMS codebases a third of what
// it offered was a different component from the one the code constructs,
// `auth` holding an Authenticator and `factory` an ioc container. The name of
// a variable says what it is for, not what it holds.
func (s *Server) inlineNew(at *inlineAt) string {
	name := newTarget(at.prefix)
	if name == "" {
		return ""
	}

	switch strings.TrimSpace(at.suffix) {
	case "", ";", ">", "/>":
	default:
		return ""
	}

	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		name = name[dot+1:]
	}

	if name == "" {
		return ""
	}

	baseDir := filepath.Dir(fileuri.Path(at.docURI))
	resolver := s.getResolver()

	if pr := s.parseResultOf(at.docURI); pr != nil {
		for _, p := range pr.PropertySymbols() {
			if strings.EqualFold(p.Name, name) && p.Type != "" && !strings.ContainsAny(p.Type, "#\"' ") &&
				resolver.ComponentPath(p.Type, baseDir) != "" {
				return escapeSnippet(p.Type) + "()"
			}
		}
	}

	return ""
}

// overloaded reports whether def is a Java method, through the bundled stub
// of its class. Java overloads a method by its arguments, and a stub keeps one
// signature of each: MessageDigest's is digest(input), and md.digest() is the
// overload most code calls.
func overloaded(def *parser.FunctionDef) bool {
	return frameworkapi.IsJavaStubURI(string(def.URI))
}

// needsPassing reports whether a caller must pass a: it is required and has
// no default. CFML takes `required` with a default as the default, and code
// relies on it (Masa CMS declares nearly a thousand such arguments, and
// calls them without), so such an argument is not one to fill in.
func needsPassing(a *parser.Argument) bool {
	return a.Required && a.Default == nil
}

// lastWord is the identifier text ends with, after trailing whitespace.
func lastWord(text string) string {
	text = strings.TrimRight(text, " \t")

	i := len(text)
	for i > 0 && lex.IsIdent(text[i-1]) {
		i--
	}

	return text[i:]
}
