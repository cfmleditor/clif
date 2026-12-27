package server

import (
	// The standard library on purpose, where the LSP wire and every request
	// handler use encoding/json/v2. v2 matches field names case-sensitively, so
	// a key a user spelled with the wrong case in .clif.json would be
	// dropped in silence, and it rejects duplicate members where stdlib takes
	// the last — both breaking for a hand-written config file. Pinned by
	// TestConfigDecodingStaysOnTheStandardLibrary in internal/config.
	"encoding/json"
	"path/filepath"

	"github.com/cfmleditor/clif/internal/config"
	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
)

// configureSession applies the configuration this session runs with: the
// governing .clif.json, merged with the editor's initializationOptions,
// applied exactly once.
//
// The governing file is the nearest one to the workspace roots the editor
// reported, and the daemon's own (s.ConfigPath) only when that walk finds
// nothing. The two are usually the same file and often are not both present:
// the daemon walks up from the process's working directory, which for an IDE
// that sets none is wherever it was launched from, while a project's own
// config sits under the folder the editor opened. Preferring the session's
// walk is what keeps a project config from being masked by whichever one the
// daemon happened to pass on its way up.
//
// initializationOptions are merged whatever happens, including when no file
// can be read at all: for a client with no config file to write — the IntelliJ
// plugin sends every formatter setting this way — they are the entire
// configuration, and dropping them silently is the one failure this path
// cannot afford.
//
// Applying once matters because applyConfig appends resolvers and keeps the
// first map it is given. A daemon session arrives with those fields already
// filled from Settings, so they are cleared first and the merged result — the
// same file, plus the editor's gaps — replaces them exactly.
func (s *Server) configureSession(editorCfg *config.JSON) {
	baseDir := ""
	if roots := s.editorRoots(); len(roots) > 0 {
		baseDir = roots[0]
	}

	path, fileCfg := s.governingConfig()

	if fileCfg == nil && editorCfg == nil {
		return
	}

	if fileCfg != nil {
		s.lintConfigPath = filepath.Clean(path)
	}

	// Before the paths below are resolved in place: applyConfigChange keys a
	// freshly read file and the editor's settings the same way.
	s.configKey = s.sessionConfigKey(fileCfg)

	if editorCfg != nil && editorCfg.Linting != nil {
		l := *editorCfg.Linting

		s.mu.Lock()
		s.editorLinting = &l
		s.mu.Unlock()
	}

	// Relative paths are meaningless once the two sides are merged, since they
	// no longer share a base directory — resolve each against its own before
	// combining. ResolvePaths passes absolute values through untouched.
	if editorCfg != nil {
		editorCfg.Mappings = config.ResolveMappings(editorCfg.Mappings, baseDir)
		editorCfg.StartupFiles = config.ResolvePathList(editorCfg.StartupFiles, baseDir)
		editorCfg.BeanPaths = config.ResolvePaths(editorCfg.BeanPaths, baseDir)
		editorCfg.CustomTagPaths = config.ResolveCustomTagPaths(editorCfg.CustomTagPaths, baseDir)
	}

	dir := baseDir

	if fileCfg != nil {
		// A standalone server may have been started outside the workspace.
		// Use the project's debug setting before attaching the editor's sink.
		if fileCfg.Debug {
			s.log = cflog.NewLogger(true)
		}

		dir = filepath.Dir(path)
		fileCfg.Mappings = config.ResolveMappings(fileCfg.Mappings, dir)
		fileCfg.StartupFiles = config.ResolvePathList(fileCfg.StartupFiles, dir)
		fileCfg.BeanPaths = config.ResolvePaths(fileCfg.BeanPaths, dir)
		fileCfg.CustomTagPaths = config.ResolveCustomTagPaths(fileCfg.CustomTagPaths, dir)

		s.log.Info("loaded config from workspace", cflog.String("path", path))
	} else {
		s.log.Info("no .clif.json found; using editor initializationOptions")
	}

	merged := config.Merge(editorCfg, fileCfg)

	// Every optional block a config can leave out, remembered so it can be put
	// back if this config does not mention it.
	//
	// config.Resolve turns an absent block into that block's defaults, which is
	// right for a session configured from one file and wrong for this path: the
	// daemon has already applied the config it started from, and applying
	// defaults over the top erases it. A workspace-root config with no
	// `features` block silently switched every feature back on, whatever the
	// config the daemon was started with said — which is how a switch could read
	// off in the file and on in the server.
	//
	// Formatting had this treatment already, for its own reason (an absent block
	// resolves to WhitespaceOnly=false, the formatter's safety guard off). The
	// others did not, so they lost the setting rather than turning a guard off,
	// which is quieter and was not noticed.
	prev := s.optionalBlocks()

	s.WorkspaceFolders = nil
	s.IndexGlobs = nil
	s.Mappings = nil
	s.ExpressionMappings = nil
	s.ServicePropertyResolvers = nil
	s.ComponentResolvers = nil
	s.PropertyResolvers = nil
	s.BeanPaths = nil
	s.CustomTagPaths = nil
	s.Frameworks = nil

	// A config read from a file is resolved as a file is, which maps the folder
	// holding it under its own name; one the editor sent has no folder to name.
	resolved := config.Resolve(merged, dir)
	if fileCfg != nil {
		resolved = config.ResolveFile(merged, path)
	}

	s.applyConfig(resolved)
	s.restoreUnmentionedBlocks(merged, &prev)
}

// optionalBlockState is what a config can leave out, and what has to survive a
// config that does.
type optionalBlockState struct {
	CallerInferenceLimits    config.CallerInferenceLimits
	Formatting               config.ResolvedFormatting
	Features                 config.ResolvedFeatures
	Linting                  bool
	LintMinSeverity          string
	LintEngine               string
	LintIncludes             []string
	LintRules                map[string]string
	LintParameters           map[string]any
	LintExcludeFiles         []string
	References               bool
	TagSnippets              bool
	FunctionSnippets         bool
	GlobalFunctionResolution bool
	DocBlock                 config.ResolvedDocBlock
	KnownIssues              []config.KnownIssues
	Check                    config.ResolvedCheck
	DebuggerPathMaps         []config.PathMap
}

func (s *Server) optionalBlocks() optionalBlockState {
	return optionalBlockState{
		CallerInferenceLimits:    s.CallerInferenceLimits,
		Formatting:               s.Formatting,
		Features:                 s.Features,
		Linting:                  s.Linting,
		LintMinSeverity:          s.LintMinSeverity,
		LintEngine:               s.LintEngine,
		LintIncludes:             s.LintIncludes,
		LintRules:                s.LintRules,
		LintParameters:           s.LintParameters,
		LintExcludeFiles:         s.LintExcludeFiles,
		References:               s.References,
		TagSnippets:              s.TagSnippets,
		FunctionSnippets:         s.FunctionSnippets,
		GlobalFunctionResolution: s.GlobalFunctionResolution,
		DocBlock:                 s.DocBlock,
		KnownIssues:              s.KnownIssues,
		Check:                    s.Check,
		DebuggerPathMaps:         s.DebuggerPathMaps,
	}
}

// restoreUnmentionedBlocks puts back every setting whose block this config did
// not contain.
//
// Per block, not per field: a block that is present is taken whole, because
// within one block config.Merge has already decided what an absent key means.
// What it cannot express is a block that was never written at all, which is the
// difference between "this config turns the feature on" and "this config has
// nothing to say about the feature".
func (s *Server) restoreUnmentionedBlocks(merged *config.JSON, prev *optionalBlockState) {
	if merged.CallerInferenceLimits == nil {
		s.CallerInferenceLimits = prev.CallerInferenceLimits
	}

	if merged.Formatting == nil {
		s.Formatting = prev.Formatting
	}

	if merged.Features == nil {
		s.Features = prev.Features
	}

	if merged.Linting == nil {
		s.Linting = prev.Linting
		s.LintMinSeverity = prev.LintMinSeverity
		s.LintEngine = prev.LintEngine
		s.LintIncludes = prev.LintIncludes
		s.LintRules = prev.LintRules
		s.LintParameters = prev.LintParameters
		s.LintExcludeFiles = prev.LintExcludeFiles
	}

	if merged.References == nil {
		s.References = prev.References
	}

	// A config without the block still resolves to the implicit reports, so
	// there is only something to put back when the session had its own list.
	if merged.KnownIssues == nil && len(prev.KnownIssues) > 0 {
		s.KnownIssues = prev.KnownIssues
	}

	if merged.DocBlock == nil {
		s.DocBlock = prev.DocBlock
	}

	// Only clif check reads it, but a session's copy of the config should not
	// lose it to a config that leaves it out.
	if merged.Check == nil {
		s.Check = prev.Check
	}

	// Only clif debug reads it, but a session's copy should not lose it either.
	if merged.Debugger == nil {
		s.DebuggerPathMaps = prev.DebuggerPathMaps
	}

	if merged.Completions == nil {
		s.TagSnippets = prev.TagSnippets
		s.FunctionSnippets = prev.FunctionSnippets
		s.GlobalFunctionResolution = prev.GlobalFunctionResolution
	}
}

// governingConfig finds the .clif.json this session should run with, and
// returns its path alongside it. Nil when there is none to be had.
func (s *Server) governingConfig() (string, *config.JSON) {
	for _, root := range s.editorRoots() {
		if p, cfg := s.findConfigUpwards(root); cfg != nil {
			return p, cfg
		}
	}

	if s.ConfigPath != "" {
		if cfg := s.readConfigFile(s.ConfigPath); cfg != nil {
			return s.ConfigPath, cfg
		}

		s.log.Warn("the daemon's config file is no longer readable", cflog.String("path", s.ConfigPath))
	}

	return "", nil
}

// editorConfig decodes the client's initializationOptions, which carry the
// same shape as .clif.json. Editors that expose no way to set them (or
// set nothing) send an empty value, which yields nil.
//
// Debug logging is enabled only by the on-disk configuration.
func (s *Server) editorConfig(raw protocol.LSPAny) *config.JSON {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}

	var cfg config.JSON
	if err := json.Unmarshal(raw, &cfg); err != nil {
		s.log.Warn("ignoring unparseable initializationOptions", cflog.Err(err))

		return nil
	}

	s.log.Info("loaded config from editor initializationOptions")

	return &cfg
}

// readConfigFile parses one .clif.json, or returns nil if it is missing
// or unreadable as config.
func (s *Server) readConfigFile(path string) *config.JSON {
	data, err := s.FS.ReadFile(path)
	if err != nil {
		return nil
	}

	var cfg config.JSON
	if err := json.Unmarshal(data, &cfg); err != nil {
		s.log.Warn("ignoring unparseable config", cflog.String("path", path), cflog.Err(err))

		return nil
	}

	for _, problem := range config.Problems(data) {
		s.log.Warn("config problem: "+problem, cflog.String("path", path))
	}

	return &cfg
}

// findConfigUpwards walks from dir towards the filesystem root, returning the
// first readable, parseable .clif.json it finds along with its path. A
// file that exists but does not parse is skipped rather than aborting the
// walk, so one malformed config cannot mask a valid one further up.
//
// Walking upwards matches what daemon.FindConfig does for the daemon-mode
// startup path. Checking only the root directory itself meant a config that
// daemon mode picks up happily was invisible in standalone mode, which
// silently dropped mappings, resolvers, and linting depending only on which
// mode the editor happened to start.
//
// A config file another local user could have written is skipped and the walk
// goes on (config.TrustedCandidates).
func (s *Server) findConfigUpwards(dir string) (string, *config.JSON) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", nil
	}

	for {
		for _, p := range config.TrustedCandidates(d, s.FS.Stat, s.skipUntrustedConfig) {
			if cfg := s.readConfigFile(p); cfg != nil {
				return p, cfg
			}
		}

		parent := filepath.Dir(d)
		if parent == d {
			return "", nil
		}

		d = parent
	}
}

// skipUntrustedConfig logs a config file findConfigUpwards would not read.
func (s *Server) skipUntrustedConfig(path, reason string) {
	s.log.Warn("ignoring config file another user could have written",
		cflog.String("path", path), cflog.String("reason", reason))
}

func (s *Server) applyConfig(r *config.Resolved) {
	s.invalidateResolver()
	s.CallerInferenceLimits = r.CallerInferenceLimits

	// The config's own workspace folders and index globs, as a daemon session has
	// always had them; an editor that sent none still indexes its own roots.
	if len(r.WorkspaceFolders) > 0 && len(s.WorkspaceFolders) == 0 {
		s.WorkspaceFolders = r.WorkspaceFolders
	}

	if len(r.IndexGlobs) > 0 && len(s.IndexGlobs) == 0 {
		s.IndexGlobs = r.IndexGlobs
	}

	if len(r.Mappings) > 0 && len(s.Mappings) == 0 {
		s.Mappings = r.Mappings
	}

	if len(r.StartupFiles) > 0 && len(s.StartupFiles) == 0 {
		s.StartupFiles = r.StartupFiles
	}

	if len(r.ExpressionMappings) > 0 && len(s.ExpressionMappings) == 0 {
		s.ExpressionMappings = r.ExpressionMappings
	}

	if len(r.ServicePropertyResolvers) > 0 && len(s.ServicePropertyResolvers) == 0 {
		s.ServicePropertyResolvers = r.ServicePropertyResolvers
	}

	if r.Routes.Enabled() && !s.Routes.Enabled() {
		s.Routes = r.Routes
	}

	if len(r.CodeMap.Entry)+len(r.CodeMap.Utility) > 0 && len(s.CodeMap.Entry)+len(s.CodeMap.Utility) == 0 {
		s.CodeMap = r.CodeMap
	}

	if len(r.KnownIssues) > 0 && len(s.KnownIssues) == 0 {
		s.KnownIssues = r.KnownIssues
	}

	s.ComponentResolvers = append(s.ComponentResolvers, r.ComponentResolvers...)
	s.PropertyResolvers = append(s.PropertyResolvers, r.PropertyResolvers...)

	if len(r.BeanPaths) > 0 && len(s.BeanPaths) == 0 {
		s.BeanPaths = r.BeanPaths
	}

	if len(r.CustomTagPaths) > 0 && len(s.CustomTagPaths) == 0 {
		s.CustomTagPaths = r.CustomTagPaths
	}

	if len(r.Frameworks) > 0 && len(s.Frameworks) == 0 {
		s.Frameworks = r.Frameworks
	}

	s.Features = r.Features
	s.Linting = r.Linting
	s.LintMinSeverity = r.LintMinSeverity
	s.LintEngine = r.LintEngine
	s.LintIncludes = r.LintIncludes
	s.LintRules = r.LintRules
	s.LintParameters = r.LintParameters
	s.LintExcludeFiles = r.LintExcludeFiles
	s.References = r.References
	s.TagSnippets = r.TagSnippets
	s.FunctionSnippets = r.FunctionSnippets
	s.GlobalFunctionResolution = r.GlobalFunctionResolution
	s.DocBlock = r.DocBlock
	s.Formatting = r.Formatting
	s.CFMLEngine = r.CFMLEngine

	if len(r.DebuggerPathMaps) > 0 && len(s.DebuggerPathMaps) == 0 {
		s.DebuggerPathMaps = r.DebuggerPathMaps
	}
}
