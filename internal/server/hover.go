package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func (s *Server) handleHover(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.HoverParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	defer s.lockDoc(params.TextDocument.URI)()

	content, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	line := int(params.Position.Line)
	char := byteCol(content, line, params.Position.Character)

	if h := s.frameworkSettingHover(cfpath.FromURI(string(params.TextDocument.URI)), content, line, char); h != nil {
		return h, nil
	}

	word := parser.WordAtPosition(content, line, char)
	if word == "" {
		return nil, nil
	}

	// The name of an attribute, whatever function or tag has it too.
	if h := tagAttributeHover(content, line, char); h != nil {
		return h, nil
	}

	docURI := params.TextDocument.URI

	if def := s.calledByName(docURI, content, line, char); def != nil {
		return userFuncHover(def), nil
	}

	// `new Log()` names a component, not the built-in log().
	if h, ok := s.componentHover(content, line, char, docURI); ok {
		return h, nil
	}

	// A call that is followed to its declaration, before a built-in of its name.

	call, place := isCallAt(content, line, char), codePlace
	if call {
		place = s.callPlaceAt(docURI, content, line, char)
	}

	if place == textPlace {
		return nil, nil
	}

	called := s.calledAt(docURI, content, line, char)
	if called.def != nil {
		return userFuncHover(called.def), nil
	}

	// `rows.append( 1 )` on an array, not some component's append.
	if called.known() {
		return builtinFuncHover(called.member()), nil
	}

	// A variable that holds a function, not one of its name elsewhere.
	if held, ok := s.calledVariable(content, line, char, docURI); ok {
		return declarationHover(content, held.Start, ""), nil
	}

	// Builtin tag
	if e, ok := docs.LookupTag(word); ok {
		return tagHover(e), nil
	}

	// A tag written in script, or one of its attributes.
	if !call {
		if h := scriptTagHover(content, line, char); h != nil {
			return h, nil
		}
	}

	// User-defined function via qualifier (e.g. service.getMethod)
	qualifier := parser.QualifierBeforeWord(content, line, char)
	if qualifier != "" {
		if def := s.resolveUserFunc(qualifier, word, docURI, conv.Uint32(line)); def != nil {
			return userFuncHover(def), nil
		}

		// `arguments.title`, `variables.log`.
		if !call {
			return s.nameHover(content, line, char, word, docURI), nil
		}

		if place != codePlace || !s.GlobalFunctionResolution || isComponentThis(qualifier, docURI) {
			return nil, nil
		}
	}

	// A word that is not called is a variable, a key, or a word of a comment, a
	// string or the page's text, whatever function elsewhere has its name. This
	// file's own functions are named without a call: `arrayMap( rows, save )`,
	// `method="save"`.
	if !call {
		return s.nameHover(content, line, char, word, docURI), nil
	}

	if place != codePlace {
		return nil, nil
	}

	// Builtin function
	if e, ok := docs.LookupFunction(word); ok {
		return builtinFuncHover(e), nil
	}

	if def := s.functionByName(word, qualifier != "", docURI); def != nil {
		return userFuncHover(def), nil
	}

	return nil, nil
}

// functionByName is the function a call names where nothing says which one is
// called: this file's own, or, with global resolution on, the only one of its
// name in the workspace. A call on a receiver is not one of this file's own
// functions, unless no other file has one of its name. Of several, any answer
// would be a guess.
func (s *Server) functionByName(name string, onReceiver bool, docURI uri.URI) *parser.FunctionDef {
	def, inFile, total := s.index.LookupPreferred(name, docURI)

	if inFile && !onReceiver || total == 1 && s.GlobalFunctionResolution {
		return def
	}

	return nil
}

// builtinFuncHover documents a built-in function, or nothing for none.
func builtinFuncHover(e *docs.Entry) any {
	if e == nil {
		return nil
	}

	previews := e.FunctionPreviews()

	return &protocol.Hover{
		Contents: &protocol.MarkupContent{
			Kind:  protocol.MarkupKindMarkdown,
			Value: "```cfs\n" + strings.Join(previews, "\n```\n\n```cfs\n") + "\n```\n\n" + e.Doc(),
		},
	}
}

func userFuncHover(def *parser.FunctionDef) *protocol.Hover {
	value := def.FormatHover()
	if d := stubDoc(def); d != nil {
		value += "\n\n" + d.Markdown()
	}

	return &protocol.Hover{
		Contents: &protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: value},
	}
}

func (s *Server) resolveUserFunc(qualifier, funcName string, docURI uri.URI, line uint32) *parser.FunctionDef {
	key := fmt.Sprintf("%s:%d:%s.%s:%d", docURI, line, qualifier, funcName, s.index.Generation())

	s.mu.RLock()

	if s.lastResolveKey == key {
		def := s.lastResolveDef
		s.mu.RUnlock()

		return def
	}

	s.mu.RUnlock()

	def := s.doResolveUserFunc(qualifier, funcName, docURI, line)

	s.mu.Lock()
	s.lastResolveKey = key
	s.lastResolveDef = def
	s.mu.Unlock()

	return def
}

func isComponentThis(qualifier string, docURI uri.URI) bool {
	return strings.EqualFold(qualifier, "this") && strings.EqualFold(filepath.Ext(fileuri.Path(docURI)), ".cfc")
}

func (s *Server) doResolveUserFunc(qualifier, funcName string, docURI uri.URI, line uint32) *parser.FunctionDef {
	var comp string

	switch {
	case isComponentThis(qualifier, docURI):
		if def := s.index.FunctionInFile(docURI, funcName); def != nil {
			return def
		}

		comp = cfpath.FromURI(string(docURI))
	case strings.EqualFold(qualifier, "super"):
		// Resolve from parent component
		s.mu.RLock()
		pr := s.parseResults[docURI]
		s.mu.RUnlock()

		if pr == nil || pr.Extends == "" {
			return nil
		}

		comp = pr.Extends
	case strings.HasPrefix(qualifier, "~?"):
		comp = s.cfResolverSet().Resolve(qualifier[2:])
	case strings.HasPrefix(qualifier, "~"):
		comp = qualifier[1:]
	default:
		ref := s.refAt(docURI, qualifier, line)

		if ref == nil {
			if name, _, _ := parser.MemberReceiverName(qualifier); name != "" && name != qualifier {
				ref = s.refAt(docURI, name, line)
			}
		}

		switch {
		case ref != nil:
			comp = ref.Component
		case s.componentOfAt(docURI, qualifier, line) != "":
			comp = s.componentOfAt(docURI, qualifier, line)
		default:
			comp = s.cfResolverSet().Resolve(qualifier)
		}
	}

	if comp == "" {
		return nil
	}

	currentPath := fileuri.Path(docURI)
	baseDir := filepath.Dir(currentPath)

	return s.getResolver().ResolveFunc(comp, funcName, baseDir)
}

func (s *Server) componentOfAt(docURI uri.URI, variable string, line uint32) string {
	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	if pr == nil {
		return ""
	}

	return s.getResolver().ComponentOf(variable, line, pr, filepath.Dir(fileuri.Path(docURI)))
}
