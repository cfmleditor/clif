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
	"github.com/cfmleditor/clif/internal/resolve"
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

	if h := s.frameworkSettingHover(content, line, char); h != nil {
		return h, nil
	}

	word := parser.WordAtPosition(content, line, char)
	if word == "" {
		return nil, nil
	}

	// A call that is followed to its declaration, before a built-in of its name.
	docURI := params.TextDocument.URI
	if def := s.calledFuncAt(docURI, content, line, char); def != nil {
		return userFuncHover(def), nil
	}

	// User-defined function via qualifier (e.g. service.getMethod)
	if qualifier := parser.QualifierBeforeWord(content, line, char); qualifier != "" {
		if def := s.resolveUserFunc(qualifier, word, docURI, conv.Uint32(line)); def != nil {
			return userFuncHover(def), nil
		}

		if !s.GlobalFunctionResolution || isComponentThis(qualifier, docURI) {
			return nil, nil
		}
	}

	// Builtin function
	if e, ok := docs.LookupFunction(word); ok {
		previews := e.FunctionPreviews()
		value := "```cfs\n" + strings.Join(previews, "\n```\n\n```cfs\n") + "\n```\n\n" + e.Doc()

		return &protocol.Hover{
			Contents: &protocol.MarkupContent{
				Kind:  protocol.MarkupKindMarkdown,
				Value: value,
			},
		}, nil
	}

	// Builtin tag
	if e, ok := docs.LookupTag(word); ok {
		return &protocol.Hover{
			Contents: &protocol.MarkupContent{
				Kind:  protocol.MarkupKindMarkdown,
				Value: fmt.Sprintf("```cfml\n<%s>\n```\n\n%s", e.Name, e.Doc()),
			},
		}, nil
	}

	// User-defined function in current file or index (unqualified)
	match, inFile, total := s.index.LookupPreferred(word, docURI)
	if total > 0 {
		// Only show if in current file or (global resolution enabled + exactly one match)
		var def *parser.FunctionDef

		if inFile || (s.GlobalFunctionResolution && total == 1) {
			def = match
		}

		if def != nil {
			return userFuncHover(def), nil
		}
	}

	return nil, nil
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
		if comp == "" {
			comp = s.callResultComponent(docURI, funcName, line)
		}
	case strings.HasPrefix(qualifier, "~"):
		comp = qualifier[1:]
	default:
		s.ensureFuncRefsIndexed(docURI, int(line))
		ref := s.index.LookupComponentRefInFile(qualifier, docURI, line)

		if ref == nil {
			if name, _, _ := parser.MemberReceiverName(qualifier); name != "" && name != qualifier {
				ref = s.index.LookupComponentRefInFile(name, docURI, line)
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

// callResultComponent is the component funcName is called on at line when
// that receiver is another call's result, `a.m( args ).funcName( … )`,
// worked out the way `clif unresolved` and `clif explain` work it out: the
// call site, from a fresh parse of the document, through ResolveCallTarget.
//
// Go-to-definition and hover used to ask only the componentResolvers what
// `m( args )` returns, so where no rule matched — a factory called with a
// named argument, `getService( service = "x" )`, against a rule written for
// `getService( "x" )`, or a method whose declared return type names the
// component — they answered nothing for a call the batch scan reported as
// resolved. The parse costs what the explain code action's does, and only on
// this fallback; resolveUserFunc keeps the last answer.
func (s *Server) callResultComponent(docURI uri.URI, funcName string, line uint32) string {
	content, ok := s.getDocument(docURI)
	if !ok {
		return ""
	}

	pr := s.parseForCalls(docURI, content)
	baseDir := filepath.Dir(cfpath.FromURI(string(docURI)))

	calls := resolve.CallsOnLine(pr, int(line), funcName)
	for i := range calls {
		call := &calls[i]
		if !strings.EqualFold(call.FuncName, funcName) {
			continue
		}

		target, reason := s.getResolver().ResolveCallTarget(call, pr, baseDir)
		if reason == "" && target.Component != "" && !strings.HasPrefix(target.Component, "$") {
			return target.Component
		}
	}

	return ""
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
