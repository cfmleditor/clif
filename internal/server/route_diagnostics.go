package server

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// sourceRoute is the diagnostics store key for missing-route warnings
// (features.routeDiagnostics).
const sourceRoute = "route"

// routeDiagCode is the diagnostic code attached to unresolved-route warnings
// and matched by quickFixActions.
const routeDiagCode = "unresolved-route"

const routeDiagDelay = 300 * time.Millisecond

// routeFixData is serialized onto Diagnostic.Data so quickFixActions knows
// which view file to create or which handler CFC to add an action method to.
type routeFixData struct {
	Kind      string `json:"kind"` // "create-view" or "add-action"
	Path      string `json:"path"`
	RelPath   string `json:"relPath,omitempty"`
	Component string `json:"component,omitempty"`
	Method    string `json:"method,omitempty"`
}

func (s *Server) scheduleRouteDiagnostics(docURI uri.URI) {
	if !s.Features.RouteDiagnostics || !s.Features.Routes || !s.Routes.Enabled() {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, open := s.documents[docURI]; !open || s.routeDiagStopped {
		return
	}

	if s.routeDiag == nil {
		s.routeDiag = make(map[uri.URI]*structureState)
	}

	st := s.routeDiag[docURI]
	if st == nil {
		st = &structureState{}
		s.routeDiag[docURI] = st
	} else if st.timer != nil {
		st.timer.Stop()
	}

	s.routeDiagSeq++
	st.latest = s.routeDiagSeq

	st.timer = time.AfterFunc(routeDiagDelay, func() {
		defer func() {
			if rec := recover(); rec != nil {
				cflog.Recovered(s.log, "goroutine panic", rec, cflog.String("label", "routeDiagnostics"))
			}
		}()

		s.publishRouteDiagnostics(docURI)
	})
}

func (s *Server) cancelRouteDiagnostics(ctx context.Context, docURI uri.URI) {
	s.setDiagnosticsIf(ctx, docURI, sourceRoute, nil, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()

		st := s.routeDiag[docURI]
		if st == nil {
			return false
		}

		if st.timer != nil {
			st.timer.Stop()
		}

		delete(s.routeDiag, docURI)

		return st.published
	})
}

func (s *Server) stopRouteDiagnostics() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.routeDiagStopped = true

	for u, st := range s.routeDiag {
		if st.timer != nil {
			st.timer.Stop()
		}

		delete(s.routeDiag, u)
	}
}

func (s *Server) publishRouteDiagnostics(docURI uri.URI) {
	s.mu.RLock()
	st := s.routeDiag[docURI]
	content, open := s.documents[docURI]
	version := s.docVersions[docURI]

	var gen uint64
	if st != nil {
		gen = st.latest
	}

	s.mu.RUnlock()

	if !open || st == nil {
		return
	}

	run := structureRun{st: st, gen: gen, version: version}
	found := s.routeDiagnosticsFor(cfpath.FromURI(string(docURI)), content)

	s.setDiagnosticsIf(context.Background(), docURI, sourceRoute, found, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()

		if run.st == nil || s.routeDiag[docURI] != run.st || run.st.latest != run.gen || s.docVersions[docURI] != run.version {
			return false
		}

		run.st.published = true

		return true
	})
}

// routeDiagnosticsFor checks literal framework route strings in content and
// returns warnings for targets that can be proved missing.
func (s *Server) routeDiagnosticsFor(file, content string) []protocol.Diagnostic {
	if !s.Features.RouteDiagnostics {
		return nil
	}

	r := s.routeResolver()
	if r == nil || routepkg.HasDynamicRules(&r.Config) {
		return nil
	}

	roots := s.searchRoots()
	if len(roots) == 0 {
		return nil
	}

	// Where the file's own application may be comes first, so a missing view is
	// offered there and not at the workspace's root.
	roots = append(r.Applications(file), roots...)

	namedRoutes := map[string]bool{}
	declared := s.workspaceDeclarativeRoutes()

	for i := range declared {
		if declared[i].Name != "" {
			namedRoutes[strings.ToLower(declared[i].Name)] = true
		}
	}

	cols := newColMapper(content)

	var (
		diags  []protocol.Diagnostic
		pr     *parser.ParseResult
		owners = &routeOwnerCache{shown: map[string]bool{}, refs: map[string][]routepkg.Ref{}}
	)

	refs := s.scanDocumentRoutes(content, r)
	for i := range refs {
		ref := &refs[i]
		if diag, ok := s.diagnoseRouteRef(r, file, ref, roots, namedRoutes, cols, owners); ok {
			// An example in a doc comment goes nowhere. Use a local snapshot
			// parse so the timer goroutine never races with didChange mutating
			// the live s.parseResults entry.
			if pr == nil {
				pr = snapshotParse(cfpath.ToURI(file), content)
			}

			if pr.InComment(content, int(ref.Line), int(ref.Col)) {
				continue
			}

			diags = append(diags, diag)
		}
	}

	return diags
}

func (s *Server) diagnoseRouteRef(
	r *routepkg.Resolver,
	file string,
	ref *routepkg.Ref,
	roots []string,
	namedRoutes map[string]bool,
	cols *colMapper,
	owners *routeOwnerCache,
) (protocol.Diagnostic, bool) {
	// Skip loose JS object keys, non-plausible strings, interpolated expressions,
	// events of modules that are not here, aliases, and named routes.
	if ref.Source == routepkg.SourceProperty || !r.Follows(file, ref) {
		return protocol.Diagnostic{}, false
	}

	written := ref
	ref = r.Named(file, ref)

	// Of the controller that runs the file, which is not named.
	relative := strings.HasPrefix(written.Route, ".") ||
		written.Route == "" && ref.Value != written.Value && !strings.Contains(written.Value, ":") && !strings.HasPrefix(written.Value, "/")

	if routepkg.MatchesAlias(&r.Config, ref.Value) || namedRoutes[strings.ToLower(ref.Value)] {
		return protocol.Diagnostic{}, false
	}

	if len(r.ResolveFrom(file, written)) > 0 || relative && !s.missesInEveryController(r, file, written, roots, owners) {
		return protocol.Diagnostic{}, false
	}

	if dirs, _ := r.EntryPoint(file, ref); len(dirs) > 0 {
		return protocol.Diagnostic{}, false // the module's routes say what it is
	}

	if ref.Module != "" && routepkg.NamesView(ref.Name) {
		dirs := r.ViewModule(file, ref)
		if len(dirs) == 0 || !inApplicationOf(file, dirs[0], roots) {
			return protocol.Diagnostic{}, false
		}

		roots = dirs
	}

	var (
		msg string
		fix *routeFixData
		ok  bool
	)

	if dirs, event := r.Module(file, ref.Value); len(dirs) > 0 {
		if inApplicationOf(file, dirs[0], roots) {
			msg, fix, ok = s.missingModuleEvent(r, ref, event, dirs)
		}
	} else {
		msg, fix, ok = s.missingRouteDetail(r, ref, roots)
	}

	if !ok || written.Route != "" && !relative && !namesTheMissing(written, fix) {
		return protocol.Diagnostic{}, false
	}

	if ref.Module != "" && routepkg.NamesView(ref.Name) {
		msg = fmt.Sprintf("View route '%s' does not exist in the module '%s'.", ref.Value, ref.Module)
	}

	rng := protocol.Range{
		Start: protocol.Position{Line: ref.Line, Character: cols.col(ref.Line, ref.Col)},
		End:   protocol.Position{Line: ref.Line, Character: cols.col(ref.Line, ref.Col+conv.Uint32(len(written.Value)))},
	}

	diag := protocol.Diagnostic{
		Range:    rng,
		Severity: protocol.DiagnosticSeverityWarning,
		Code:     protocol.String(routeDiagCode),
		Source:   protocol.NewOptional("clif"),
		Message:  protocol.String(msg),
	}

	if fix != nil {
		diag.Data = lspAnyArgs(*fix)[0]
	}

	return diag, true
}

// namesTheMissing reports whether ref, one of the two strings of a controller
// and an action given an argument each, is the one there is nothing for: the
// action where the controller is there, and the controller where it is not.
func namesTheMissing(ref *routepkg.Ref, fix *routeFixData) bool {
	isAction := strings.HasSuffix(ref.Route, "/"+ref.Value)

	return isAction == (fix != nil && fix.Kind == "add-action")
}

func (s *Server) missingRouteDetail(r *routepkg.Resolver, ref *routepkg.Ref, roots []string) (msg string, fix *routeFixData, ok bool) {
	lowerName := strings.ToLower(ref.Name)

	// 1. View-specific functions (setView, view, renderView, ...): check view path.
	if ref.Source == routepkg.SourceFunctionArg && routepkg.NamesView(ref.Name) {
		cfg := r.Config
		cfg.Views = routepkg.ViewRulesOf(ref.Name, cfg.Views)

		return s.missingViewDetail(&cfg, ref.Value, roots)
	}

	// 2. Controller/action functions and query params (relocate, runEvent, event=, ...).
	if ref.Source == routepkg.SourceQueryParam || (ref.Source == routepkg.SourceFunctionArg && routeActionFunctions[lowerName]) {
		return s.missingControllerDetail(r, ref.Value, roots)
	}

	return "", nil, false
}

// inApplicationOf reports whether file is in the application the module at dir
// is installed in: the folder that holds its modules folder. A module of the
// same name in another application says nothing about an event written here.
func inApplicationOf(file, dir string, roots []string) bool {
	for _, root := range roots {
		rel, ok := cfpath.Under(dir, root)
		if !ok {
			continue
		}

		app := root

		for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
			if len(part) >= len("modules") && strings.EqualFold(part[:len("modules")], "modules") {
				_, ok := cfpath.Under(file, app)

				return ok
			}

			app = filepath.Join(app, part)
		}
	}

	return false
}

// missingModuleEvent is missingControllerDetail for an event of a module, whose
// handlers are in one of dirs and nowhere else.
func (s *Server) missingModuleEvent(r *routepkg.Resolver, ref *routepkg.Ref, event string, dirs []string) (msg string, fix *routeFixData, ok bool) {
	if ref.Source != routepkg.SourceQueryParam && (ref.Source != routepkg.SourceFunctionArg || !routeActionFunctions[strings.ToLower(ref.Name)]) {
		return "", nil, false
	}

	expected := routepkg.ExpectedControllers(&r.Config, event)

	for _, ec := range expected {
		file := controllerIn(r, ec.Component, dirs)
		if file == "" {
			continue
		}

		if s.componentHandlesMissingAction(file) {
			return "", nil, false
		}

		return fmt.Sprintf("Route action '%s' not found on '%s' of the module.", ec.Method, ec.Component),
			&routeFixData{Kind: "add-action", Path: file, Component: ec.Component, Method: ec.Method}, true
	}

	if len(expected) == 0 || existingWorkspaceRootForDir(dirs, expected[0].BaseDir) == "" {
		return "", nil, false
	}

	return fmt.Sprintf("Route target '%s' does not exist (the module has no handler '%s').", ref.Value, expected[0].Component), nil, true
}

func (s *Server) missingViewDetail(cfg *routepkg.Config, routeVal string, roots []string) (msg string, fix *routeFixData, ok bool) {
	expected := routepkg.ExpectedViews(cfg, routeVal)
	if len(expected) == 0 {
		return "", nil, false
	}

	for _, ev := range expected {
		rootDir := existingWorkspaceRootForDir(roots, ev.BaseDir)
		if rootDir == "" {
			continue
		}

		absPath := filepath.Join(rootDir, filepath.FromSlash(ev.RelPath))
		if _, err := os.Stat(absPath); err == nil {
			return "", nil, false
		}

		return fmt.Sprintf("View route '%s' does not exist (expected %s).", routeVal, ev.RelPath),
			&routeFixData{
				Kind:    "create-view",
				Path:    absPath,
				RelPath: ev.RelPath,
			}, true
	}

	return "", nil, false
}

func (s *Server) missingControllerDetail(r *routepkg.Resolver, routeVal string, roots []string) (msg string, fix *routeFixData, ok bool) {
	expected := routepkg.ExpectedControllers(&r.Config, routeVal)
	if len(expected) == 0 {
		return "", nil, false
	}

	for _, ec := range expected {
		if r.Lookups.ComponentPath == nil {
			continue
		}

		cfcPath := controllerFile(r, ec.Component, roots)
		if cfcPath == "" {
			continue
		}

		// Handler/controller exists: check for onMissingAction / onMissingMethod before warning.
		if s.componentHandlesMissingAction(cfcPath) {
			return "", nil, false
		}

		return fmt.Sprintf("Route action '%s' not found on '%s'.", ec.Method, ec.Component),
			&routeFixData{
				Kind:      "add-action",
				Path:      cfcPath,
				Component: ec.Component,
				Method:    ec.Method,
			}, true
	}

	// No controller file matched: warn only when the handlers/controllers root
	// directory actually exists in this workspace (so non-framework projects stay quiet).
	for _, ec := range expected {
		if existingWorkspaceRootForDir(roots, ec.BaseDir) == "" {
			continue
		}

		// Also offer create-view quick fix if a view rule applies to the same route.
		_, viewFix, _ := s.missingViewDetail(&r.Config, routeVal, roots)

		return fmt.Sprintf("Route target '%s' does not exist (no handler '%s' found).", routeVal, ec.Component), viewFix, true
	}

	return "", nil, false
}

// componentHandlesMissingAction reports whether an action the handler does not
// declare may still run: it, or what it extends, answers for one, or extends
// something that is not here to read.
func (s *Server) componentHandlesMissingAction(cfcPath string) bool {
	r := s.getResolver()

	return r.HandlerAction(cfcPath, "onMissingAction") != nil || r.HandlerAction(cfcPath, "onMissingMethod") != nil || r.ExtendsUnknown(cfcPath)
}

// controllerFile is the component's file in the first of roots that has it.
func controllerFile(r *routepkg.Resolver, component string, roots []string) string {
	return cmp.Or(controllerIn(r, component, roots), r.Lookups.ComponentPath(component, ""))
}

// controllerIn is controllerFile for a component that is under a root.
func controllerIn(r *routepkg.Resolver, component string, roots []string) string {
	for _, root := range roots {
		if file := r.Lookups.ComponentPath(component, root); file != "" {
			if _, ok := cfpath.Under(file, root); ok {
				return file
			}
		}
	}

	return ""
}

func existingWorkspaceRootForDir(roots []string, relDir string) string {
	if relDir == "" {
		return ""
	}

	for _, root := range roots {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(relDir))); err == nil && info.IsDir() {
			return root
		}
	}

	return ""
}

// fixUnresolvedRoute builds QuickFix code actions for `unresolved-route`
// diagnostics: creating the missing view template or adding an empty action
// method to an existing handler/controller CFC.
func (s *Server) fixUnresolvedRoute(d *protocol.Diagnostic) (protocol.CodeAction, bool) {
	fix, ok := decodeRouteFixData(d.Data)
	if !ok {
		return protocol.CodeAction{}, false
	}

	switch fix.Kind {
	case "create-view":
		return s.fixCreateMissingView(d, &fix)
	case "add-action":
		return s.fixAddMissingAction(d, &fix)
	default:
		return protocol.CodeAction{}, false
	}
}

func decodeRouteFixData(raw any) (routeFixData, bool) {
	if raw == nil {
		return routeFixData{}, false
	}

	if f, ok := raw.(*routeFixData); ok && f != nil {
		return *f, true
	}

	if f, ok := raw.(routeFixData); ok {
		return f, true
	}

	b, err := json.Marshal(raw)
	if err != nil {
		return routeFixData{}, false
	}

	var f routeFixData
	if err := json.Unmarshal(b, &f); err != nil || f.Kind == "" {
		return routeFixData{}, false
	}

	return f, true
}

func (s *Server) fixCreateMissingView(d *protocol.Diagnostic, fix *routeFixData) (protocol.CodeAction, bool) {
	if fix.Path == "" {
		return protocol.CodeAction{}, false
	}

	viewURI := cfpath.ToURI(fix.Path)
	ignore := true
	zeroPos := protocol.Position{Line: 0, Character: 0}
	stub := "<cfoutput>\n\t\n</cfoutput>\n"

	edit := &protocol.WorkspaceEdit{
		DocumentChanges: []protocol.DocumentChange{
			&protocol.CreateFile{
				Kind:    "create",
				URI:     viewURI,
				Options: &protocol.CreateFileOptions{IgnoreIfExists: &ignore},
			},
			&protocol.TextDocumentEdit{
				TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
					TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: viewURI},
				},
				Edits: []protocol.TextDocumentEditElement{
					&protocol.TextEdit{
						Range:   protocol.Range{Start: zeroPos, End: zeroPos},
						NewText: stub,
					},
				},
			},
		},
	}

	label := fix.RelPath
	if label == "" {
		label = filepath.Base(fix.Path)
	}

	preferred := true

	return protocol.CodeAction{
		Title:       fmt.Sprintf("Create view '%s'", label),
		Kind:        &quickFixKind,
		Diagnostics: []protocol.Diagnostic{*d},
		IsPreferred: &preferred,
		Edit:        edit,
	}, true
}

func (s *Server) fixAddMissingAction(d *protocol.Diagnostic, fix *routeFixData) (protocol.CodeAction, bool) {
	if fix.Path == "" || fix.Method == "" {
		return protocol.CodeAction{}, false
	}

	targetURI := cfpath.ToURI(fix.Path)

	var content string
	if doc, ok := s.getDocument(targetURI); ok {
		content = doc
	} else if text, err := s.readDiskFile(fix.Path); err == nil {
		content = text
	} else {
		return protocol.CodeAction{}, false
	}

	end, tags, ok := parser.ComponentBodyEnd(content)
	if !ok {
		return protocol.CodeAction{}, false
	}

	var args []string
	if component := strings.ToLower(fix.Component); strings.HasPrefix(component, "handlers.") || strings.Contains(component, ".handlers.") {
		args = []string{"event", "rc", "prc"}
	}

	preferred := true

	return protocol.CodeAction{
		Title:       fmt.Sprintf("Add action '%s' to %s", fix.Method, filepath.Base(fileuri.Path(targetURI))),
		Kind:        &quickFixKind,
		Diagnostics: []protocol.Diagnostic{*d},
		IsPreferred: &preferred,
		Edit:        s.documentEdit(targetURI, []protocol.TextEdit{insertStubs(content, end, tags, []lifecycleStub{actionStub(fix.Method, args)})}),
	}, true
}

// actionStub is an empty action taking args, as script and as tags.
func actionStub(name string, args []string) lifecycleStub {
	st := lifecycleStub{
		name:   name,
		script: "function " + name + "() {\n\n}",
		tags:   `<cffunction name="` + name + `" access="public">` + "\n",
	}

	if len(args) > 0 {
		st.script = "function " + name + "( " + strings.Join(args, ", ") + " ) {\n\n}"
	}

	for _, arg := range args {
		st.tags += "\t<cfargument name=\"" + arg + "\">\n"
	}

	st.tags += "\n</cffunction>"

	return st
}
