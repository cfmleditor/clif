package server

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// Inline completion: ghost text the editor shows after the cursor and the
// user accepts with Tab. The server has no model to guess with, so it offers
// only what the index shows is right, and nothing where it is not sure:
//
//   - after a call's `(`, the function's required arguments, as tab stops;
//   - after a `<cfinvoke ... method="x"`, the required arguments of x that
//     the tag does not already pass, as attributes;
//   - after `name = new `, the component `name` declares as a property's
//     type, or the one component in the workspace called `name`.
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
		docURI: docURI,
		line:   params.Position.Line,
		prefix: text[:col],
		suffix: text[col:],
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
	docURI uri.URI
	line   uint32
	prefix string
	suffix string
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

		// An unqualified name declared in several files, none of them this
		// one, could be any of them.
		def, inFile, total := s.index.LookupPreferred(call.Name, at.docURI)
		if def == nil || !inFile && total != 1 {
			return nil
		}

		for i := range def.Arguments {
			args = append(args, arg{def.Arguments[i].Name, def.Arguments[i].Required})
		}
	default:
		def := s.resolveUserFunc(call.Qualifier, call.Name, at.docURI, at.line)
		if def == nil {
			return nil
		}

		for i := range def.Arguments {
			args = append(args, arg{def.Arguments[i].Name, def.Arguments[i].Required})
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
	case component != "" && !strings.Contains(component, "#"):
		def = s.getResolver().ResolveFunc(component, method, filepath.Dir(fileuri.Path(at.docURI)))
	}

	if def == nil {
		return ""
	}

	var b strings.Builder

	stop := 0

	for i := range def.Arguments {
		a := &def.Arguments[i]
		if _, given := passed[strings.ToLower(a.Name)]; !a.Required || a.Name == "" || given {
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

// inlineNew is the component a `name = new ` most likely names: the type of
// a property called name, or else the one component in the workspace whose
// file is called name. Either must resolve from this file as written.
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

	var found string

	for _, u := range s.index.ComponentFiles() {
		file := fileuri.Path(u)

		base := filepath.Base(file)
		if !strings.EqualFold(strings.TrimSuffix(base, filepath.Ext(base)), name) {
			continue
		}

		if found != "" {
			return ""
		}

		found = file
	}

	if found == "" {
		return ""
	}

	dotPath, ok := s.fileToPackageIn(found)
	if !ok || !samePath(resolver.ComponentPath(dotPath, baseDir), found) {
		return ""
	}

	return escapeSnippet(dotPath) + "()"
}

// samePath reports whether a and b name one file, as the case-insensitive
// resolver would.
func samePath(a, b string) bool {
	return a != "" && strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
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
