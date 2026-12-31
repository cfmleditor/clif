package server

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/lspdoc"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// docOf digs the document URI out of a request's parameters for logging, and
// returns "" for a request that names no document. Best-effort by design: this
// runs only on a request already known to be slow, and a log line is not worth
// failing over.
func docOf(params []byte) string {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}

	if err := json.Unmarshal(params, &p); err != nil {
		return ""
	}

	return p.TextDocument.URI
}

// Handler returns a jsonrpc2.Handler that dispatches LSP method calls.
//
// A request the editor cancels ($/cancelRequest) has its context cancelled,
// which the slow handlers watch; it is answered with RequestCancelled. A
// handler sees the cancel only once it has released the read loop
// (releaseReadLoop): until then nothing behind it is read, the cancel
// included, and its answer is on its way anyway.
func (s *Server) Handler() jsonrpc2.Handler {
	return coded(cancellable(s.dispatch()))
}

// coded gives a handler's plain error the code the protocol has for it,
// RequestFailed: a request that was understood and could not be answered (a
// rename refused, a command missing its document). jsonrpc2 writes a plain
// error with code 0, which neither JSON-RPC nor the protocol defines. An error
// that already carries a code (RequestCancelled, InternalError) keeps it.
func coded(handler jsonrpc2.Handler) jsonrpc2.Handler {
	return func(ctx context.Context, req *jsonrpc2.Request) (any, error) {
		result, err := handler(ctx, req)

		var wire *jsonrpc2.Error
		if err != nil && !errors.As(err, &wire) {
			err = jsonrpc2.NewError(jsonrpc2.Code(protocol.LSPErrorCodesRequestFailed), err.Error())
		}

		return result, err
	}
}

// cancellable gives each request a context that $/cancelRequest cancels,
// and answers a request cancelled before its handler finished with
// RequestCancelled, as the protocol asks, rather than with whatever partial
// answer the handler stopped at.
//
// Not protocol.CancelHandler, which derives the request's context with
// context.WithCancel from the one jsonrpc2 passes in. That context is the
// library's own type, recycled once the request is answered, so WithCancel
// watches it from a goroutine of its own; the goroutine could call Done on a
// recycled request, whose parent is nil, and the server panicked ("cannot
// create context from nil parent"), one run in thirty of
// TestTheServerTracesAtTheEditorsLevel. context.WithoutCancel keeps the
// request's values (Async's release token among them) and gives WithCancel
// nothing to watch.
func cancellable(handler jsonrpc2.Handler) jsonrpc2.Handler {
	var (
		mu       sync.Mutex
		handling = map[jsonrpc2.ID]context.CancelFunc{}
	)

	return func(ctx context.Context, req *jsonrpc2.Request) (any, error) {
		if req.Method() == protocol.MethodCancelRequest {
			if id, ok := cancelledID(req.Params()); ok {
				mu.Lock()
				cancel := handling[id]
				mu.Unlock()

				if cancel != nil {
					cancel()
				}
			}

			return nil, nil
		}

		if !req.IsCall() {
			return handler(ctx, req)
		}

		id := req.ID()
		reqCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))

		mu.Lock()
		handling[id] = cancel
		mu.Unlock()

		defer func() {
			mu.Lock()
			delete(handling, id)
			mu.Unlock()
			cancel()
		}()

		result, err := handler(reqCtx, req)
		if reqCtx.Err() != nil {
			return nil, protocol.ErrRequestCancelled
		}

		return result, err
	}
}

// cancelledID is the id a $/cancelRequest names: a number or a string.
func cancelledID(rawParams []byte) (jsonrpc2.ID, bool) {
	var params struct {
		ID jsontext.Value `json:"id"`
	}

	if err := json.Unmarshal(rawParams, &params); err != nil || len(params.ID) == 0 {
		return jsonrpc2.ID{}, false
	}

	var str string
	if json.Unmarshal(params.ID, &str) == nil {
		return jsonrpc2.NewStringID(str), true
	}

	var num int64
	if json.Unmarshal(params.ID, &num) == nil {
		return jsonrpc2.NewNumberID(num), true
	}

	return jsonrpc2.ID{}, false
}

// dispatch is the handler of every method, by name.
func (s *Server) dispatch() jsonrpc2.Handler {
	return func(ctx context.Context, req *jsonrpc2.Request) (result any, err error) {
		start := time.Now()

		noteActivity()

		defer func() {
			if r := recover(); r != nil {
				cflog.Recovered(s.log, "handler panic", r, cflog.String("method", req.Method()))
				result, err = nil, jsonrpc2.Errorf(jsonrpc2.InternalError, "internal error: %v", r)
			}

			dur := time.Since(start)
			if dur > 100*time.Millisecond {
				// The document, not just the method. "textDocument/definition
				// took 3s" repeated every few seconds is indistinguishable from
				// one stuck request and from many slow ones, and names nothing
				// to open and try.
				s.log.Warn("slow request",
					cflog.String("method", req.Method()),
					cflog.Duration("dur", dur),
					cflog.String("doc", docOf(req.Params())))
			}

			s.traceLSPRequest(req, result, err, dur)
			s.logTrace(req, result, err, dur)

			// Nobody is told how a notification ended, and jsonrpc2 closes the
			// connection when one returns an error: a message that cannot be
			// read, or a panic already recovered, would end the session.
			if err != nil && !req.IsCall() {
				s.log.Warn("notification dropped", cflog.String("method", req.Method()), cflog.Err(err))

				err = nil
			}
		}()

		s.noteFocus(req.Method(), req.Params())

		switch req.Method() {
		case protocol.MethodInitialize:
			s.startDiagSender()

			return s.handleInitialize(ctx, req.Params())
		case protocol.MethodInitialized:
			return s.handleInitialized(ctx)
		case protocol.MethodShutdown:
			s.shutdownRequested.Store(true)

			// Stop forwarding and background timers/scans before the connection goes.
			s.stopBackgroundWork()

			return nil, nil
		case protocol.MethodExit:
			s.Close()

			code := 1
			if s.shutdownRequested.Load() {
				code = 0
			}

			s.exitCode.Store(int32(code))
			s.exited.Store(true)

			if s.OnExit != nil {
				// Off the read loop: ending the session may close the
				// connection this handler is running on.
				go s.OnExit(code)
			}

			return nil, nil
		case protocol.MethodTextDocumentDidOpen:
			return s.handleDidOpen(ctx, req.Params())
		case protocol.MethodTextDocumentDidChange:
			return s.handleDidChange(ctx, req.Params())
		case protocol.MethodTextDocumentDidClose:
			return s.handleDidClose(ctx, req.Params())
		case protocol.MethodTextDocumentDidSave:
			return s.handleDidSave(ctx, req.Params())
		case protocol.MethodTextDocumentCompletion:
			return s.handleCompletion(ctx, req.Params())
		case protocol.MethodCompletionItemResolve:
			return s.handleCompletionResolve(ctx, req.Params())
		case protocol.MethodTextDocumentDefinition:
			return s.handleDefinition(ctx, req.Params())
		case protocol.MethodTextDocumentImplementation:
			return s.handleImplementation(ctx, req.Params())
		case protocol.MethodSetTrace:
			s.handleSetTrace(req.Params())

			return nil, nil
		case protocol.MethodWindowWorkDoneProgressCancel:
			s.handleWorkDoneProgressCancel(req.Params())

			return nil, nil
		case protocol.MethodTextDocumentDiagnostic:
			return s.handleDocumentDiagnostic(ctx, req.Params())
		case protocol.MethodWorkspaceDiagnostic:
			return s.handleWorkspaceDiagnostic(ctx, req.Params())
		case protocol.MethodTextDocumentDeclaration:
			return s.handleDeclaration(ctx, req.Params())
		case protocol.MethodTextDocumentTypeDefinition:
			return s.handleTypeDefinition(ctx, req.Params())
		case protocol.MethodTextDocumentInlayHint:
			return s.handleInlayHint(ctx, req.Params())
		case protocol.MethodInlayHintResolve:
			return s.handleInlayHintResolve(ctx, req.Params())
		case protocol.MethodTextDocumentInlineValue:
			return s.handleInlineValue(ctx, req.Params())
		case protocol.MethodTextDocumentPrepareRename:
			return s.handlePrepareRename(ctx, req.Params())
		case protocol.MethodTextDocumentRename:
			return s.handleRename(ctx, req.Params())
		case protocol.MethodTextDocumentReferences:
			return s.handleReferences(ctx, req.Params())
		case protocol.MethodTextDocumentFormatting:
			return s.handleFormatting(ctx, req.Params())
		case protocol.MethodTextDocumentRangeFormatting:
			return s.handleRangeFormatting(ctx, req.Params())
		case protocol.MethodTextDocumentRangesFormatting:
			return s.handleRangesFormatting(ctx, req.Params())
		case protocol.MethodTextDocumentOnTypeFormatting:
			return s.handleOnTypeFormatting(ctx, req.Params())
		case protocol.MethodTextDocumentDocumentHighlight:
			return s.handleDocumentHighlight(ctx, req.Params())
		case protocol.MethodTextDocumentFoldingRange:
			return s.handleFoldingRange(ctx, req.Params())
		case protocol.MethodTextDocumentSelectionRange:
			return s.handleSelectionRange(ctx, req.Params())
		case protocol.MethodTextDocumentLinkedEditingRange:
			return s.handleLinkedEditingRange(ctx, req.Params())
		case protocol.MethodTextDocumentInlineCompletion:
			return s.handleInlineCompletion(ctx, req.Params())
		case protocol.MethodTextDocumentSemanticTokensFull:
			return s.handleSemanticTokensFull(ctx, req.Params())
		case protocol.MethodTextDocumentSemanticTokensFullDelta:
			return s.handleSemanticTokensFullDelta(ctx, req.Params())
		case protocol.MethodTextDocumentSemanticTokensRange:
			return s.handleSemanticTokensRange(ctx, req.Params())
		case protocol.MethodTextDocumentPrepareTypeHierarchy:
			return s.handlePrepareTypeHierarchy(ctx, req.Params())
		case protocol.MethodTypeHierarchySupertypes:
			return s.handleTypeHierarchySupertypes(ctx, req.Params())
		case protocol.MethodTypeHierarchySubtypes:
			return s.handleTypeHierarchySubtypes(ctx, req.Params())
		case protocol.MethodTextDocumentPrepareCallHierarchy:
			return s.handlePrepareCallHierarchy(ctx, req.Params())
		case protocol.MethodCallHierarchyIncomingCalls:
			return s.handleCallHierarchyIncomingCalls(ctx, req.Params())
		case protocol.MethodCallHierarchyOutgoingCalls:
			return s.handleCallHierarchyOutgoingCalls(ctx, req.Params())
		case protocol.MethodTextDocumentDocumentSymbol:
			return s.handleDocumentSymbol(ctx, req.Params())
		case protocol.MethodWorkspaceSymbol:
			return s.handleWorkspaceSymbol(ctx, req.Params())
		case protocol.MethodWorkspaceSymbolResolve:
			return s.handleWorkspaceSymbolResolve(ctx, req.Params())
		case protocol.MethodTextDocumentHover:
			return s.handleHover(ctx, req.Params())
		case protocol.MethodTextDocumentSignatureHelp:
			return s.handleSignatureHelp(ctx, req.Params())
		case protocol.MethodTextDocumentDocumentLink:
			return s.handleDocumentLink(ctx, req.Params())
		case protocol.MethodDocumentLinkResolve:
			return s.handleDocumentLinkResolve(ctx, req.Params())
		case protocol.MethodTextDocumentDocumentColor:
			return s.handleDocumentColor(ctx, req.Params())
		case protocol.MethodTextDocumentColorPresentation:
			return s.handleColorPresentation(ctx, req.Params())
		case protocol.MethodTextDocumentCodeAction:
			return s.handleCodeAction(ctx, req.Params())
		case protocol.MethodCodeActionResolve:
			return s.handleCodeActionResolve(ctx, req.Params())
		case protocol.MethodTextDocumentCodeLens:
			return s.handleCodeLens(ctx, req.Params())
		case protocol.MethodCodeLensResolve:
			return s.handleCodeLensResolve(ctx, req.Params())
		case protocol.MethodWorkspaceDidChangeWorkspaceFolders:
			return s.handleDidChangeWorkspaceFolders(ctx, req.Params())
		case protocol.MethodWorkspaceTextDocumentContent:
			return s.handleTextDocumentContent(ctx, req.Params())
		case protocol.MethodWorkspaceDidChangeConfiguration:
			return s.handleDidChangeConfiguration(ctx, req.Params())
		case protocol.MethodWorkspaceDidChangeWatchedFiles:
			return s.handleDidChangeWatchedFiles(ctx, req.Params())
		case protocol.MethodWorkspaceDidCreateFiles, protocol.MethodWorkspaceDidDeleteFiles, protocol.MethodWorkspaceDidRenameFiles:
			s.handleFileOperations(ctx, req.Method(), req.Params())

			return nil, nil
		case protocol.MethodWorkspaceWillRenameFiles:
			return s.handleWillRenameFiles(ctx, req.Params())
		case protocol.MethodWorkspaceExecuteCommand:
			return s.handleExecuteCommand(ctx, req.Params())
		default:
			return jsonrpc2.MethodNotFoundHandler(ctx, req)
		}
	}
}

func (s *Server) handleInitialize(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.InitializeParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	s.initialized = true
	s.watchedFilesDynamic = clientWatchesFiles(params.Capabilities)
	s.completionDefer = clientDefers(params.Capabilities)
	s.codeActionResolve = clientResolvesCodeActionEdits(params.Capabilities)
	s.inlayHintResolve = clientResolvesInlayHintTooltips(params.Capabilities)
	s.inlineCompletion = clientShowsInlineCompletions(params.Capabilities)
	s.refreshes = clientRefreshes(params.Capabilities)
	s.pullDiagnostics = clientPullsDiagnostics(&params.Capabilities)
	s.traceLevel.Store(traceLevelOf(params.Trace))
	s.workDoneProgress = clientShowsProgress(params.Capabilities)
	s.stubContent = clientFetchesContent(params.Capabilities)
	s.clientConfiguration = params.Capabilities.Workspace != nil && params.Capabilities.Workspace.Configuration != nil && *params.Capabilities.Workspace.Configuration
	s.completionDefaultSnippet = clientSupportsSnippetDefault(params.Capabilities)
	s.plainCompletions = clientRefusesSnippets(params.Capabilities)
	s.workspaceSymbolDefer = clientDefersWorkspaceSymbol(params.Capabilities)
	s.clientDocChanges = clientTakesDocumentChanges(params.Capabilities)
	s.clientRenamesFiles = clientRenamesFiles(params.Capabilities)

	folders, _ := params.WorkspaceFolders.Get()

	s.log.Debug("initialize params workspace folders", cflog.Int("count", len(folders)))

	for i, folder := range folders {
		s.log.Debug("workspace folder", cflog.Int("index", i), cflog.String("name", folder.Name), cflog.String("uri", string(folder.URI)))
	}

	// cfpath.FromURI rather than URI.Path(), for the same reason every other
	// inbound conversion goes through it (0.2.8, #45). Path() returns the
	// *empty string* for the non-canonical `file://C:\Users\q\proj` several
	// clients send — which would leave the roots as [""] and send every search
	// that falls back to them walking nothing — and for the canonical
	// `file:///c%3A/...` it returns `/c:/Users/q/proj`, a leading slash that is
	// not a Windows path. These roots are what searchRoots falls back to, so a
	// bad one here is a workspace-wide search covering the wrong place.
	for _, folder := range folders {
		if root, ok := s.usableWorkspaceRoot(string(folder.URI)); ok {
			s.addWorkspaceRoot(root)
		}
	}

	if len(s.editorRoots()) == 0 && params.RootURI != nil && *params.RootURI != "" { //nolint:staticcheck // rootUri is deprecated, but a client without workspaceFolders still sends only it
		if root, ok := s.usableWorkspaceRoot(string(*params.RootURI)); ok { //nolint:staticcheck // as above
			s.addWorkspaceRoot(root)
		}
	}

	// Apply this session's configuration. See configureSession for which file
	// governs and why the editor's initializationOptions are always merged.
	//
	// The condition here used to be "has this session no component resolvers
	// yet", standing in for "has it been configured". That made everything
	// else depend on an unrelated config key: adding one resolver to a working
	// .clif.json silently changed what a session did at startup, which is
	// how the completions defaults came to be dropped for some workspaces and
	// not others.
	//
	// This MUST happen before the goroutines below are spawned: applyConfig is
	// what sets s.Linting, and initLinter returns early when it reads that
	// field as false, which would leave s.linter nil and silently disable
	// diagnostics for the rest of the session. Spawning after the writes also
	// gives the goroutines a happens-before edge to them, so no locking is
	// needed for config that is only written here.
	s.editorOptions = append([]byte(nil), params.InitializationOptions...)

	// A server the supervisor restarted is given the settings the editor sent
	// after its own initialize, which configure it from the start.
	if settings, present := replayedSettings(rawParams); present {
		s.setEditorSettings(settings)
	}

	s.configureSession(config.Merge(s.editorConfig(params.InitializationOptions), parseEditorConfig(s.editorSettings)))

	// From here the client can receive window/logMessage, so the server's own
	// logs stop being indistinguishable from failures in its Output panel.
	// Attached after configureSession and before anything is logged about the
	// session, so the first line a reader sees is the one below.
	s.attachLogSink()

	s.safeGo("indexWorkspace", func() {
		s.indexWorkspaceInitial()

		// What the first document opened would otherwise wait for.
		if !s.closed.Load() {
			s.getResolver().PrepareDI()
		}
	})
	s.safeGo("initLinter", s.initLinter)

	// The switches as resolved, not as written: a feature that looks off in the
	// config and on in the server is otherwise invisible until someone times a
	// request and disbelieves the answer.
	s.log.Info("features resolved",
		cflog.Bool("routes", s.Features.Routes),
		cflog.Bool("variableDefinitions", s.Features.VariableDefinitions),
		cflog.Bool("documentHighlight", s.Features.DocumentHighlight),
		cflog.Bool("folding", s.Features.Folding),
		cflog.Bool("typeDefinition", s.Features.TypeDefinition),
		cflog.Bool("structureDiagnostics", s.Features.StructureDiagnostics),
		cflog.Bool("routeDiagnostics", s.Features.RouteDiagnostics),
		cflog.Bool("inlayHints", s.Features.InlayHints),
		cflog.Bool("rename", s.Features.Rename),
		cflog.Bool("semanticTokens", s.Features.SemanticTokens),
		cflog.Bool("inlineCompletion", s.Features.InlineCompletion),
		cflog.Bool("watchedFiles", s.Features.WatchedFiles),
		cflog.Bool("rangeFormatting", s.Features.RangeFormatting),
		cflog.Bool("routesConfigured", s.Routes.Enabled()))

	s.log.Info("CFML LSP initialized", cflog.Strings("workspaceRoots", s.editorRoots()))

	serverInfo := protocol.ServerInfo{Name: "clif"}
	if s.Version != "" {
		serverInfo.Version = optStr(s.Version)
	}

	return protocol.InitializeResult{
		Capabilities: s.capabilities(),
		ServerInfo:   serverInfo,
	}, nil
}

// clientWatchesFiles reports whether the client will accept a
// workspace/didChangeWatchedFiles registration. There is no static way to ask
// for file watching — the protocol only offers dynamic registration — so a
// client that does not advertise it cannot be watched at all.
// clientTakesDocumentChanges reports whether the client said it applies a
// WorkspaceEdit's versioned documentChanges.
func clientTakesDocumentChanges(caps protocol.ClientCapabilities) bool {
	w := caps.Workspace
	if w == nil || w.WorkspaceEdit == nil || w.WorkspaceEdit.DocumentChanges == nil {
		return false
	}

	return *w.WorkspaceEdit.DocumentChanges
}

func clientRenamesFiles(caps protocol.ClientCapabilities) bool {
	w := caps.Workspace

	return w != nil && w.WorkspaceEdit != nil && slices.Contains(w.WorkspaceEdit.ResourceOperations, protocol.ResourceOperationKindRename)
}

func clientWatchesFiles(caps protocol.ClientCapabilities) bool {
	w := caps.Workspace
	if w == nil || w.DidChangeWatchedFiles == nil {
		return false
	}

	return w.DidChangeWatchedFiles.DynamicRegistration != nil && *w.DidChangeWatchedFiles.DynamicRegistration
}

func (s *Server) handleInitialized(_ context.Context) (any, error) {
	s.clientReady.Store(true)

	// The editor's settings, for one that gives them only when asked.
	if s.clientConfiguration {
		s.safeGo("pullSettings", func() { s.pullSettings(context.Background()) })
	}

	// Known issues are published whether or not files are watched: watching
	// only decides whether an edit to the file is picked up without a restart.
	if len(s.KnownIssues) > 0 {
		s.safeGo("loadKnownIssues", func() { s.loadKnownIssues(context.Background()) })
	}

	if !s.Features.WatchedFiles {
		s.log.Info("file watching disabled by config; the index will not track on-disk changes")

		return nil, nil
	}

	if !s.watchedFilesDynamic {
		// Not an error, but worth saying once: this session's index is a
		// startup snapshot, and only clif.reindex will refresh it.
		s.log.Info("client does not support file watching; index will not track on-disk changes")

		return nil, nil
	}

	// registerCapability is a request, so it waits for the client to answer.
	// This handler serves a notification on the read loop, which must not
	// block; and the request context is recycled once the handler returns, so
	// the call carries its own.
	s.safeGo("registerFileWatchers", func() { s.registerFileWatchers(context.Background()) })

	return nil, nil
}

func (s *Server) handleDidOpen(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DidOpenTextDocumentParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	// A framework stub the editor opened by its clif-stub URI is read-only
	// text the server already holds: indexing it as a document would put a
	// second copy of the framework in the index.
	if !cfpath.IsCFMLFile(string(docURI)) || frameworkapi.IsContentURI(string(docURI)) || s.isMaterializedStubURI(docURI) {
		return nil, nil
	}

	// Scheduled when the lock is released: scheduling takes the server's lock,
	// which an open has no need to hold the document's for.
	defer s.scheduleStructureDiagnostics(docURI)
	defer s.scheduleRouteDiagnostics(docURI)
	defer s.scheduleLiveLint(docURI)

	defer s.lockDoc(docURI)()

	// A file created since the workspace was read, opened before the watcher
	// says so: an open component may have looked for it and remembered that it
	// is not there.
	if file := fileuri.Path(docURI); s.peekResolver() != nil && !s.index.HasFile(docURI) && !s.knownSource(file) {
		s.invalidateSourceFile(file)
	}

	// Lines end at a bare \r too, as the editor counts them; a document that
	// ends its lines that way alone gets them back in formatting edits.
	text := lex.NormalizeLineBreaks(params.TextDocument.Text)
	s.setCROnly(docURI, lex.CROnly(params.TextDocument.Text))

	s.setDocument(docURI, text)
	s.setDocVersion(docURI, params.TextDocument.Version)
	s.diagnosticsOpened(context.Background(), docURI)

	pr := s.parseContent(docURI, text)
	s.log.Debug("document opened: parse result",
		cflog.String("uri", string(docURI)),
		cflog.Int("funcs", len(pr.Funcs)),
		cflog.Int("refs", len(pr.ComponentRefs)),
		cflog.Int("resolvers", len(pr.Resolvers)))

	for i := range pr.ComponentRefs {
		ref := &pr.ComponentRefs[i]

		s.log.Debug("document opened: ref", cflog.String("var", ref.Variable), cflog.String("component", ref.Component))
	}

	s.mu.Lock()
	s.parseResults[docURI] = pr
	s.mu.Unlock()

	s.reindexFromParseResult(docURI, pr)

	s.safeGo("rebuildFileCompletionCacheFromPR", func() {
		defer s.lockDoc(docURI)()

		if _, open := s.getDocument(docURI); !open {
			return
		}

		s.rebuildFileCompletionCacheFromPR(docURI, pr)
	})
	s.log.Debug("document opened", cflog.String("uri", string(docURI)))

	return nil, nil
}

func (s *Server) handleDidChange(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DidChangeTextDocumentParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	if len(params.ContentChanges) == 0 {
		return nil, nil
	}

	if !cfpath.IsCFMLFile(string(docURI)) {
		return nil, nil
	}

	// The structure is checked once the document has been left alone a moment,
	// whichever way this change is applied. Registered first, so that it runs
	// last, after the document's lock is released: scheduling takes the
	// server's lock, which a keystroke has no need to hold the document's for.
	defer s.scheduleStructureDiagnostics(docURI)
	defer s.scheduleRouteDiagnostics(docURI)
	defer s.scheduleLiveLint(docURI)

	// Not lockDoc: that would run the reparse deferred by the last keystroke
	// before this one, which is the cost deferring exists to avoid.
	defer s.lockDocOnly(docURI)()

	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	content, ok := s.getDocument(docURI)
	if !ok {
		return nil, nil
	}

	s.setDocVersion(docURI, params.TextDocument.Version)

	changeCount := s.noteChange(docURI, time.Now())

	// A burst of edits inside a function stays incremental: each costs a few
	// milliseconds that way, and the burst path's deferred reparse of the
	// whole file is what the next request then waited for — ~220ms on a
	// 65,000-line component, every sixth keystroke of a held-down key. The
	// burst path remains for everything else, and for a notification of
	// more than 50 changes, which ApplyEdits streams in one pass.
	rapidChanges := len(params.ContentChanges) > 50 ||
		changeCount > 5 && !s.editsInPlace(docURI, pr, params.ContentChanges)

	totalBytes := 0

	for _, c := range params.ContentChanges {
		_, text, _ := changeRangeAndText(c)
		totalBytes += len(text)
	}

	s.log.Debug("didChange",
		cflog.String("uri", string(docURI)),
		cflog.Int("changeCount", changeCount),
		cflog.Int("edits", len(params.ContentChanges)),
		cflog.Int("bytes", totalBytes),
	)

	if rapidChanges {
		// Too many changes in quick succession — just apply text and defer reindex.
		content = applyContentChanges(content, params.ContentChanges)

		s.setDocument(docURI, content)

		s.scheduleReparse(docURI)

		return nil, nil
	}

	// A parse already lagging (a deferred reparse not yet run) must not be
	// edited incrementally: its scopes are out of step with the positions in
	// these changes. The text is applied and the reparse stays deferred.
	content, deferred, kind := applyChanges(content, pr, params.ContentChanges, pr != nil && s.reparseIsPending(docURI))

	s.setDocument(docURI, content)

	if deferred {
		s.scheduleReparse(docURI)

		return nil, nil
	}

	if pr == nil {
		// No cached parse result — fall back to full parse
		s.reparseDocument(docURI, content)

		return nil, nil
	}

	s.afterEdit(docURI, pr, kind, params.ContentChanges)

	return nil, nil
}

// applyChanges applies changes to content, editing the parse in place for as
// long as each one is inside a function body. An edit outside one, or a parse
// already lagging (deferred), applies the rest as text alone and reports
// deferred, for the caller to schedule the reparse. kind is the most any of them
// did to the parse.
func applyChanges(content string, pr *parser.ParseResult, changes []protocol.TextDocumentContentChangeEvent, deferred bool) (out string, isDeferred bool, kind parser.EditKind) {
	for i, change := range changes {
		r, text, isFull := changeRangeAndText(change)

		// An edit outside a function body would reparse the whole file's
		// signatures here, inline; defer it (see scheduleReparse). Changes
		// before this one were inside functions and are already applied.
		if !deferred && pr != nil && (isFull || !pr.EditInFunction(int(r.Start.Line), int(r.End.Line), int(r.Start.Character))) {
			deferred = true
		}

		if deferred {
			content = applyContentChanges(content, changes[i:])

			break
		}

		if isFull {
			// Full document replacement
			content = text
			if pr != nil {
				pr.ApplyFullReplace(content)

				kind = parser.EditFull
			}
		} else {
			content = applyEdit(content, r, text)

			if pr != nil {
				// The edited text is handed over rather than rebuilt: one copy
				// of the document per keystroke instead of two.
				kind = max(kind, pr.ApplyEditResult(
					int(r.Start.Line), int(r.Start.Character),
					int(r.End.Line), int(r.End.Character),
					text, content,
				))
			}
		}
	}

	return content, deferred, kind
}

// afterEdit brings the server's views of docURI up to an incremental edit
// that has been applied to its parse.
func (s *Server) afterEdit(docURI uri.URI, pr *parser.ParseResult, kind parser.EditKind, changes []protocol.TextDocumentContentChangeEvent) {
	switch kind {
	case parser.EditGlobal, parser.EditFull:
		// Signatures changed: update the index
		s.reindexFromParseResult(docURI, pr)
	case parser.EditInFunc:
		// Two windows on one project share the index. When both have the file
		// open, saving in one makes the other's editor send the same edit, and
		// moving the entries for it again left them wrong in both for good.
		if s.index.WrittenByOther(docURI, s.session) {
			s.scheduleReparse(docURI)

			return
		}

		// Only function body changed — shift index lines
		s.shiftIndex(docURI, changes)

		s.scheduleCatchUp(docURI)
	}
}

// noteChange counts a change to docURI made at now in the current burst: the
// count restarts when more than the window (200ms) has passed since the burst
// began, and the result is the number of changes in it, this one included.
func (s *Server) noteChange(docURI uri.URI, now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ws, ok := s.changeWindowStart[docURI]; !ok || now.Sub(ws) > 200*time.Millisecond {
		s.changeWindowStart[docURI] = now
		s.changeCount[docURI] = 0
	}

	s.changeCount[docURI]++
	s.editedDocs[docURI] = true

	return s.changeCount[docURI]
}

// shiftIndex moves docURI's index entries for changes, all inside functions, one
// change at a time as the parse was: each is placed in the text the ones before
// it left. Moved by their total from the last one's line, the functions between
// two cursors that each added a line were off by the others' lines.
func (s *Server) shiftIndex(docURI uri.URI, changes []protocol.TextDocumentContentChangeEvent) {
	for _, change := range changes {
		r, text, _ := changeRangeAndText(change)

		if delta := strings.Count(text, "\n") - (int(r.End.Line) - int(r.Start.Line)); delta != 0 {
			s.index.ShiftLines(docURI, int(r.Start.Line), delta)
		}
	}
}

// editsInPlace reports whether changes can be applied to pr incrementally: a
// parse that is not lagging its text, and a first change that is a partial
// edit inside a function. handleDidChange checks each later change as it
// applies it and defers from the first that is not.
func (s *Server) editsInPlace(docURI uri.URI, pr *parser.ParseResult, changes []protocol.TextDocumentContentChangeEvent) bool {
	if pr == nil || len(changes) == 0 || s.reparseIsPending(docURI) {
		return false
	}

	r, _, isFull := changeRangeAndText(changes[0])

	return !isFull && pr.EditInFunction(int(r.Start.Line), int(r.End.Line), int(r.Start.Character))
}

// applyEdit replaces the text in the given range with newText.
func applyEdit(content string, r protocol.Range, newText string) string {
	return parser.ApplyEdit(content, int(r.Start.Line), int(r.Start.Character), int(r.End.Line), int(r.End.Character), newText)
}

// applyContentChanges is lspdoc.ApplyChanges, which the supervisor in front of
// the server shares, so the two agree on every open document's text.
func applyContentChanges(content string, changes []protocol.TextDocumentContentChangeEvent) string {
	return lspdoc.ApplyChanges(content, changes)
}

func (s *Server) handleDidClose(ctx context.Context, rawParams []byte) (any, error) {
	var params protocol.DidCloseTextDocumentParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	// lockDocOnly: a deferred reparse of a document being closed is wasted.
	defer s.lockDocOnly(docURI)()

	text, wasOpen := s.getDocument(docURI)

	s.removeDocument(docURI)

	// The completion cache goes with the document.
	//
	// It was the one per-file structure didClose left behind, and it is the
	// largest: an entry per function scope, each holding the completion items
	// for that scope. Nothing invalidated it but a watched-file change, so a
	// daemon that outlives many editor sessions accumulated one for every file
	// any of them had ever opened. Reopening the file rebuilds it; keeping it
	// for a buffer nobody has costs memory for as long as the daemon runs.
	s.compCache.Invalidate(docURI)

	s.mu.Lock()
	delete(s.parseResults, docURI)
	delete(s.writtenSums, docURI)
	delete(s.semTokenResults, docURI)
	delete(s.changeCount, docURI)
	delete(s.changeWindowStart, docURI)
	delete(s.reparsePending, docURI)

	edited := s.editedDocs[docURI]
	delete(s.editedDocs, docURI)

	// Both timers reach for this document's ParseResult, which is about to stop
	// existing. Stopping them is also the only thing that bounds these maps: a
	// long session that opens and closes many files otherwise keeps a timer and
	// a mutex per file it has ever seen.
	for _, timers := range []map[uri.URI]*time.Timer{s.reindexTimers, s.lintTimers} {
		if t, ok := timers[docURI]; ok {
			t.Stop()
			delete(timers, docURI)
		}
	}

	if scan, ok := s.lintCancels[docURI]; ok {
		scan.cancel()
		delete(s.lintCancels, docURI)
	}

	delete(s.lintedAt, docURI)

	if strings.HasPrefix(s.lastResolveKey, string(docURI)+":") {
		s.lastResolveKey = ""
		s.lastResolveDef = nil
	}

	if s.lastCalled.docURI == docURI {
		s.lastCalled = calledParse{}
	}

	for i := range s.lastFinished {
		if s.lastFinished[i].docURI == docURI {
			s.lastFinished[i] = calledParse{}
		}
	}

	s.mu.Unlock()

	// s.docLocks deliberately keeps its entry. Stop() reports false for a timer
	// whose goroutine has already started, and that goroutine is by then
	// holding or waiting on this document's mutex; dropping the entry would let
	// a later didOpen mint a fresh mutex and run alongside it, which is the
	// exact race the lock exists to prevent. One sync.Mutex per file the
	// session has opened is the cheaper side of that trade.
	s.log.Debug("document closed", cflog.String("uri", string(docURI)))

	s.mu.Lock()
	delete(s.lifecycleCache, docURI)
	delete(s.inheritedCache, docURI)
	delete(s.usageCache, docURI)
	delete(s.docVersions, docURI)
	s.mu.Unlock()

	// Clear the document's own diagnostics on close. A known issue is about the
	// file, not the buffer, and stays — unless its source is open-only.
	s.diagnosticsClosed(docURI)
	s.storeDiagnostics(docURI, sourceLint, nil)
	s.cancelStructureDiagnostics(ctx, docURI)
	s.cancelRouteDiagnostics(ctx, docURI)
	s.setDiagnostics(ctx, docURI, sourceParse, nil)

	// Off the read goroutine: it waits for this handler's hold of the document.
	if wasOpen {
		s.safeGo("restoreFromDisk", func() { s.restoreFromDisk(docURI, text, edited) })
	}

	return nil, nil
}

// restoreFromDisk indexes a document that is no longer open from its file when
// the index may hold text that was never saved: closing without saving left
// completion and go-to-definition answering from the discarded edits, in every
// session sharing the index, until something else wrote the file. text is the
// buffer as it was closed, and edited whether it changed while it was open: a
// buffer edited back to the file's text can still have indexed an edit between.
func (s *Server) restoreFromDisk(docURI uri.URI, text string, edited bool) {
	if !cfpath.IsCFMLFile(string(docURI)) {
		return
	}

	defer s.lockDocOnly(docURI)()

	if _, open := s.getDocument(docURI); open {
		return
	}

	path := cfpath.FromURI(string(docURI))
	stamp := s.diskStamp(path)

	content, err := s.readDiskFile(path)
	if err != nil {
		s.removeWatchedFile(docURI)

		return
	}

	if !edited && lex.NormalizeLineBreaks(content) == text {
		return
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		s.removeWatchedFile(docURI)

		return
	}

	// Outside the workspace, as reindexFromParseResult does: it adds no entity.
	if len(s.WorkspaceFolders) > 0 && !s.isIncludedPath(string(docURI)) {
		s.reindexFromParseResult(docURI, s.parseContent(docURI, content))
	} else {
		s.applyIndexResult(docURI, s.parseContentForIndex(docURI, content), stamp)
	}

	s.restoredFiles.Add(1)
	s.dropFileCaches(docURI)
}

func (s *Server) handleDidSave(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DidSaveTextDocumentParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI
	filePath := fileuri.Path(docURI)

	// Saving aligns disk with the buffer, so closing without further edits does
	// not need to re-read and re-parse the file in restoreFromDisk.
	s.mu.Lock()
	delete(s.editedDocs, docURI)
	s.mu.Unlock()

	if s.sharedIndex && cfpath.IsCFMLFile(filePath) {
		if stamp := s.diskStamp(filePath); stamp != (index.DiskStamp{}) {
			s.index.SetDiskStamp(docURI, stamp)
		}
	}

	s.invalidateSourceFileOnSave(filePath)

	// A saved file's known issues are anchored again, since an edit above one
	// moves the line it is on.
	if s.hasKnownIssues(docURI) {
		s.safeGo("loadKnownIssues", func() { s.loadKnownIssues(context.Background()) })
	}

	if cfpath.IsCFMLFile(filePath) {
		s.restoreOpenDocument(docURI)

		// Other open documents' hints, tokens, lenses and diagnostics may read
		// what the saved file declares. Before this file's own lint pass, which
		// then counts as made since the change.
		s.scheduleRefresh()

		// runDiagnostics outlives this handler, so it must not carry the
		// request-scoped ctx: jsonrpc2 pools/resets incoming request contexts
		// once the handler returns, and using the stale context afterward
		// panics ("cannot create context from nil parent").
		s.safeGo("runDiagnostics", func() { s.runDiagnostics(context.Background(), docURI) })
		s.safeGo("rebuildFileCompletionCache", func() { s.rebuildFileCompletionCache(docURI) })
	}

	return nil, nil
}

// liveLintDebounce delays native on-type linting so a burst of keystrokes
// collapses into one sub-millisecond in-memory lint pass.
const liveLintDebounce = 250 * time.Millisecond

// scheduleLiveLint schedules a debounced in-memory lint pass for docURI when
// linting is on.
func (s *Server) scheduleLiveLint(docURI uri.URI) {
	// Under the lock: reloadLintConfig rewrites these settings.
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.Linting || s.linter == nil || s.conn == nil {
		return
	}

	if t, ok := s.lintTimers[docURI]; ok {
		t.Stop()
	}

	var timer *time.Timer

	timer = time.AfterFunc(liveLintDebounce, func() {
		s.mu.Lock()
		if s.lintTimers[docURI] == timer {
			delete(s.lintTimers, docURI)
		}

		_, open := s.documents[docURI]
		closed := s.closed.Load()
		s.mu.Unlock()

		if !open || closed {
			return
		}

		s.safeGo("liveLint", func() {
			if _, stillOpen := s.getDocument(docURI); !stillOpen {
				return
			}

			s.runDiagnostics(context.Background(), docURI)
		})
	})

	s.lintTimers[docURI] = timer
}

// lintScan is one lint pass's entry in lintCancels.
type lintScan struct{ cancel context.CancelFunc }

// beginLintScan cancels the pass in flight for docURI, if any, and registers a
// new one, returning its context and the func that ends it. The end removes
// the entry only while it is still this pass's: a cancelled pass can finish
// after its successor began, and removing the successor's entry left the pass
// after that unable to cancel it, so a stale pass could publish its
// diagnostics over newer ones.
func (s *Server) beginLintScan(ctx context.Context, docURI uri.URI) (context.Context, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if prev, ok := s.lintCancels[docURI]; ok {
		prev.cancel()
	}

	scanCtx, cancel := context.WithCancel(ctx)
	mine := &lintScan{cancel: cancel}
	s.lintCancels[docURI] = mine
	s.lintedAt[docURI] = s.sourceChanges.Load()

	return scanCtx, func() {
		s.mu.Lock()
		if s.lintCancels[docURI] == mine {
			delete(s.lintCancels, docURI)
		}
		s.mu.Unlock()

		cancel()
	}
}

func (s *Server) runDiagnostics(ctx context.Context, docURI uri.URI) {
	// initLinter publishes s.linter from its own goroutine under s.mu, so this
	// read has to take the lock too.
	s.mu.RLock()
	linter := s.linter
	s.mu.RUnlock()

	if linter == nil || s.conn == nil {
		s.log.Debug("lint diagnostics skipped", cflog.String("reason", "linter not available (linting disabled or linter not found)"))

		return
	}

	scanCtx, finish := s.beginLintScan(ctx, docURI)
	defer finish()

	filePath := fileuri.Path(docURI)

	s.warnIncludesShadow(ctx, filePath)

	var (
		diags []protocol.Diagnostic
		err   error
	)

	if content, open := s.getDocument(docURI); open {
		diags, err = linter.ScanContent(scanCtx, filePath, []byte(content))
	} else {
		diags, err = linter.Scan(scanCtx, filePath)
	}

	if scanCtx.Err() != nil {
		s.log.Debug("lint scan cancelled", cflog.String("file", filePath))

		return
	}

	if err != nil {
		s.log.Warn("lint scan failed", cflog.String("file", filePath), cflog.Err(err))

		return
	}

	if diags == nil {
		diags = []protocol.Diagnostic{}
	}

	s.log.Info("lint scan complete", cflog.String("file", filePath), cflog.Int("issues", len(diags)))

	s.diagnosticsRan(docURI, sourceLint)
	s.setDiagnostics(ctx, docURI, sourceLint, diags)
}

// reparseDocument parses content, the open document's text, and replaces its
// parse and index entry. The caller holds the document's lock.
func (s *Server) reparseDocument(docURI uri.URI, content string) {
	pr := s.parseContent(docURI, content)

	s.mu.Lock()
	s.parseResults[docURI] = pr
	s.mu.Unlock()

	s.reindexFromParseResult(docURI, pr)
}

// reparseOpenDocuments parses and indexes every open document again, and
// rebuilds its completion list. The workspace index leaves them out, so nothing
// else would until they are edited.
func (s *Server) reparseOpenDocuments() {
	s.mu.RLock()
	open := slices.Collect(maps.Keys(s.documents))
	s.mu.RUnlock()

	for _, docURI := range open {
		func() {
			defer s.lockDoc(docURI)()

			if content, stillOpen := s.getDocument(docURI); stillOpen {
				s.reparseDocument(docURI, content)
				s.rebuildFileCompletionCacheFromPR(docURI, s.parseResultOf(docURI))
			}
		}()
	}
}

// restoreOpenDocument indexes an open document again when a deletion of its
// file took it out of the index and the file is back: saved from the buffer,
// or written again by a branch switched away from and back to. Nothing else
// would until an edit, and its functions were not found meanwhile.
func (s *Server) restoreOpenDocument(docURI uri.URI) {
	defer s.lockDoc(docURI)()

	if content, open := s.getDocument(docURI); open && !s.index.HasFile(docURI) {
		s.reparseDocument(docURI, content)
	}
}

// reindexFromParseResult updates the index using an existing ParseResult, and
// parses it again when the component now extends another: a parse types what an
// inherited function returns by the base the index has for the file, which was
// the one before the edit. The types stayed the old base's until the next edit.
func (s *Server) reindexFromParseResult(docURI uri.URI, pr *parser.ParseResult) {
	if !cfpath.IsCFMLFile(string(docURI)) {
		return
	}

	was, _ := s.index.ExtendsForFile(docURI)
	s.indexParseResult(docURI, pr)

	if !strings.EqualFold(was, pr.Extends) {
		pr.ApplyFullReplace(pr.Content)
		s.indexParseResult(docURI, pr)
	}
}

func (s *Server) indexParseResult(docURI uri.URI, pr *parser.ParseResult) {
	// The entity by the index's own rule. A component outside the workspace,
	// which the workspace walk does not index either, adds none (an open file from
	// another project would otherwise name entities for every client), but
	// one the resolver registered follows the buffer.
	//
	// Written in one step, extends and delegates included: a re-index forgets
	// both, and the resolver's answer to a forgotten one is to read the file
	// from disk and parse it, the saved text rather than the buffer, and on a
	// 65,000-line component twice per keystroke. The document's own full parse
	// already holds them.
	s.index.IndexParsedFile(docURI, index.ParsedFile{
		PR:             pr,
		Writer:         s.session,
		DelegatesKnown: true,
		EntityIfRead:   cfpath.IsCFCFile(string(docURI)) && len(s.WorkspaceFolders) > 0 && !s.isIncludedPath(string(docURI)),
	})
}

// resolverRefs scans content for assignments whose RHS matches a component resolver.
func (s *Server) handleDidChangeWorkspaceFolders(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.DidChangeWorkspaceFoldersParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	rootsBefore := s.searchRoots()

	for _, removed := range params.Event.Removed {
		s.removeWorkspaceRoot(cfpath.FromURI(string(removed.URI)))
		s.log.Info("workspace folder removed", cflog.String("uri", string(removed.URI)))
	}

	var addedRoots []string

	for _, added := range params.Event.Added {
		root, ok := s.usableWorkspaceRoot(string(added.URI))
		if !ok {
			continue
		}

		s.addWorkspaceRoot(root)
		addedRoots = append(addedRoots, root)

		s.log.Info("workspace folder added", cflog.String("uri", string(added.URI)))
	}

	if len(params.Event.Removed) > 0 {
		// Files can still belong to another editor root or to a configured
		// root after the client changes its workspace folders.
		roots := append(s.editorRoots(), s.WorkspaceFolders...)
		retained := make([]uri.URI, 0, len(roots))

		for _, root := range roots {
			retained = append(retained, cfpath.ToURI(root))
		}

		for _, removed := range params.Event.Removed {
			s.index.RemoveFilesUnder(string(removed.URI), retained...)
		}
	}

	if !slices.Equal(rootsBefore, s.searchRoots()) {
		s.invalidateResolver()
	}

	for _, root := range addedRoots {
		s.indexRoot(root)
	}

	return nil, nil
}

// recoverPanic, deferred, records a panic on a goroutine the request handler's
// recovery does not cover, such as a timer's.
func (s *Server) recoverPanic(label string) {
	if r := recover(); r != nil {
		cflog.Recovered(s.log, "goroutine panic", r, cflog.String("label", label))
	}
}

// safeGo runs fn in a goroutine with panic recovery.
func (s *Server) safeGo(label string, fn func()) {
	go s.recovering(label, fn)
}

// recovering runs fn, logging a panic in it rather than ending the server. A
// goroutine started inside a safeGo needs its own: the outer recover does not
// reach it.
func (s *Server) recovering(label string, fn func()) {
	cflog.Guard(s.log, "goroutine panic", fn, cflog.String("label", label))
}

// fileToPackage converts a file path to a CFML dot-path relative to workspace.
func (s *Server) fileToPackage(filePath string) string {
	if path, ok := s.fileToPackageIn(filePath); ok {
		return path
	}

	base := filepath.Base(filePath)

	return strings.TrimSuffix(base, filepath.Ext(base))
}

// fileToPackageIn is the dot-path of filePath under a search root, and false
// when it is under none, where it has no path that names it.
func (s *Server) fileToPackageIn(filePath string) (string, bool) {
	for _, root := range s.searchRoots() {
		if rel, ok := cfpath.Under(filePath, root); ok {
			rel = strings.TrimSuffix(rel, filepath.Ext(rel))

			return strings.ReplaceAll(rel, "/", "."), true
		}
	}

	return "", false
}

// setDocVersion records the version the client gave docURI.
func (s *Server) setDocVersion(docURI uri.URI, version int32) {
	s.mu.Lock()
	s.docVersions[docURI] = version
	s.mu.Unlock()
}
