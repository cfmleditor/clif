package server

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"path/filepath"
	"slices"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// handleDefinition answers go-to-definition. A framework's bundled API is
// resolved like its source but is nowhere on disk: a stub is answered by its
// clif-stub URI to an editor that can fetch it, and not at all to another
// (see stubs.go).
func (s *Server) handleDefinition(ctx context.Context, rawParams []byte) (any, error) {
	v, err := s.definitionAnswer(ctx, rawParams)

	return s.stubLocations(v), err
}

func (s *Server) definitionAnswer(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DefinitionParams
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

	// Stage timings, so a slow answer names the stage that was slow. Reported
	// only when the request was slow; see defTimer.
	dt := newDefTimer()
	outcome := "none"

	defer func() { dt.report(s.log, outcome, string(params.TextDocument.URI), line, char) }()

	// Routes are checked before the word under the cursor, because a route is a
	// dotted string that WordAtPosition reads as a fragment: the cursor inside
	// "acmeweb.admin.auditloggrid.read" yields one segment, which then
	// resolves as an unrelated component path or not at all. The whole attribute
	// value is the thing being pointed at.
	if v, ok := s.routeStage(cfpath.FromURI(string(params.TextDocument.URI)), content, line, char, dt); ok {
		outcome = "route"

		return v, nil
	}

	if v, ok := s.frameworkSettingDefinitionStage(cfpath.FromURI(string(params.TextDocument.URI)), content, line, char); ok {
		outcome = "setting"

		return v, nil
	}

	// A custom tag's name, before the word under the cursor: `<cf_layout>`
	// reads as the word "cf_layout" and `<ui:button>` as "button", and neither
	// is a function. See customTagStage.
	if v, ok := s.customTagStage(content, line, char, params.TextDocument.URI); ok {
		outcome = "customTag"

		return v, nil
	}

	dt.mark("customTag")

	word := parser.WordAtPosition(content, line, char)
	if word == "" {
		return nil, nil
	}

	docURI := params.TextDocument.URI

	s.log.Debug("definition: request", cflog.String("word", word), cflog.Int("line", line), cflog.Int("char", char))

	if def := s.calledByName(docURI, content, line, char); def != nil {
		outcome = "calledByName"

		return funcDefLocation(def), nil
	}

	dt.mark("calledByName")

	if v, stage, handled := s.cursorContextStage(content, word, line, char, docURI, dt); handled {
		outcome = stage

		return v, nil
	}

	dt.mark("cfinvoke")

	// `title` of `save( title="a" )` is save's, whatever else has the name.
	if loc, ok := s.namedArgumentDef(content, line, char, word, docURI); ok {
		outcome = "namedArgument"

		if loc == nil {
			return nil, nil
		}

		return *loc, nil
	}

	dt.mark("namedArgument")

	// Variables, before the function-name paths.
	//
	// Before, because the two namespaces overlap and the cursor says which is
	// meant: `total` on its own is a variable even in a component that declares
	// a `total()`, and resolveVariableDef declines anything followed by a paren
	// so a call never reaches it. After the component and file-path checks,
	// because a scope keyword is not a component and those checks are narrower.
	varLocs := s.resolveVariableDef(content, line, char, word, docURI)

	dt.mark("variable")

	if len(varLocs) > 0 {
		locs := varLocs
		outcome = "variable"

		s.log.Debug("definition: variable resolved",
			cflog.String("word", word), cflog.String("target", string(locs[0].URI)))

		return locs[0], nil
	}

	place := codePlace
	if isCallAt(content, line, char) {
		place = s.callPlaceAt(docURI, content, line, char)
	}

	if place == textPlace {
		return nil, nil
	}

	if called := s.calledAt(docURI, content, line, char); called.known() {
		outcome = "call"

		dt.mark("call")

		// An array's append is declared nowhere, whatever component has one.
		if called.def == nil {
			return nil, nil
		}

		return funcDefLocation(called.def), nil
	}

	if occ, ok := s.calledVariable(content, line, char, docURI); ok {
		outcome = "calledVariable"

		pos := rangePositioner(content, parser.NewLineTable(content))

		return protocol.Location{URI: docURI, Range: protocol.Range{Start: pos(occ.Start), End: pos(occ.End)}}, nil
	}

	dt.mark("call")

	// Check if there's a dot qualifier (e.g. persist.templateFunction)
	if qualifier := parser.QualifierBeforeWord(content, line, char); qualifier != "" {
		defer dt.mark("qualified")

		return s.qualifiedDefinition(qualifier, word, docURI, line, place == codePlace), nil
	}

	if place != codePlace {
		return nil, nil
	}

	// No qualifier — prefer current file's definition
	defer dt.mark("unqualified")

	return s.unqualifiedDefinition(word, docURI, isCallAt(content, line, char)), nil
}

// routeStage answers go-to-definition on a route (see definitionAnswer): the
// target of the route the cursor is inside, one location or several. ok is
// false when the cursor is on no route or the route resolves to nothing, and
// the ordinary lookup goes on.
func (s *Server) routeStage(file, content string, line, char int, dt *defTimer) (v any, ok bool) {
	r := s.routeResolver()

	dt.mark("routeResolver")

	ref, isRoute := routepkg.Ref{}, false
	if r != nil {
		ref, isRoute = s.routeAtPosition(content, line, char)
	}

	dt.mark("routeScan")

	if isRoute {
		if locs := s.routeDefinitions(file, &ref); len(locs) > 0 {
			dt.mark("routeResolve")

			s.log.Debug("definition: route resolved",
				cflog.String("route", ref.Value), cflog.Int("targets", len(locs)))

			if len(locs) == 1 {
				return locs[0], true
			}

			return locs, true
		}
	} else if locs := s.drawnDefinitions(file, content, line, char); len(locs) > 0 {
		return locs, true
	}

	dt.mark("routeResolve")

	if r != nil && lex.IndexFold(parser.LineTextAt(content, line), "layout") >= 0 {
		at := parser.PositionToOffset(content, line, char)

		for _, l := range r.Layouts(file, content) {
			if at >= l.Start && at <= l.End {
				return protocol.Location{URI: cfpath.ToURI(l.Path)}, true
			}
		}
	}

	return nil, false
}

// cursorContextStage answers go-to-definition when the cursor is in a place
// whose meaning the text around it decides, tried in this order: the argument
// of a call a componentResolver matches, a component dot-path, a file path, a
// <cfinvoke> component. stage names the one that answered, for the timing
// report. A cursor inside a file path that resolves to nothing is handled with
// no answer, unless it is in a `#…#` there: it does not fall through to the word
// under it. handled is false
// when none applies.
func (s *Server) cursorContextStage(content, word string, line, char int, docURI uri.URI, dt *defTimer) (v any, stage string, handled bool) {
	// Check if cursor is inside a resolver-matched call (e.g. getService("UserService"))
	if comp := parser.ResolverArgAtCursor(content, line, char, s.cfResolvers()); comp != "" {
		if loc := s.resolveComponentFileDef(comp, docURI); loc != nil {
			s.log.Debug("definition: resolver arg resolved", cflog.String("component", comp))

			return *loc, "resolverArg", true
		}
	}

	// Check if cursor is on a component dot-path (new, createObject, extends, etc.)
	dt.mark("resolverArg")

	if path := s.injectedFileAt(content, line, char, docURI); path != "" {
		return protocol.Location{URI: cfpath.ToURI(path)}, "injected", true
	}

	if comp := s.componentPathAt(content, line, char, docURI); comp != "" {
		if loc := s.resolveComponentFileDef(comp, docURI); loc != nil {
			s.log.Debug("definition: component path resolved", cflog.String("path", comp), cflog.String("target", string(loc.URI)))

			return *loc, "componentPath", true
		}

		s.log.Debug("definition: component path not resolved", cflog.String("path", comp))

		// `new models.Order()` that is not found is no call of a function order.
		if isCallAt(content, line, char) {
			return nil, "none", true
		}
	}

	// Check if cursor is on a file path (cfinclude, cfmodule template)
	dt.mark("componentPath")

	if filePath := parser.FilePathAtCursor(content, line, char); filePath != "" {
		if loc := s.resolveFilePathDef(filePath, docURI); loc != nil {
			s.log.Debug("definition: file path resolved", cflog.String("path", filePath), cflog.String("target", string(loc.URI)))

			return *loc, "filePath", true
		}

		// `src="#site.getAssetPath()#/x.js"`: a call written in the path.
		if def := s.calledFuncAt(docURI, content, line, char); def != nil {
			return funcDefLocation(def), "call", true
		}

		// `href="#base#/x.css"`: a variable.
		if _, ok := s.variableReferences(word, content, docURI, line, char); ok {
			if locs := s.resolveVariableDef(content, line, char, word, docURI); len(locs) > 0 {
				return locs[0], "variable", true
			}
		}

		// In the path's text, not a `#…#` of it: don't fall through to the
		// word-based lookup.
		if !parser.IsInsideHashExpr(content, line, char) && !parser.IsInsideTagHash(content, line, char) {
			return nil, "none", true
		}
	}

	// Check if cursor is inside a <cfinvoke> method attribute
	dt.mark("filePath")

	if comp := parser.CfInvokeComponentAtCursor(content, line, char); comp != "" {
		if loc := s.resolveComponentDef(comp, word, docURI); loc != nil {
			return *loc, "cfinvoke", true
		}
	}

	return nil, "", false
}

// qualifiedDefinition answers go-to-definition on `qualifier.word`: the
// method the receiver resolves to, else, with byName, every declaration of the
// name when global resolution is on.
func (s *Server) qualifiedDefinition(qualifier, word string, docURI uri.URI, line int, byName bool) any {
	s.log.Debug("definition: qualifier found", cflog.String("qualifier", qualifier), cflog.String("word", word))

	if def := s.resolveUserFunc(qualifier, word, docURI, conv.Uint32(line)); def != nil {
		return funcDefLocation(def)
	}

	// Qualified call that can't be resolved — fall through to all matches
	if !byName || !s.GlobalFunctionResolution || isComponentThis(qualifier, docURI) {
		return nil
	}

	defs := s.index.LookupProject(word)
	s.log.Debug("definition: qualified fallback to global lookup", cflog.String("word", word), cflog.Int("matches", len(defs)))

	// A definition in the requesting file is kept, and ranked last.
	//
	// It used to be discarded, on the reasoning that `x.doThing()` is not a
	// call to this file's own `doThing()` — which is true, and is why it
	// sorts last, but is not a reason to answer nothing. Where a name is
	// declared only here, discarding it left the one shape this fallback
	// exists for with no answer at all: an unresolvable receiver
	// (`VARIABLES._svc.`, `ARGUMENTS.a.`, a chain, a bracket index) on a
	// method this component also declares. Every one of those returned nil
	// while the name sat in the index.
	//
	// Last rather than first because the qualifier is evidence against it:
	// nearest-first would otherwise put it at the top, since nothing is
	// nearer than the same file, and `myObj.init()` would jump to this
	// component's own `init()` ahead of a real candidate elsewhere.
	var locations, sameFile []protocol.Location

	for _, d := range defs {
		loc := funcDefLocation(d)

		if d.URI == docURI {
			sameFile = append(sameFile, loc)

			continue
		}

		locations = append(locations, loc)
	}

	// Nearest first, and the lowest URI among equals. The editor lists
	// these in the order they are returned, and that order used to be the
	// index's bucket order — the order eight parallel indexing goroutines
	// finished in, so the same "3 definitions found" list could come back
	// differently after a restart. Nearest is also the more useful first
	// entry, since it is the one the caller most likely meant.
	orderByNearest(locations, docURI)

	locations = append(locations, sameFile...)

	if len(locations) == 1 {
		return locations[0]
	}

	if len(locations) > 1 {
		return locations
	}

	return nil
}

// unqualifiedDefinition answers go-to-definition on a bare name: this file's
// declaration, then the extends chain, then every declaration of the name
// when global resolution is on.
func (s *Server) unqualifiedDefinition(word string, docURI uri.URI, called bool) any {
	defs := s.index.LookupProject(word)

	for _, d := range defs {
		if d.URI == docURI {
			return funcDefLocation(d)
		}
	}

	// Check extends chain of current file
	if loc := s.resolveSuper(word, docURI); loc != nil {
		return *loc
	}

	if len(defs) == 0 {
		return nil
	}

	// `now()` is CFML's own, whatever component elsewhere has a method now.
	if _, builtin := docs.LookupFunction(word); builtin && called {
		return nil
	}

	// Not in current file — only return if global resolution is enabled
	if !s.GlobalFunctionResolution {
		return nil
	}

	var locations []protocol.Location
	for _, d := range defs {
		locations = append(locations, funcDefLocation(d))
	}

	if len(locations) == 1 {
		return locations[0]
	}

	orderByNearest(locations, docURI)

	return locations
}

// func (s *Server) resolveQualifiedDef(qualifier, funcName string, docURI uri.URI, line uint32) *protocol.Location {
// 	ref := s.index.LookupComponentRefInFile(qualifier, docURI, line)
// 	if ref == nil {
// 		return nil
// 	}
// 	return s.resolveComponentDef(ref.Component, funcName, docURI)
// }

func (s *Server) resolveComponentDef(component, funcName string, docURI uri.URI) *protocol.Location {
	currentPath := fileuri.Path(docURI)
	baseDir := filepath.Dir(currentPath)

	if d := s.getResolver().ResolveFunc(component, funcName, baseDir); d != nil {
		loc := funcDefLocation(d)

		return &loc
	}

	return nil
}

// resolveSuper resolves super.funcName to the parent component's function.
func (s *Server) resolveSuper(funcName string, docURI uri.URI) *protocol.Location {
	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	if pr == nil || pr.Extends == "" {
		return nil
	}

	currentPath := fileuri.Path(docURI)
	baseDir := filepath.Dir(currentPath)

	if d := s.getResolver().ResolveFunc(pr.Extends, funcName, baseDir); d != nil {
		loc := funcDefLocation(d)

		return &loc
	}

	return nil
}

func funcDefRange(d *parser.FunctionDef) protocol.Range {
	if d.HasNameRange() {
		return protocol.Range{
			Start: protocol.Position{Line: d.NameLine, Character: d.NameCol},
			End:   protocol.Position{Line: d.NameLine, Character: d.NameEndCol},
		}
	}

	return protocol.Range{
		Start: protocol.Position{Line: d.Line},
		End:   protocol.Position{Line: d.Line},
	}
}

func funcDefLocation(d *parser.FunctionDef) protocol.Location {
	return protocol.Location{
		URI:   d.URI,
		Range: funcDefRange(d),
	}
}

// qualifierBeforeWord returns the identifier before the dot preceding the word at cursor.
// Also handles createObject('component','path').init() by returning the component path prefixed with "~".
func (s *Server) resolveComponentFileDef(component string, docURI uri.URI) *protocol.Location {
	currentPath := fileuri.Path(docURI)
	baseDir := filepath.Dir(currentPath)

	s.log.Debug("definition: resolveComponentFileDef", cflog.String("component", component), cflog.String("baseDir", baseDir))

	cfcPath := s.getResolver().ComponentPath(component, baseDir)
	if cfcPath == "" {
		return nil
	}

	return &protocol.Location{
		URI:   cfpath.ToURI(cfcPath),
		Range: protocol.Range{Start: protocol.Position{Line: 0}, End: protocol.Position{Line: 0}},
	}
}

// resolveFilePathDef finds the same template as documentLink/resolve.
func (s *Server) resolveFilePathDef(filePath string, docURI uri.URI) *protocol.Location {
	if target := s.resolveTemplatePath(filePath, docURI); target != "" {
		return &protocol.Location{URI: cfpath.ToURI(target)}
	}

	return nil
}

// orderByNearest sorts locations by directory distance from docURI, then by
// URI, so the list a client shows is stable across sessions rather than
// following whatever order the index happened to hold.
func orderByNearest(locations []protocol.Location, docURI uri.URI) {
	ref := string(docURI)

	slices.SortFunc(locations, func(a, b protocol.Location) int {
		if d := cmp.Compare(cfpath.URIDistance(ref, string(a.URI)), cfpath.URIDistance(ref, string(b.URI))); d != 0 {
			return d
		}

		if d := cmp.Compare(a.URI, b.URI); d != 0 {
			return d
		}

		return cmp.Compare(a.Range.Start.Line, b.Range.Start.Line)
	})
}
