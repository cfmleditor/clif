package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

func (s *Server) handleSignatureHelp(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.SignatureHelpParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	defer s.lockDoc(params.TextDocument.URI)()

	s.log.Debug("signatureHelp: request",
		cflog.String("uri", string(params.TextDocument.URI)),
		cflog.Uint32("line", params.Position.Line),
		cflog.Uint32("char", params.Position.Character))

	content, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	line := int(params.Position.Line)
	docURI := params.TextDocument.URI
	pr := s.parseResultOf(docURI)
	call := pr.SignatureCallAt(content, line, params.Position.Character)

	char := byteCol(content, line, params.Position.Character)
	if call.Name == "" || pr != nil && pr.InComment(content, line, char) || s.callPlaceAt(docURI, content, line, char) == textPlace {
		return nil, nil
	}

	component, isNew := constructed(content, &call)
	if isNew {
		if def := s.getResolver().ResolveFunc(component, "init", filepath.Dir(cfpath.FromURI(string(docURI)))); def != nil {
			return userSignatureHelp(def, &call), nil
		}
	}

	called := s.calledAround(docURI, content, &call, line)
	if called.def != nil {
		return userSignatureHelp(called.def, &call), nil
	}

	// `rows.append( ` on an array, not some component's append.
	if called.known() {
		if e := called.member(); e != nil {
			return builtinSignatureHelp(e, e.Params, &call), nil
		}

		return nil, nil
	}

	// `new Env( e )` is no call of a function named env.
	if isNew {
		return nil, nil
	}

	// A variable that holds a function, not one of its name elsewhere.
	callLine, callChar := parser.PositionAt(content, call.NameStart)
	if _, ok := s.calledVariable(content, callLine, callChar, docURI); ok {
		return nil, nil
	}

	// Try resolving via qualifier (e.g. service.method or getService("x").method):
	// a method may have a built-in function's name.
	if call.Qualifier != "" {
		if def := s.resolveUserFunc(call.Qualifier, call.Name, docURI, params.Position.Line); def != nil {
			return userSignatureHelp(def, &call), nil
		}

		if !s.GlobalFunctionResolution || isComponentThis(call.Qualifier, docURI) {
			return nil, nil
		}
	}

	if e, ok := docs.LookupFunction(call.Name); ok {
		params := e.Params

		// `name.left( 3 )` is given no string.
		if at, ok := e.Receiver(); ok && call.Qualifier != "" {
			params = slices.Delete(slices.Clone(params), at, at+1)
		}

		return builtinSignatureHelp(e, params, &call), nil
	}

	// On a receiver that is not known, any of several functions of the name
	// would be a guess.
	if call.Qualifier != "" {
		if def := s.functionByName(call.Name, true, docURI); def != nil {
			return userSignatureHelp(def, &call), nil
		}

		return nil, nil
	}

	// Prefer the current file, then the first match, without copying the
	// index bucket when many components declare the same name.
	def, _, total := s.index.LookupPreferred(call.Name, docURI)
	if total == 0 {
		return nil, nil
	}

	return userSignatureHelp(def, &call), nil
}

// constructed is the component whose constructor call is, `new models.User( … )`,
// and whether it is one.
func constructed(content string, call *parser.SignatureCall) (component string, ok bool) {
	start, component := call.NameStart, call.Name

	// `new User().save( … )` calls save on what it constructs.
	if strings.ContainsAny(call.Qualifier, "([") {
		return "", false
	}

	if call.Qualifier != "" {
		component = call.Qualifier + "." + call.Name
		start -= len(call.Qualifier) + 1

		if start < 0 || !strings.HasPrefix(content[start:], component) {
			return "", false
		}
	}

	before := strings.TrimRight(content[:start], " \t\r\n")
	word := len(before) - len("new")

	if len(before) == start || word < 0 || !strings.EqualFold(before[word:], "new") {
		return "", false
	}

	return component, word == 0 || before[word-1] != '.' && !lex.IsIdent(before[word-1])
}

// builtinSignatureHelp is the signature of a built-in function that call gives
// params to.
func builtinSignatureHelp(e *docs.Entry, params []docs.Param, call *parser.SignatureCall) *protocol.SignatureHelp {
	idx := call.ArgumentIndex

	for i := range params {
		if strings.EqualFold(call.ArgumentName, params[i].Name) {
			idx = i

			break
		}
	}

	return signatureHelp(buildBuiltinSignature(e, params), idx)
}

func userSignatureHelp(def *parser.FunctionDef, call *parser.SignatureCall) *protocol.SignatureHelp {
	idx := call.ArgumentIndex

	for i := range def.Arguments {
		if strings.EqualFold(call.ArgumentName, def.Arguments[i].Name) {
			idx = i

			break
		}
	}

	return signatureHelp(buildUserSignature(def), idx)
}

func signatureHelp(sig protocol.SignatureInformation, idx int) *protocol.SignatureHelp {
	active := protocol.NewNullable(conv.Uint32(idx))
	sig.ActiveParameter = active

	return &protocol.SignatureHelp{
		Signatures:      []protocol.SignatureInformation{sig},
		ActiveSignature: new(uint32),
		ActiveParameter: active,
	}
}

func buildUserSignature(def *parser.FunctionDef) protocol.SignatureInformation {
	doc := stubDoc(def)

	var label strings.Builder
	label.WriteString(def.Name)
	label.WriteByte('(')

	paramInfos := make([]protocol.ParameterInformation, 0, len(def.Arguments))

	for i := range def.Arguments {
		arg := &def.Arguments[i]
		if i > 0 {
			label.WriteString(", ")
		}

		paramLabel := ""
		if arg.Required {
			paramLabel += "required "
		}

		if arg.Type != "" {
			paramLabel += arg.Type + " "
		}

		paramLabel += arg.Name
		label.WriteString(paramLabel)

		info := protocol.ParameterInformation{Label: protocol.String(paramLabel)}

		if d := doc; d != nil {
			if text := d.Param(arg.Name); text != "" {
				info.Documentation = tooltip(text)
			}
		}

		paramInfos = append(paramInfos, info)
	}

	label.WriteString(")")

	sig := protocol.SignatureInformation{Label: label.String(), Parameters: paramInfos}
	if doc != nil {
		sig.Documentation = &protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: doc.Markdown()}
	}

	return sig
}

func buildBuiltinSignature(e *docs.Entry, params []docs.Param) protocol.SignatureInformation {
	paramInfos := make([]protocol.ParameterInformation, 0, len(params))

	var label strings.Builder
	label.WriteString(e.Name)
	label.WriteByte('(')

	for i := range params {
		p := &params[i]

		if i > 0 {
			label.WriteString(", ")
		}

		paramLabel := p.Name
		if p.Type != "" {
			paramLabel = p.Type + " " + p.Name
		}

		label.WriteString(paramLabel)

		doc := p.Description
		if len(p.Values) > 0 {
			doc += fmt.Sprintf(" (values: %s)", strings.Join(p.Values, ", "))
		}

		paramInfos = append(paramInfos, protocol.ParameterInformation{
			Label:         protocol.String(paramLabel),
			Documentation: tooltip(doc),
		})
	}

	label.WriteString(")")

	return protocol.SignatureInformation{
		Label:         label.String(),
		Documentation: &protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: e.Doc()},
		Parameters:    paramInfos,
	}
}
