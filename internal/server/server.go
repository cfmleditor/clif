// Package server implements the CFML Language Server Protocol handler.
package server

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cfmleditor/clif/internal/cache"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/lint"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/route"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// Server implements the CFML Language Server Protocol handler.
type Server struct {
	// The configuration, as config.Resolved reads it: mappings, resolvers, bean
	// paths, frameworks, formatting, features, linting and the rest. It is
	// embedded so the server holds the one definition of what a config key
	// is; the same fields were declared here a third time.
	config.Resolved

	conn        jsonrpc2.Conn
	log         cflog.Logger
	initialized bool
	// watchedFilesDynamic records whether the client accepted, at initialize,
	// that it can be asked to watch files. Written by handleInitialize and read
	// by handleInitialized, which the protocol orders strictly after it on the
	// same read loop — the same happens-before `initialized` above relies on.
	watchedFilesDynamic bool
	// completionDefer is which completion item fields the client said at
	// initialize it will resolve lazily. The built-in and member-function
	// items leave those out, and completionItem/resolve fills them in. See
	// completion_resolve.go.
	completionDefer completionDefer
	// codeActionResolve is true when the client said at initialize it
	// resolves a code action's edit lazily: refactor actions are sent without
	// theirs, and codeAction/resolve makes it. See codeaction_resolve.go.
	codeActionResolve bool
	// inlayHintResolve is true when the client said it resolves an inlay
	// hint's tooltip lazily: parameter hints are sent without theirs, and
	// inlayHint/resolve makes it. See inlay_hint_resolve.go.
	inlayHintResolve bool
	// inlineCompletion: the client takes textDocument/inlineCompletion.
	inlineCompletion bool
	// completionDefaultSnippet is true when the client advertised
	// completionList.itemDefaults containing "insertTextFormat" at initialize,
	// so built-in snippet completions hoist insertTextFormat into itemDefaults.
	completionDefaultSnippet bool
	// plainCompletions is true when the client lists what it does with
	// completions and snippets are not among it: it would insert a snippet's
	// `${1:value}` as written.
	plainCompletions bool
	// workspaceSymbolDefer is true when the client advertised resolveSupport
	// for location.range at initialize, so workspace/symbol omits per-symbol
	// ranges and workspaceSymbol/resolve fills them in on selection.
	workspaceSymbolDefer bool
	Version              string
	FS                   vfs.FS // filesystem abstraction for portability
	// RequestRestart asks the process to end this server so that a new one,
	// started by the supervisor, reads the configuration afresh
	// (config_reload.go). It reports false when that cannot be done (no
	// supervisor, or a daemon other editors are connected to). Nil for none.
	RequestRestart func() bool
	// OnExit ends the session once the client has sent `exit`, with the code
	// the protocol gives the process: 0 after a shutdown request, 1 without
	// one. The server cannot end it itself: what ends it is the process in
	// standalone, one editor's connection in a daemon, and stdin may be a
	// pipe that closing it does not wake. Nil leaves the session to end when
	// the client closes the stream, as it did before.
	OnExit func(code int)
	// focus is where the editor's cursor last was, for a command a picker
	// sends with no arguments (focus.go).
	focus editorFocus

	// shutdownRequested records a shutdown request, for exit's code.
	shutdownRequested atomic.Bool
	// exited and exitCode record the client's exit and its code. Set on the
	// read loop, so before the end of the stream can be read.
	exited   atomic.Bool
	exitCode atomic.Int32
	// workspaceIndexed is set once indexWorkspace has indexed the workspace:
	// the lint rule UNRESOLVED reports nothing before then, when every call
	// into a component not yet indexed would read as unresolved.
	workspaceIndexed atomic.Bool
	// clientReady is set when the client says it is initialized: refreshes
	// and progress, which are requests to it, wait for that.
	clientReady atomic.Bool
	// refreshes is which workspace refresh requests the client takes, and
	// refresh the timer that sends them (refresh.go).
	refreshes refreshSupport
	refresh   refresher
	// pullDiagnostics is set when the client pulls diagnostics and takes the
	// refresh that asks it to pull again: the session then pushes none (see
	// pull_diagnostics.go). diagRefresh debounces that refresh.
	pullDiagnostics bool
	diagRefresh     refresher
	// workDoneProgress is true when the client takes progress the server
	// starts, and progressSeq numbers its tokens (progress.go).
	workDoneProgress bool
	progressSeq      atomic.Uint64
	// progressCancels holds, by token, what the cancel button of a running
	// cancellable progress stops (window/workDoneProgress/cancel).
	progressCancels sync.Map // protocol.String -> context.CancelFunc
	// traceLevel is the editor's trace setting (editor_trace.go).
	traceLevel atomic.Int32

	mu        sync.RWMutex
	documents map[uri.URI]string
	// semTokenResults is the semantic tokens last sent in full for each open
	// document, under the result id the editor sends back to ask for the
	// difference (semantic_tokens_delta.go).
	semTokenResults map[uri.URI]semTokenResult
	semTokenSeq     uint64
	// crOnlyDocs is the open documents that ended their lines with a bare
	// carriage return alone (setCROnly).
	crOnlyDocs map[uri.URI]bool
	// rootsMu guards workspaceRoots, and only that. It is deliberately not
	// s.mu: the roots are read through searchRoots, which is reached from
	// getResolver and so from most of the server, and nesting those reads
	// inside the main lock would put an ordering constraint on almost every
	// path. Nothing taken while holding rootsMu takes another lock, so it
	// cannot participate in a cycle.
	rootsMu        sync.RWMutex
	workspaceRoots []string

	// diag holds every diagnostic this session has published, per file and
	// source; see diagnostics.go.
	diag                  diagnosticStore
	exporting             sync.Map                           // report kinds with an export running (see handleExport)
	resolverMu            sync.Mutex                         // guards resolver, cachedResolvers, cachedResolverSet
	routeMu               sync.Mutex                         // guards cachedRoutes
	cachedRoutes          *route.Resolver                    // memoised; dropped by invalidateRoutes
	settingsMu            sync.Mutex                         // guards cachedSettings
	cachedSettings        map[string]*frameworkSettingsIndex // by application (settingsApplication); dropped by invalidateFrameworkSettings
	settingsEpoch         uint64                             // moves each time cachedSettings is dropped
	routeScanKey          string                             // content hash the scan below was taken from
	routeScanRefs         []route.Ref                        // memoised whole-document scan; see routeLinks
	cachedResolvers       []parser.Resolver                  // cached parser.Resolver slice
	cachedResolverSet     *parser.ResolverSet                // pre-grouped for fast matching
	resolversBuilt        bool                               // buildResolvers has run since the last invalidation, even if it found no rules
	ConfigPath            string                             // the .clif.json the daemon configured this session from, if any
	changeCount           map[uri.URI]int                    // rapid change counter per file
	editedDocs            map[uri.URI]bool                   // open documents changed since they were opened; see restoreFromDisk
	changeWindowStart     map[uri.URI]time.Time              // start of current rapid-change window
	mappingJSONFiles      map[string]bool
	mappingJSONDirs       map[string]bool
	indexedRules          []rule // the rules the workspace was last indexed with
	discoveryDependencies *resolve.DiscoveryDependencies
	beansResolver         *resolve.Resolver // resolver whose bean roots the index contains
	beansMu               sync.Mutex        // held while the bean map is built; taken before mu
	index                 *index.Index
	session               uint64 // this session's name in an index others share
	sharedIndex           bool   // true when index is shared across daemon sessions
	indexing              atomic.Bool
	reindexAgain          atomic.Bool // a re-index was asked for while one was running
	watchedMu             sync.Mutex  // serializes applyWatchedFileChanges bursts
	resolver              *resolve.Resolver
	// inferArgsFiles are the workspace's CFML files, recorded once indexing
	// completes: the places an untyped argument's callers are searched for
	// (resolve.Resolver.InferArgsFiles). Guarded by resolverMu; nil until then.
	inferArgsFiles []string
	// inferArgsKnown holds inferArgsFiles' paths, so a file created since is
	// added to it once (callerFileChanged). Guarded by resolverMu.
	inferArgsKnown map[string]bool
	linter         *lint.NativeRunner
	// lintConfigPath is the config file that governs this session, and
	// editorLinting the linting block the editor sent: what reloadLintConfig
	// re-reads and re-merges when that file changes.
	lintConfigPath string
	editorLinting  *config.Linting
	// editorOptions is the initializationOptions the editor sent, as sent,
	// and configKey the session's configuration without its linting block,
	// as applied: what reloadConfig compares a changed config file with.
	editorOptions []byte
	configKey     string
	// editorSettings is the clif settings the editor last sent in
	// workspace/didChangeConfiguration, compacted, nil for none; under mu.
	// They go over editorOptions (editorConfigs).
	editorSettings []byte
	// clientConfiguration is true when the client answers
	// workspace/configuration: the server asks it for its settings.
	clientConfiguration bool
	// stubContent is true when the client fetches a document's text from the
	// server (workspace/textDocumentContent): a framework stub is then a
	// location it can open, by its clif-stub URI (stubs.go).
	stubContent bool
	// stubCacheDir overrides the directory where bundled stubs are materialized
	// read-only for clients without workspace/textDocumentContent (e.g. Zed).
	stubCacheDir string
	// reloadNotified is the configKey the user was last told needs a
	// restart, so each change is reported once.
	reloadNotified string
	lintCancels    map[uri.URI]*lintScan
	lintTimers     map[uri.URI]*time.Timer
	lintedAt       map[uri.URI]uint64 // open document -> sourceChanges when its last lint pass began
	sourceChanges  atomic.Uint64      // changes to other files a document's diagnostics may read; see scheduleRefresh
	// shadowChecked holds the directories whose .cflintrc was compared with
	// linting.includes, and shadowWarned the .cflintrc files reported, so
	// each is checked and reported once (see warnIncludesShadow).
	shadowChecked      map[string]bool
	shadowWarned       map[string]bool
	compCache          *cache.Cache
	reindexTimers      map[uri.URI]*time.Timer         // deferred-reparse timers; see scheduleReparse
	docVersions        map[uri.URI]int32               // the version the client last gave each open document
	clientDocChanges   bool                            // the client takes versioned document edits
	clientRenamesFiles bool                            // and renames of files among them
	lifecycleCache     map[uri.URI]lifecycleCached     // the lifecycle actions of an Application.cfc, by text
	inheritedCache     map[uri.URI]inheritedCached     // cached inherited completion items per open document, by index generation
	usageCache         map[uri.URI]usageCount          // how often each open document's functions are called in the closed files; see usageCounts
	restoredFiles      atomic.Uint64                   // moves when restoreFromDisk has indexed a file
	closed             atomic.Bool                     // set once Close begins so background indexing/linter init exits early
	diagSendMu         sync.Mutex                      // orders a diagnostics store with its publish/enqueue
	diagSender         diagSender                      // coalescing async push sender for active sessions
	structure          map[uri.URI]*structureState     // the open documents' structure checks; see scheduleStructureDiagnostics
	structureStopped   bool                            // the server is going: no more checks are scheduled
	structureSeq       uint64                          // the last structure check started, over all documents
	routeDiag          map[uri.URI]*structureState     // the open documents' route checks; see scheduleRouteDiagnostics
	routeDiagStopped   bool                            // the server is going: no more route checks are scheduled
	routeDiagSeq       uint64                          // the last route check started, over all documents
	writtenSums        map[uri.URI]uint64              // WrittenVars' sum at each open document's last completion rebuild
	reparsePending     map[uri.URI]bool                // documents whose ParseResult lags their text; see flushReparse
	docLocks           map[uri.URI]*sync.Mutex         // serialises access to each document's ParseResult
	parseResults       map[uri.URI]*parser.ParseResult // cached parse results per file
	lastCalled         calledParse                     // the last parse for a call's target (calledFunc)
	lastFinished       [2]calledParse                  // the last parses of a document with a line finished, by finishedAs
	baseParses         map[string]*baseFile            // the components open ones extend, by path; see baseFiles
	lastResolveKey     string                          // dedup key for hover/definition (uri:line:char)
	lastResolveDef     *parser.FunctionDef             // cached result
}

// stopBackgroundWork halts all session-scoped timers, in-flight lint scans,
// refreshers, log forwarding, and diagnostic delivery. Safe to call repeatedly.
func (s *Server) stopBackgroundWork() {
	s.detachLogSink()
	s.stopStructureDiagnostics()
	s.stopRouteDiagnostics()
	s.stopRefresh()
	s.stopDiagnosticRefresh()
	s.stopDiagSender()

	s.mu.Lock()
	for _, timers := range []map[uri.URI]*time.Timer{s.reindexTimers, s.lintTimers} {
		for u, t := range timers {
			t.Stop()
			delete(timers, u)
		}
	}

	for u, scan := range s.lintCancels {
		scan.cancel()
		delete(s.lintCancels, u)
	}
	s.mu.Unlock()
}

// Close releases all session-scoped resources (background timers, in-flight
// scans, log sink, open-document buffers, caches, and resolver). Safe to call
// repeatedly on shutdown, exit, or abrupt disconnect.
func (s *Server) Close() {
	s.closed.Store(true)
	s.stopBackgroundWork()

	s.mu.Lock()
	openURIs := make([]uri.URI, 0, len(s.documents))
	openTexts := make([]string, 0, len(s.documents))
	edited := make([]bool, 0, len(s.documents))

	for u, text := range s.documents {
		openURIs = append(openURIs, u)
		openTexts = append(openTexts, text)
		edited = append(edited, s.editedDocs[u])
	}

	clear(s.documents)
	clear(s.parseResults)
	clear(s.semTokenResults)
	clear(s.crOnlyDocs)
	clear(s.docVersions)
	clear(s.lifecycleCache)
	clear(s.inheritedCache)
	clear(s.usageCache)
	clear(s.changeCount)
	clear(s.editedDocs)
	clear(s.changeWindowStart)
	clear(s.reparsePending)
	clear(s.writtenSums)
	s.linter = nil
	s.routeScanKey = ""
	s.routeScanRefs = nil
	s.lastResolveKey = ""
	s.lastResolveDef = nil
	s.lastCalled = calledParse{}
	s.lastFinished = [2]calledParse{}
	s.baseParses = nil
	s.mu.Unlock()

	// The index outlives this session when others share it, and the edits this
	// one never saved are not theirs.
	if s.sharedIndex {
		for i, u := range openURIs {
			s.recovering("restoreFromDisk", func() { s.restoreFromDisk(u, openTexts[i], edited[i]) })
		}
	}

	for _, text := range openTexts {
		resolve.ForgetText(text)
	}

	if s.compCache != nil {
		for _, u := range openURIs {
			s.compCache.Invalidate(u)
		}
	}

	s.invalidateResolver()
}

// ExitCode is the code the client's exit gives the process (0 after a
// shutdown request, 1 without one), and false when the client has not sent
// exit. A process whose stream ended reads it to tell an editor's exit,
// which a supervisor follows by closing the stream at once, from a
// stream that was simply closed.
func (s *Server) ExitCode() (int, bool) {
	if !s.exited.Load() {
		return 0, false
	}

	return int(s.exitCode.Load()), true
}

// sessions numbers the sessions of this process, from 1.
var sessions atomic.Uint64

// NewServer creates a new LSP server. If sharedIndex is non-nil it is used
// instead of creating a private index, allowing multiple sessions to share one.
func NewServer(conn jsonrpc2.Conn, log cflog.Logger, sharedIndex ...*index.Index) *Server {
	idx := index.New()
	isShared := false

	if len(sharedIndex) > 0 && sharedIndex[0] != nil {
		idx = sharedIndex[0]
		isShared = true
	}

	// The documented defaults for the `completions` block, so that a session
	// which never runs config.Resolve still behaves as documented rather than
	// as the zero value says. Standalone mode with neither a config file nor
	// editor settings is one such session: loadWorkspaceConfig returns before
	// it reaches applyConfig, and nothing else ever writes these.
	comp := config.ResolveCompletions(nil)

	// Same trap, and a worse landing: every feature switch defaults to on, so
	// the zero value is every capability the block governs switched off. A
	// session that never reaches applyConfig would advertise no folding, no
	// highlighting, no range formatting and no file watching, and look for all
	// the world like a build without them.
	feat := config.ResolveFeatures(nil)

	return &Server{
		conn:                     conn,
		log:                      log,
		FS:                       vfs.OS{},
		DocBlock:                 config.ResolveDocBlock(nil),
		TagSnippets:              comp.TagSnippets,
		FunctionSnippets:         comp.FunctionSnippets,
		GlobalFunctionResolution: comp.GlobalFunctionResolution,
		Features:                 feat,
		documents:                make(map[uri.URI]string),
		index:                    idx,
		session:                  sessions.Add(1),
		sharedIndex:              isShared,
		lintCancels:              make(map[uri.URI]*lintScan),
		lintTimers:               make(map[uri.URI]*time.Timer),
		lintedAt:                 make(map[uri.URI]uint64),
		compCache:                cache.New(),
		reindexTimers:            make(map[uri.URI]*time.Timer),
		lifecycleCache:           make(map[uri.URI]lifecycleCached),
		inheritedCache:           make(map[uri.URI]inheritedCached),
		docVersions:              make(map[uri.URI]int32),
		structure:                make(map[uri.URI]*structureState),
		reparsePending:           make(map[uri.URI]bool),
		writtenSums:              make(map[uri.URI]uint64),
		docLocks:                 make(map[uri.URI]*sync.Mutex),
		parseResults:             make(map[uri.URI]*parser.ParseResult),
		changeCount:              make(map[uri.URI]int),
		editedDocs:               make(map[uri.URI]bool),
		changeWindowStart:        make(map[uri.URI]time.Time),
	}
}

func (s *Server) capabilities() protocol.ServerCapabilities {
	openClose := true
	change := protocol.TextDocumentSyncKindIncremental
	resolveProvider := true
	supported := true
	fileScheme := "file"

	caps := protocol.ServerCapabilities{
		TextDocumentSync: &protocol.TextDocumentSyncOptions{
			OpenClose: &openClose,
			Change:    &change,
			Save:      &protocol.SaveOptions{},
		},
		CompletionProvider: &protocol.CompletionOptions{
			TriggerCharacters: []string{"<", "/", ".", ">", "*", "@"},
			// Only when something was deferred: a client told it may resolve
			// sends a request for every item it highlights, which is a round
			// trip for nothing when the list already carries everything.
			ResolveProvider: trueOrOmitted(s.completionDefer != completionDefer{}),
		},
		DocumentFormattingProvider: protocol.Boolean(true),
		// Answered by formatting the whole document and returning only the
		// edits inside the requested lines, so it can never disagree with
		// DocumentFormattingProvider above. See handleRangeFormatting.
		// Advertised only when enabled, so a client told the server has no
		// provider offers no command at all and falls back to its own
		// behaviour — the same reasoning as ReferencesProvider below.
		DocumentRangeFormattingProvider: s.rangeFormattingProvider(),
		DocumentOnTypeFormattingProvider: protocol.DocumentOnTypeFormattingOptions{
			FirstTriggerCharacter: ">",
		},
		DefinitionProvider:     protocol.Boolean(true),
		ImplementationProvider: protocol.Boolean(true),
		// The supertype methods a method implements or overrides; see
		// handleDeclaration.
		DeclarationProvider:    protocol.Boolean(true),
		DiagnosticProvider:     s.diagnosticProvider(),
		TypeDefinitionProvider: protocol.Boolean(s.Features.TypeDefinition),
		InlayHintProvider:      s.inlayHintProvider(),
		// Ghost text the index shows is right; see handleInlineCompletion.
		InlineCompletionProvider: s.inlineCompletionProvider(),
		InlineValueProvider:      protocol.Boolean(true),
		RenameProvider:           s.renameProvider(),
		SemanticTokensProvider:   s.semanticTokensProvider(),
		// Advertised only when opted in. A client that is told the server has
		// no references provider does not offer "Find All References" at all,
		// which is what keeps the flag from being a capability the editor
		// exposes and the server then declines to answer.
		ReferencesProvider: protocol.Boolean(s.References),
		SignatureHelpProvider: &protocol.SignatureHelpOptions{
			TriggerCharacters: []string{"(", ","},
		},
		DocumentSymbolProvider: protocol.Boolean(true),
		// Both stay inside the open document — no file is read and no
		// workspace is walked — so both default to on, unlike
		// referencesProvider. The switches exist to turn one off when it
		// misbehaves, not because either is expensive.
		DocumentHighlightProvider:  protocol.Boolean(s.Features.DocumentHighlight),
		FoldingRangeProvider:       protocol.Boolean(s.Features.Folding),
		SelectionRangeProvider:     protocol.Boolean(true),
		LinkedEditingRangeProvider: protocol.Boolean(true),
		TypeHierarchyProvider:      protocol.Boolean(true),
		CallHierarchyProvider:      protocol.Boolean(true),
		WorkspaceSymbolProvider:    s.workspaceSymbolProvider(),
		HoverProvider:              protocol.Boolean(true),
		DocumentLinkProvider:       &protocol.DocumentLinkOptions{ResolveProvider: &resolveProvider},
		ColorProvider:              protocol.Boolean(true),
		CodeActionProvider:         s.codeActionProvider(),
		CodeLensProvider:           s.codeLensProvider(),
		ExecuteCommandProvider: protocol.ExecuteCommandOptions{
			Commands: []string{"clif.reindex", "clif.format", "clif.showComponentPath", "clif.restartDaemon", "clif.showResolvers", "clif.showFileIndex", "clif.showConnections", "clif.openActiveApplicationFile", "clif.goToMatchingTag", "clif.copyPackage", "clif.findRefs", "clif.exportDeps", "clif.scanWorkspace", "clif.generateCodeMap", "clif.showCodeMapStats", "clif.resolveRoute", "clif.exportUnresolved", "clif.exportLint", "clif.explainCall", "clif.searchDocs", "clif.docEntry"},
		},
		Workspace: &protocol.WorkspaceOptions{
			WorkspaceFolders: &protocol.WorkspaceFoldersServerCapabilities{
				Supported:           &supported,
				ChangeNotifications: protocol.Boolean(true),
			},
			FileOperations: &protocol.FileOperationOptions{
				WillRename: protocol.FileOperationRegistrationOptions{
					Filters: []protocol.FileOperationFilter{
						{
							Scheme: &fileScheme,
							Pattern: protocol.FileOperationPattern{
								Glob:    "**/*.{cfc,cfm,cfml}",
								Matches: protocol.FileOperationPatternKindFile,
							},
						},
						{
							Scheme:  &fileScheme,
							Pattern: protocol.FileOperationPattern{Glob: "**/*", Matches: protocol.FileOperationPatternKindFolder},
						},
					},
				},
			},
		},
	}

	// Files created, deleted and renamed in an editor that does not watch
	// files for the server (fileoperations.go).
	if !s.watchedFilesDynamic {
		filters := fileOperationFilters()
		ops := caps.Workspace.FileOperations
		ops.DidCreate = protocol.FileOperationRegistrationOptions{Filters: filters}
		ops.DidDelete = protocol.FileOperationRegistrationOptions{Filters: filters}
		ops.DidRename = protocol.FileOperationRegistrationOptions{Filters: filters}
	}

	// Framework stubs, for an editor that fetches a document's text by URI
	// (stubs.go).
	if s.stubContent {
		caps.Workspace.TextDocumentContent = &protocol.TextDocumentContentOptions{Schemes: []string{frameworkapi.ContentScheme}}
	}

	return caps
}

func (s *Server) initLinter() {
	if s.closed.Load() {
		return
	}

	s.mu.RLock()
	linting := s.Linting
	engine := s.LintEngine
	minSeverity := s.LintMinSeverity
	overrides := lint.ConfigOverrides{
		Includes:     s.LintIncludes,
		Rules:        s.LintRules,
		Parameters:   s.LintParameters,
		ExcludeFiles: s.LintExcludeFiles,
	}
	cfmlEngine := s.CFMLEngine
	s.mu.RUnlock()

	if !linting {
		return
	}

	for _, problem := range lint.ConfigProblems(minSeverity, overrides) {
		s.log.Warn(problem)
	}

	if notice := config.LintEngineRemoved(engine); notice != "" {
		s.log.Warn(notice)
	}

	runner, err := lint.NewEngine(engine, minSeverity, s.Version)
	if err != nil {
		s.log.Warn("lint engine unavailable", cflog.Err(err))

		return
	}

	if s.closed.Load() {
		return
	}

	// Asked for at each lint, not once: the session's resolver is dropped and
	// rebuilt as its configuration changes, and a linter holding the first
	// went on answering from it.
	runner.SetResolverSource(s.getResolver)
	runner.SetUnresolvedChecker(s.unresolvedChecker())
	runner.SetConfigOverrides(overrides)
	runner.SetCFMLEngine(cfmlEngine)

	s.mu.Lock()
	if !s.closed.Load() {
		s.linter = runner
	}
	s.mu.Unlock()
	s.log.Info("lint engine ready")
}

// refAt is what variable was last set to at line of an open document: a write
// in the function around the line, or one the whole file sees. The caller holds
// the document's lock.
//
// The function's own writes are read from the document's parse. They used to be
// filed in the index beside the file's, once a hover landed in the function,
// and a lookup then took the nearest line above whatever function it was in: a
// `var importer` hovered over in one function was what another function's
// importer held, in the file and in the components that extend it.
func (s *Server) refAt(docURI uri.URI, variable string, line uint32) *parser.ComponentRef {
	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	var (
		best *parser.ComponentRef
		own  bool
	)

	if pr != nil {
		if sc := pr.FuncScopeAt(int(line)); sc.Start >= 0 {
			refs := pr.FuncComponentRefsAt(sc.Start, sc.End, line)
			for i := range refs {
				r := &refs[i]
				if r.Line <= line && strings.EqualFold(r.Variable, variable) && r.Component != "" &&
					!strings.HasPrefix(r.Component, parser.NativeTypePrefix) && (best == nil || r.Line >= best.Line) {
					best = r
				}
			}

			own = pr.FuncDeclares(sc.Start, sc.End, variable)
		}
	}

	// The function's own variable is not the file's of the same name.
	if own {
		return best
	}

	if ref := s.index.LookupComponentRefInFile(variable, docURI, line); best == nil || ref != nil && ref.Line > best.Line {
		return ref
	}

	return best
}

// lockDoc serialises every access to one document's *parser.ParseResult, and
// returns the function that releases it.
//
// A ParseResult is not a value that gets swapped in and out — it is mutated in
// place by ApplyEdit/ApplyFullReplace, and even its read accessors (ThisVars,
// FuncRefs, FuncCalls) mutate, because each memoises lazily on first use. One
// pointer therefore cannot be shared across goroutines at all, and the server
// has several: the LSP read goroutine, the rapid-change reindex timer, the
// completion-cache debounce timer, and the background cache rebuild. A burst of
// typing arms the reindex timer, and 200ms later it calls ApplyFullReplace on
// exactly the ParseResult the next keystroke is reading — `go test -race`
// reports the pair as reparseShallow against computeScopedVars.
//
// The lock is per document rather than global so that work on one file never
// waits on another. LSP requests are nearly always serialised within a
// connection, since handlers run inline on the read goroutine; the exceptions
// are a handler that has made a server->client request, because Server.call
// releases the read loop via jsonrpc2.Async to avoid deadlocking on the reply,
// and the slow handlers that release it themselves (see releaseReadLoop).
// So this contends between a handler and one of the timers, and between a
// handler and anything that starts while a client round-trip is outstanding.
//
// Lock ordering: acquire a doc lock without holding s.mu; s.mu may be taken
// while holding one. Doc locks are not reentrant, so take one only at the entry
// points — an LSP handler, a timer body, a background goroutine — never in a
// helper that those call.
//
// Whoever takes the lock also gets a current ParseResult: a reparse that
// didChange deferred (see scheduleReparse) runs here first. So a handler never
// reads a parse that lags the document, and only didChange, which takes the
// lock with lockDocOnly, lets the lag build up.
func (s *Server) lockDoc(docURI uri.URI) func() {
	release := s.lockDocOnly(docURI)
	s.flushReparse(docURI)

	return release
}

// lockDocOnly takes the document's lock without running a deferred reparse.
// It is for didChange alone, which is what defers them.
func (s *Server) lockDocOnly(docURI uri.URI) func() {
	s.mu.Lock()

	mu, ok := s.docLocks[docURI]
	if !ok {
		mu = &sync.Mutex{}
		s.docLocks[docURI] = mu
	}

	s.mu.Unlock()
	mu.Lock()

	return mu.Unlock
}

// reparseDelay is how long after the last deferred edit a document's
// ParseResult is brought up to date if nothing asks for it sooner.
const reparseDelay = 200 * time.Millisecond

// scheduleReparse records that docURI's ParseResult lags its text, and arms a
// timer to catch it up. The caller holds the document's lock.
//
// An edit outside a function body makes ApplyEditResult reparse the whole
// file's signatures, and didChange runs on the read goroutine: 95ms per
// keystroke typed at component level in a 65,000-line component, with every
// other message waiting behind it. Deferring it makes those keystrokes cost
// the text edit alone. Nothing reads the lagging parse: lockDoc catches it up
// first, so the first handler after a run of typing pays for one reparse
// rather than every keystroke paying for its own. The timer covers the case
// where nothing asks, so the index is current within reparseDelay.
func (s *Server) scheduleReparse(docURI uri.URI) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reparsePending[docURI] = true
	s.armReparseLocked(docURI)
}

// scheduleCatchUp arms the same timer for a document edited inside a function.
// The edit may have changed its functions (OutlineDue), and nothing waits for
// that reparse: the parse is in step with the text otherwise, and the next
// request answers from it as it is. It may also have written a scoped variable,
// `variables.total = 1`, which the other functions are offered once the timer
// has read the names again; without it they waited for the next save. The
// caller holds the document's lock.
func (s *Server) scheduleCatchUp(docURI uri.URI) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.armReparseLocked(docURI)
}

// reparseOutline marks docURI for a reparse when its functions may have changed,
// or what a variable of the whole component is set to, and its text is whole
// enough to say how. The caller holds the document's lock.
func (s *Server) reparseOutline(docURI uri.URI) {
	s.mu.RLock()
	pr := s.parseResults[docURI]
	last, known := s.writtenSums[docURI]
	s.mu.RUnlock()

	if pr == nil {
		return
	}

	if pr.OutlineDue() {
		if !pr.OutlineSettled() {
			return
		}
	} else if _, _, sum := pr.WrittenVars(); !known || sum == last {
		return
	}

	s.mu.Lock()
	s.reparsePending[docURI] = true
	s.mu.Unlock()
}

// armReparseLocked starts docURI's reparse timer again. The caller holds s.mu.
func (s *Server) armReparseLocked(docURI uri.URI) {
	if timer, ok := s.reindexTimers[docURI]; ok {
		timer.Stop()
	}

	s.reindexTimers[docURI] = time.AfterFunc(reparseDelay, func() {
		defer func() {
			if r := recover(); r != nil {
				cflog.Recovered(s.log, "goroutine panic", r, cflog.String("label", "reparseTimer"))
			}
		}()

		s.mu.Lock()
		delete(s.changeCount, docURI)
		delete(s.changeWindowStart, docURI)
		s.mu.Unlock()

		defer s.lockDocOnly(docURI)()

		s.reparseOutline(docURI)
		s.flushReparse(docURI)

		// A function or a scoped variable written since is offered from now on,
		// not from the next save.
		s.mu.RLock()
		pr, open := s.parseResults[docURI], s.documents[docURI]
		s.mu.RUnlock()

		if pr != nil && open != "" {
			s.rebuildFileCompletionCacheFromPR(docURI, pr)
		}
	})
}

// reparseIsPending reports whether docURI's ParseResult lags its text.
func (s *Server) reparseIsPending(docURI uri.URI) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.reparsePending[docURI]
}

// flushReparse brings docURI's ParseResult up to the document's text if
// didChange deferred that. The caller holds the document's lock.
func (s *Server) flushReparse(docURI uri.URI) {
	s.mu.Lock()
	pending := s.reparsePending[docURI]
	delete(s.reparsePending, docURI)
	pr := s.parseResults[docURI]
	latest, ok := s.documents[docURI]
	s.mu.Unlock()

	if !pending || pr == nil || !ok {
		return
	}

	pr.ApplyFullReplace(latest)

	s.reindexFromParseResult(docURI, pr)
}

// getResolver returns the shared resolver, building it on first use.
//
// The resolver and the two cached resolver forms below are rebuilt lazily and
// discarded wholesale by invalidateResolver when config changes, so they are
// written from whichever goroutine happens to ask first. That is not only the
// LSP read goroutine: indexWorkspace reaches one through its parses, and
// didSave's cache rebuild reaches one through parseContent, both on their own
// goroutines. Unguarded, two of them build competing resolvers, and a rebuild
// racing invalidateResolver can hand back the nil it just stored. safeGo's
// recover() turns the resulting nil dereference into a logged panic rather
// than a crash, which means the visible symptom is a workspace that quietly
// stops indexing partway through.
//
// resolverMu covers exactly these three fields and is never held across a
// parse or an index call, so it cannot participate in a lock cycle with s.mu.
// Call invalidateResolver() when config changes.
func (s *Server) getResolver() *resolve.Resolver {
	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	if s.resolver == nil {
		if unknown := config.UnknownFrameworks(s.Frameworks); len(unknown) > 0 {
			s.log.Warn("frameworks names presets that do not exist",
				cflog.Strings("unknown", unknown), cflog.Strings("known", config.KnownFrameworks()))
		}

		if regex := config.RegexMatches(s.ComponentResolvers); len(regex) > 0 {
			s.log.Warn(config.RegexMatchWarning(regex))
		}

		if s.discoveryDependencies == nil {
			s.discoveryDependencies = &resolve.DiscoveryDependencies{}
		}

		s.logPresetSuggestion()
		frameworks := s.effectiveFrameworksLocked()

		// The session's configuration as the batch commands read theirs, with the
		// frameworks it effectively has (assumed ones when no config names any)
		// and the resolver set the server keeps built, discovery's included.
		cfg := s.Resolved
		cfg.Frameworks = frameworks
		settings := resolve.SettingsFromConfig(&cfg, s.searchRoots())
		settings.Resolvers = s.buildResolvers()
		s.resolver = resolve.NewResolver(s.FS, s.index, &settings)
		s.resolver.Discovery = s.discoveryDependencies
		// Saves, watched-file events and edits all reach the index.
		s.resolver.IndexTracksFiles = true

		// Once the workspace is indexed, an untyped argument is typed from what
		// its callers pass, as `clif unresolved` does by default; without it the
		// rule UNRESOLVED flagged calls the report resolves. Set before the
		// resolver is shared, so no reader sees it change, and the callers'
		// index is built now, off the request path, not by the first request
		// that needs it.
		if len(s.inferArgsFiles) > 0 {
			r := s.resolver
			r.InferArgsFiles = s.inferArgsFiles

			s.safeGo("callerIndex", r.PrepareCallerIndex)
		}
	}

	return s.resolver
}

// enableCallerInference records the workspace's CFML files as the places an
// untyped argument's callers are found and rebuilds the resolver with them;
// see getResolver. It is called once the index is complete, since an
// inference from a partial index would be cached as the answer.
func (s *Server) enableCallerInference(files []string) {
	if len(files) == 0 {
		return
	}

	// The list first: a resolver built between the two steps would otherwise
	// be built without it and kept.
	known := make(map[string]bool, len(files))
	for _, f := range files {
		known[f] = true
	}

	s.resolverMu.Lock()
	s.inferArgsFiles, s.inferArgsKnown = files, known
	s.resolverMu.Unlock()

	s.invalidateResolver()
}

// logPresetSuggestion logs the framework presets the box.json beside the
// config implies and the config does not name, as `unresolved` suggests them.
// A log line rather than a message: it is advice, and it would otherwise
// interrupt every start of a project that has decided against a preset.
func (s *Server) logPresetSuggestion() {
	if s.ConfigPath == "" || s.FS == nil {
		return
	}

	data, err := s.FS.ReadFile(filepath.Join(filepath.Dir(s.ConfigPath), "box.json"))
	if err != nil {
		return
	}

	if suggest := config.SuggestFrameworks(data, s.Frameworks); len(suggest) > 0 {
		s.log.Info("box.json names frameworks with presets the config does not use; add them to \"frameworks\" to type what they provide",
			cflog.Strings("suggest", suggest))
	}
}

// invalidateResolver drops the resolver and both cached resolver forms, so the
// next caller rebuilds all three from the current configuration.
//
// The caches have to go too, not just the resolver: applyConfig invalidates and
// then appends the config file's componentResolvers to s.ComponentResolvers. If
// cachedResolvers survived that, the appended entries would never be converted
// and every resolver a .clif.json contributed would be silently ignored
// for the rest of the session.
func (s *Server) invalidateResolver() {
	// The route resolver closes over the index and the workspace roots too, so it
	// goes stale on exactly the same events.
	s.invalidateRoutes()

	s.mu.Lock()
	clear(s.inheritedCache)
	s.lastFinished = [2]calledParse{}
	s.lastCalled = calledParse{}
	s.lastResolveKey = ""
	s.lastResolveDef = nil
	s.mu.Unlock()

	s.resolverMu.Lock()
	s.resolver = nil
	s.discoveryDependencies = nil
	s.mappingJSONFiles = nil
	s.mappingJSONDirs = nil
	s.cachedResolvers = nil
	s.cachedResolverSet = nil
	s.resolversBuilt = false
	s.resolverMu.Unlock()
}

// ensureBeansLoaded lazily builds the bean map on first access. The build reads
// the disk, so it holds a lock of its own: under s.mu every request waited for
// it, and a panic in it would have left the server locked for good.
func (s *Server) ensureBeansLoaded() {
	resolver := s.getResolver()
	loaded := func() bool {
		s.mu.RLock()
		defer s.mu.RUnlock()

		return s.beansResolver == resolver
	}

	if loaded() {
		return
	}

	s.beansMu.Lock()
	defer s.beansMu.Unlock()

	if loaded() {
		return
	}

	// The batch commands load their bean map the same way (Resolver.LoadBeans).
	if beans := resolver.LoadBeans(s.BeanPaths); len(beans) > 0 {
		s.log.Info("bean map built (lazy)", cflog.Int("beans", len(beans)))
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.beansResolver = resolver
}

func (s *Server) notify(ctx context.Context, method string, params any) {
	if s.conn != nil {
		err := s.conn.Notify(ctx, method, params)
		if method != protocol.MethodWindowLogMessage {
			s.traceLSPNotification(method, params, err)
		}
	}
}

// call makes a request to the client and waits for its reply, which it
// discards.
//
// jsonrpc2.Async is what makes that safe. Handlers run inline on the read
// goroutine, so while one is running the connection reads nothing — and a
// server->client Call parks that same goroutine waiting for a reply only a
// read could deliver. The client answers, nobody is listening, and the session
// is wedged for good: not just this request, every later one too, because the
// reader never comes back. Async hands the reader role to a successor
// goroutine first, so the reply can actually arrive.
//
// It is deliberately here rather than at the call sites. The deadlock is
// invisible in review — the handler looks like ordinary sequential code, and
// the request it sends does reach the client and get applied, so the symptom
// shows up as the editor going silent some time after an operation that
// appeared to work.
//
// Async is a documented no-op on a context that carries no release token, so
// this is safe for a non-request ctx, and it is idempotent per request.
//
// Note this releases ordering: requests arriving after this one may now run
// concurrently with the rest of the handler. Shared state is already guarded
// (s.mu, resolverMu, and the per-document locks), which is what makes that
// acceptable.
func (s *Server) call(ctx context.Context, method string, params any) {
	if s.conn == nil {
		return
	}

	jsonrpc2.Async(ctx)

	if debug := cflog.LocalDebug(s.log); debug != nil {
		// Commands normally discard acknowledgments. Capture the client
		// reply here so an action such as clif.format shows whether the
		// editor actually applied the edits.
		var raw jsonrpc2.RawMessage

		id, err := s.conn.Call(ctx, method, params, &raw)
		traceLSPClientCall(debug, method, id, params, &raw, err)

		return
	}

	_, _ = s.conn.Call(ctx, method, params, nil)
}

// releaseReadLoop lets the rest of a slow request run alongside the messages
// that arrive after it.
//
// Handlers run inline on the read goroutine, so while one runs nothing else is
// read: formatting a 65,000-line component takes 1.5s, and every hover,
// keystroke and cancellation behind it waited that long. A handler may call
// this once it has taken everything it needs from state that a later message
// could change (the document text, a config value); the text is a Go string
// and cannot change under it. It must not be used by a handler that goes on to
// read the document's cached ParseResult, which didChange edits in place.
//
// See call for why releasing is otherwise safe; it is the same mechanism, and
// calling it twice for one request is harmless.
func releaseReadLoop(ctx context.Context) {
	jsonrpc2.Async(ctx)
}

func (s *Server) getDocument(docURI uri.URI) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	content, ok := s.documents[docURI]

	return content, ok
}

func (s *Server) setDocument(docURI uri.URI, content string) {
	s.mu.Lock()
	replaced := s.documents[docURI]
	s.documents[docURI] = content
	s.lastResolveKey = ""
	s.lastResolveDef = nil

	if s.lastCalled.docURI == docURI {
		s.lastCalled = calledParse{}
	}

	s.mu.Unlock()

	if replaced != content {
		resolve.ForgetText(replaced)
	}

	if isFrameworkSettingsFile(cfpath.FromURI(string(docURI))) {
		s.invalidateFrameworkSettings()
	}
}

// setCROnly records whether the document as opened ended its lines with a
// bare carriage return alone (lex.CROnly): its text is held with line feeds,
// and formatting edits are given them back (withDocumentLineBreaks).
func (s *Server) setCROnly(docURI uri.URI, crOnly bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !crOnly {
		delete(s.crOnlyDocs, docURI)

		return
	}

	if s.crOnlyDocs == nil {
		s.crOnlyDocs = map[uri.URI]bool{}
	}

	s.crOnlyDocs[docURI] = true
}

// withDocumentLineBreaks is edits with the document's own line breaks: a
// document whose lines end with a bare carriage return is held, and so
// formatted, with line feeds, which an edit must not write into it.
func (s *Server) withDocumentLineBreaks(docURI uri.URI, edits []protocol.TextEdit) []protocol.TextEdit {
	s.mu.RLock()
	crOnly := s.crOnlyDocs[docURI]
	s.mu.RUnlock()

	if !crOnly {
		return edits
	}

	for i := range edits {
		edits[i].NewText = strings.ReplaceAll(edits[i].NewText, "\n", "\r")
	}

	return edits
}

func (s *Server) removeDocument(docURI uri.URI) {
	s.setCROnly(docURI, false)

	s.mu.Lock()
	closed := s.documents[docURI]
	delete(s.documents, docURI)
	s.mu.Unlock()

	resolve.ForgetText(closed)

	if isFrameworkSettingsFile(cfpath.FromURI(string(docURI))) {
		s.invalidateFrameworkSettings()
	}
}

// editorRoots is a snapshot of the roots the client reported.
//
// indexWorkspace read the slice directly from the goroutine handleInitialize
// spawns, while workspace/didChangeWorkspaceFolders appended to it from the
// handler — a real race between a client adding a folder and the first index
// still running, which the race detector duly found once a test drove both.
func (s *Server) editorRoots() []string {
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()

	return slices.Clone(s.workspaceRoots)
}

// addWorkspaceRoot records a usable root, and removeWorkspaceRoot drops one.
func (s *Server) addWorkspaceRoot(root string) {
	s.rootsMu.Lock()
	defer s.rootsMu.Unlock()

	s.workspaceRoots = append(s.workspaceRoots, root)
}

func (s *Server) removeWorkspaceRoot(root string) {
	s.rootsMu.Lock()
	defer s.rootsMu.Unlock()

	for i, r := range s.workspaceRoots {
		if r == root {
			s.workspaceRoots = append(s.workspaceRoots[:i], s.workspaceRoots[i+1:]...)

			break
		}
	}
}

// usableWorkspaceRoot converts a workspace folder URI the client reported into
// a filesystem path, and reports whether it is one worth searching.
//
// "" and "/" are not workspaces, they are "conversion failed" and "the whole
// filesystem". Every workspace-wide search falls back to these roots
// (searchRoots), so keeping one would have findRefs and scanWorkspace crawl the
// machine. Neither can come from a well-formed URI: "/" is what the
// non-canonical `file://C:\Users\q\proj` collapses to once
// go.lsp.dev/protocol has read its path as the URI's authority (see
// TestUncanonicalWindowsRootIsMangledUpstream), and "" is a conversion that
// failed outright. Declining them costs nothing a real workspace needs, and the
// warning is what makes an otherwise silent mangling diagnosable.
func (s *Server) usableWorkspaceRoot(rawURI string) (string, bool) {
	root := cfpath.FromURI(rawURI)

	if root == "" || root == "/" || root == `\` {
		s.log.Warn("ignoring unusable workspace root",
			cflog.String("uri", rawURI), cflog.String("path", root))

		return "", false
	}

	return root, true
}

// searchRoots is where to look for things across the workspace: the folders
// from config when there are any, and otherwise the roots the editor opened.
//
// WorkspaceFolders alone is only ever the *configured* set — it comes from
// `workspacePaths` and is empty for every session without a .clif.json,
// which since daemon mode became opt-in is the ordinary standalone case. A
// search that reads it directly then covers nothing and reports nothing found,
// which is indistinguishable from there being nothing to find: clif.findRefs
// answered "0 match(es)" for a function with three callers sitting next to it.
//
// Use this for anything that goes looking. The inclusion filter
// (isIncludedPath) still uses the configured set.
func (s *Server) searchRoots() []string {
	if len(s.WorkspaceFolders) > 0 {
		return s.WorkspaceFolders
	}

	return s.editorRoots()
}

// searchRootsFor is searchRoots with the folders of files that a search leaves
// out: the uses of a function of vendor/lib are looked for in vendor/lib too,
// its own file first of all.
func (s *Server) searchRootsFor(files ...string) []string {
	roots := slices.Clone(s.searchRoots())

	for _, file := range files {
		if file == "" {
			continue
		}

		for _, extra := range leftOutFolders(s.searchRoots(), file) {
			if !slices.Contains(roots, extra) {
				roots = append(roots, extra)
			}
		}
	}

	return roots
}

// leftOutFolders are the folders to add to roots for a search to reach file:
// the package below each folder a scan skips, `vendor/lib`, or the file itself
// when it is in no root.
func leftOutFolders(roots []string, file string) []string {
	for _, root := range roots {
		rel, err := filepath.Rel(root, file)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}

		var out []string

		parts := strings.Split(filepath.Dir(rel), string(filepath.Separator))
		for i, part := range parts {
			if cfpath.SkipScanDir(part) {
				out = append(out, filepath.Join(root, filepath.Join(parts[:min(i+2, len(parts))]...)))
			}
		}

		return out
	}

	return []string{file}
}

// isIncludedPath checks whether a file URI should be indexed based on config.
func (s *Server) isIncludedPath(rawURI string) bool {
	filePath := cfpath.FromURI(rawURI)
	// If index globs are defined, match against them
	if len(s.IndexGlobs) > 0 {
		return cfpath.MatchesGlob(filePath, s.IndexGlobs)
	}
	// Otherwise, any .cfc under a workspace folder is included
	for _, f := range s.WorkspaceFolders {
		if _, ok := cfpath.Under(filePath, f); ok {
			return true
		}
	}

	return false
}

// invalidateResolveCache drops the cached path resolutions, which live on the
// Resolver — dropping the Resolver is what discards them.
//
// It used to also nil a Server.resolveCache map, under the server's main lock.
// Nothing ever wrote to or read that map; the real cache has been
// resolve.Resolver.resolveCache throughout, and the field only made this
// function look like it cleared something the Resolver did not own.
func (s *Server) invalidateResolveCache() {
	s.invalidateResolver()
}

func (s *Server) cfResolvers() []parser.Resolver {
	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	return s.buildResolvers()
}

func (s *Server) cfResolverSet() *parser.ResolverSet {
	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	s.buildResolvers() // ensure built

	return s.cachedResolverSet
}

// buildResolvers converts the configured resolvers once and memoises both the
// slice and the pre-grouped set. Callers must hold resolverMu.
//
// cachedResolvers is published last so that it alone signals "both are built".
// resolverMu already makes the order unobservable; the point is that the
// "already cached?" check keys off the field written second, so the invariant
// survives if anyone later reaches for these without the lock. Publishing the
// slice first was how a concurrent cfResolverSet came to see the slice present,
// skip the build, and return a still-nil set.
func (s *Server) buildResolvers() []parser.Resolver {
	if s.resolversBuilt {
		return s.cachedResolvers
	}

	rules := slices.Clone(s.ComponentResolvers)
	if assumed := s.assumedConfig(); assumed != nil {
		rules = append(rules, assumed.ComponentResolvers...)
	}

	r := config.ParserResolvers(rules)
	r = append(r, resolve.BundledJavaStubResolver())

	// Discovery uses a private index: parsing startup files while holding
	// resolverMu must not re-enter the server's shared index locks.
	if s.discoveryDependencies == nil {
		s.discoveryDependencies = &resolve.DiscoveryDependencies{}
	}

	discovery := &resolve.Resolver{
		FS: resolve.TrackDiscoveryFS(s.FS, s.discoveryDependencies), Index: index.New(), WorkspaceFolders: s.searchRoots(),
		Mappings: s.Mappings, StartupFiles: s.StartupFiles, Resolvers: r,
	}
	r = discovery.BeanResolvers(s.BeanPaths)

	s.cachedResolverSet = parser.BuildResolverSet(r)
	s.cachedResolvers = r
	s.resolversBuilt = true

	return r
}

// assumedConfig is the configuration the session runs with when nothing names
// one: the framework the workspace's source is, read as the batch commands read
// it (config.Assumed). Nil when a config file or the editor's settings name the
// frameworks themselves, which then stand. Callers hold resolverMu.
func (s *Server) assumedConfig() *config.Resolved {
	if s.ConfigPath != "" || len(s.Frameworks) > 0 {
		return nil
	}

	if s.discoveryDependencies == nil {
		s.discoveryDependencies = &resolve.DiscoveryDependencies{}
	}

	discoveryFS := resolve.TrackDiscoveryFS(s.FS, s.discoveryDependencies)

	return config.Assumed(s.searchRoots(), discoveryFS.ReadFile, discoveryFS.ReadDir)
}

// effectiveFrameworks are the frameworks the session resolves with: the ones it
// was configured with, or the ones its source implies.
//
// It takes resolverMu, which guards the discovery dependencies assumedConfig
// records; getResolver, which holds it already, calls effectiveFrameworksLocked.
// A request reading them unlocked raced a resolver invalidated meanwhile (the
// workspace walk drops the resolver once the index is complete).
func (s *Server) effectiveFrameworks() []string {
	s.resolverMu.Lock()
	defer s.resolverMu.Unlock()

	return s.effectiveFrameworksLocked()
}

// effectiveFrameworksLocked is effectiveFrameworks for a caller holding
// resolverMu.
func (s *Server) effectiveFrameworksLocked() []string {
	if assumed := s.assumedConfig(); assumed != nil {
		return assumed.Frameworks
	}

	return s.Frameworks
}

// parseContent parses CFC content with all configured resolvers and link
// extraction, for the document cache: without its call sites (see below).
func (s *Server) parseContent(fileURI uri.URI, content string) *parser.ParseResult {
	return s.parseContentWith(fileURI, content, false)
}

// parseContentWith is parseContent, extracting call sites when calls is set.
func (s *Server) parseContentWith(fileURI uri.URI, content string, calls bool) *parser.ParseResult {
	s.ensureBeansLoaded()

	// A binary file opened by hand is a document like any other to the editor
	// but has no CFML in it: parse it as empty, not as source.
	if cfpath.IsBinary(content) {
		content = ""
	}

	// Links are not recorded (ExtractLinks): only the document-link request
	// reads them, once per content, from a parse that reads the file's
	// references alone (DocumentLinks); recording them would read every tag's
	// attributes on every reparse. The includes the index needs are recorded
	// by every parse's walk.
	//
	// The document cache does not extract calls: nothing reads them from
	// it but commands, which parse afresh (parseForCalls) or have
	// FuncCalls parse the one function they ask about. Extracting them on
	// every reparse was 30% of an edit outside a function on a
	// 58,000-line component, and half its memory. The types the editor
	// answers from are the same either way, which a comparison over
	// 23,279 corpus files confirmed.
	return s.getResolver().ParseFile(cfpath.FromURI(string(fileURI)), content, resolve.ParseSpec{Logger: s.log, Calls: calls})
}

// parseContentForIndex keeps the cheap signature pass for ordinary files,
// but managed beans need injected fields and generated getters in the index.
//
// A managed bean is parsed as a batch run indexes it (IndexSpec): typed by the
// configured resolvers, not by what another file's function declares it
// returns. The document parse did that, so its index entry depended on which
// files the parallel walk had indexed first, and differed from the scan's:
// Mura's cfobject.getBean came out returning `$any` in the editor alone, and
// every call on a bean fetched by a runtime name was then accepted unchecked.
func (s *Server) parseContentForIndex(fileURI uri.URI, content string) *parser.ParseResult {
	resolver := s.getResolver()
	if resolver.SetterLookup(cfpath.FromURI(string(fileURI))) != nil || resolver.ConstructorLookup(cfpath.FromURI(string(fileURI))) != nil {
		s.ensureBeansLoaded()

		if cfpath.IsBinary(content) {
			content = ""
		}

		return resolver.ParseFile(cfpath.FromURI(string(fileURI)), content, resolve.IndexSpec())
	}

	return resolver.ParseFile(cfpath.FromURI(string(fileURI)), content, resolve.ParseSpec{Shallow: true})
}

// readDiskFile reads path through the server's filesystem (vfs.ReadRegular on
// OS), refusing devices, FIFOs, sockets, and files above vfs.MaxFileSize,
// returning its text without an extra byte-to-string copy.
func (s *Server) readDiskFile(path string) (string, error) {
	if s.FS != nil {
		return vfs.ReadString(s.FS, path)
	}

	return (vfs.OS{}).ReadFileString(path)
}
