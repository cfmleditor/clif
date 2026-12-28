package server

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// nameHover describes a word that is not called: a named argument, a variable,
// or a function of this file passed by its name.
func (s *Server) nameHover(content string, line, char int, word string, docURI uri.URI) any {
	if h := s.namedArgumentHover(content, line, char, word, docURI); h != nil {
		return h
	}

	qualifier := parser.QualifierBeforeWord(content, line, char)

	if locs := s.resolveVariableDef(content, line, char, word, docURI); len(locs) > 0 {
		// A word of a string or a comment, or a struct's key, is asked about by
		// a pointer that only rests there.
		if qualifier == "" {
			if _, used := s.variableReferences(word, content, docURI, line, char, true); !used {
				return nil
			}
		}

		if h := s.variableHover(content, line, char, docURI, &locs[0]); h != nil {
			return h
		}

		return nil
	}

	// `url.root` is no function of this file.
	if qualifier != "" {
		return nil
	}

	if def := s.index.FunctionInFile(docURI, word); def != nil {
		return userFuncHover(def)
	}

	return nil
}

// variableHover shows how the variable at line and char is declared, at loc,
// the component it holds, and the file when that is another one.
func (s *Server) variableHover(content string, line, char int, docURI uri.URI, loc *protocol.Location) *protocol.Hover {
	var notes []string

	if holds := s.typeAt(content, line, char, docURI); holds != "" {
		notes = append(notes, "Holds "+heldNames(holds))
	}

	declared := content

	if loc.URI != docURI {
		text, err := vfs.ReadString(s.refsFS(), cfpath.FromURI(string(loc.URI)))
		if err != nil {
			return nil
		}

		declared = text

		notes = append(notes, "Set in "+codeSpan(filepath.Base(cfpath.FromURI(string(loc.URI))))+", line "+strconv.Itoa(int(loc.Range.Start.Line)+1))
	}

	at := int(loc.Range.Start.Line)

	start, ok := parser.NewLineTable(declared).Start(at)
	if !ok {
		return nil
	}

	return declarationHover(declared, start+byteCol(declared, at, loc.Range.Start.Character), strings.Join(notes, "  \n"))
}

// declarationHover shows the declaration around offset at of content, and
// notes below it.
func declarationHover(content string, at int, notes string) *protocol.Hover {
	text, tag := parser.DeclarationText(content, at)
	if text == "" {
		return nil
	}

	language := "cfs"
	if tag {
		language = "cfm"
	}

	value := "```" + language + "\n" + text + "\n```"
	if notes != "" {
		value += "\n\n" + notes
	}

	return markdownHover(value)
}

// heldNames is component as code would name it: its dotted path, its file's
// name for one known by its file, the component a mock is made of, and each
// of several it may be.
func heldNames(component string) string {
	names := strings.Split(component, "|")

	for i, name := range names {
		if _, mocked, ok := strings.Cut(name, ":"); ok && strings.HasPrefix(name, "$") {
			name = mocked
		}

		if strings.ContainsAny(name, `/\`) {
			name = strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
		}

		names[i] = codeSpan(name)
	}

	return strings.Join(names, " or ")
}

// codeSpan is text as Markdown shows code.
func codeSpan(text string) string { return "`" + strings.ReplaceAll(text, "`", "'") + "`" }

// namedArgumentHover describes `title` of `save( title="a" )`, as save()
// declares it.
func (s *Server) namedArgumentHover(content string, line, char int, word string, docURI uri.URI) *protocol.Hover {
	if parser.QualifierBeforeWord(content, line, char) != "" || !namesArgument(content, line, char) {
		return nil
	}

	start, ok := parser.NewLineTable(content).Start(line)
	if !ok {
		return nil
	}

	text := parser.LineTextAt(content, line)
	end := wordStart(content, line, char) - start + len(word)

	if end < 0 || end > len(text) {
		return nil
	}

	call := s.parseResultOf(docURI).SignatureCallAt(content, line, utf16Len(text[:end]))
	if call.Name == "" || !call.StartsArgument {
		return nil
	}

	var def *parser.FunctionDef

	if component, isNew := constructed(content, &call); isNew {
		def = s.getResolver().ResolveFunc(component, "init", filepath.Dir(cfpath.FromURI(string(docURI))))
	} else {
		def = s.calledAround(docURI, content, &call, line).def
	}

	if def == nil {
		return nil
	}

	for i := range def.Arguments {
		if arg := &def.Arguments[i]; strings.EqualFold(arg.Name, word) {
			return markdownHover("```cfs\n" + argumentText(arg) + "\n```\n\nArgument of " + codeSpan(def.Name+"()"))
		}
	}

	return nil
}

// argumentText is arg as a signature declares it.
func argumentText(arg *parser.Argument) string {
	text := arg.Name

	if arg.Type != "" {
		text = arg.Type + " " + text
	}

	if arg.Required {
		text = "required " + text
	}

	if value := arg.DefaultExpr(); value != "" {
		text += " = " + value
	}

	return text
}

// componentHover describes the component whose path is at line and char: its
// constructor, or its name, and its file. ok is whether the word names one,
// found or not, and nothing else.
func (s *Server) componentHover(content string, line, char int, docURI uri.URI) (h any, ok bool) {
	component := parser.ResolverArgAtCursor(content, line, char, s.cfResolvers())
	if component == "" {
		component = s.componentPathAt(content, line, char, docURI)
	}

	if component == "" {
		return nil, false
	}

	dir := filepath.Dir(cfpath.FromURI(string(docURI)))

	file := s.getResolver().ComponentPath(component, dir)
	if file == "" {
		return nil, isCallAt(content, line, char)
	}

	value := "```cfs\ncomponent " + component + "\n```"
	if def := s.getResolver().ResolveFunc(component, "init", dir); def != nil {
		value = def.FormatHover()
	}

	if !frameworkapi.IsStub(file) {
		value += "\n\n" + codeSpan(s.shownPath(file))
	}

	return markdownHover(value), true
}

// shownPath is path below the workspace folder that holds it, or its name.
func (s *Server) shownPath(path string) string {
	for _, root := range s.searchRoots() {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel)
		}
	}

	return filepath.Base(path)
}
