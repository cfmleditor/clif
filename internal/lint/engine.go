// Package lint provides the backend-agnostic lint engine interface, .cflintrc
// rule configuration loader, inline suppression matcher, native pure-Go rule
// runner, hybrid fallback runner, and parity comparison harness.
package lint

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	sitter "github.com/tree-sitter/go-tree-sitter"
	"go.lsp.dev/protocol"

	"github.com/cfmleditor/clif/internal/language"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
)

// Engine is a lint backend capable of linting files on disk, in-memory staged
// sources, or a single file for LSP diagnostics. *cflint.Runner satisfies this
// interface directly.
type Engine interface {
	Lint(ctx context.Context, files []string) (*report.Run, error)
	LintContent(ctx context.Context, sources []report.Source) (*report.Run, error)
	Scan(ctx context.Context, filePath string) ([]protocol.Diagnostic, error)
	ScanFiles(ctx context.Context, files []string) (map[string][]protocol.Diagnostic, error)
}

// Rule describes one native lint rule.
type Rule struct {
	// Code is the canonical rule identifier (e.g. "MISSING_VAR", "OUTPUT_ATTR").
	Code string
	// DefaultSeverity is the rule's default severity on the standard scale
	// (FATAL, CRITICAL, ERROR, WARNING, CAUTION, INFO, COSMETIC).
	DefaultSeverity string
	// Check inspects one file and returns any raw issues found. The runner
	// applies .cflintrc severity overrides, inline suppressions, and
	// minSeverity filtering automatically.
	Check func(fc *FileContext) []report.Issue
	// Experimental marks a rule in CFLint's "Experimental" group, which CFLint
	// never runs: not when a .cflintrc lists it, not with -configfile, not with
	// -rulegroups (1.5.17). Such a rule runs only when .clif.json's
	// linting.rules turns it on by name, so a project's clif findings match
	// what its CFLint-based CI reports. See .ai/docs/LINT-DECISIONS.md.
	Experimental bool
	// OptIn marks a rule that runs only where the lint config names it: in
	// an includes list (.cflintrc's, or .clif.json's linting.includes) or in
	// linting.rules. Without an includes list every other rule runs; an
	// opt-in rule does not (UNRESOLVED, which reads the whole workspace).
	OptIn bool
	// PostPass marks a meta-rule that inspects the results of the other rules
	// on the same file (such as UNUSED_SUPPRESSION and MISPLACED_SUPPRESSION)
	// and must run after all non-PostPass rules have finished.
	PostPass bool
}

// Registry holds a set of native lint rules keyed by uppercased rule code.
type Registry struct {
	mu    sync.RWMutex
	rules map[string]Rule
	order []string
}

// NewRegistry returns an empty rule registry.
func NewRegistry() *Registry {
	return &Registry{rules: make(map[string]Rule)}
}

// Register adds or replaces a rule in the registry.
func (r *Registry) Register(rule Rule) {
	code := strings.ToUpper(strings.TrimSpace(rule.Code))
	rule.Code = code

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.rules[code]; !exists {
		r.order = append(r.order, code)
	}

	r.rules[code] = rule
}

// Has reports whether the registry implements code.
func (r *Registry) Has(code string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	_, ok := r.rules[strings.ToUpper(strings.TrimSpace(code))]

	return ok
}

// Rules returns all registered rules in deterministic registration order.
func (r *Registry) Rules() []Rule {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Rule, 0, len(r.order))
	for _, code := range r.order {
		out = append(out, r.rules[code])
	}

	return out
}

// Codes returns all registered rule codes sorted alphabetically.
func (r *Registry) Codes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := slices.Clone(r.order)
	slices.Sort(out)

	return out
}

// DefaultRegistry is the global registry of native clif lint rules.
var DefaultRegistry = NewRegistry()

// FileContext provides parsed and raw representations of a single CFML file to
// native lint rules, lazily parsing the tree-sitter CST once per file.
type FileContext struct {
	Path     string
	Content  []byte
	RC       *RCConfig
	Resolver *resolve.Resolver
	// CFMLEngine is the engine the project runs on, from .clif.json's
	// cfmlEngine: "adobe", "lucee", or "" when unset. A rule about one
	// engine's behaviour skips the other's projects (CLOSURE_IN_TAG_CODE).
	CFMLEngine string
	// Unresolved reports the file's unresolved calls, for the rule
	// UNRESOLVED; nil when the run has no workspace to resolve against.
	Unresolved UnresolvedChecker

	// Populated by NativeRunner for PostPass rules, deferred UNRESOLVED checks,
	// and per-run workspace config lookup caches.
	suppressions      *LineSuppressions
	ranRules          map[string]bool
	noSuppress        bool
	deferPending      bool
	pendingUnresolved []UnresolvedFinding
	csrfGlobalCache   *sync.Map

	tokens tokenCache

	textOnce sync.Once
	text     string

	blankedOnce sync.Once
	blanked     string

	tagsOnce     sync.Once
	tagIndexOnce sync.Once
	allTags      []parser.CFTag
	tagsByKey    map[string][]parser.CFTag

	linesOnce sync.Once
	lines     []string

	lineTableOnce sync.Once
	lineTable     parser.LineTable

	regionsOnce sync.Once
	regions     []parser.Region
	queries     []parser.ScriptQuery // see scriptQueries

	parseOnce sync.Once
	parsed    *parser.ParseResult

	bodiesOnce sync.Once
	bodies     *spanIndex

	scopesOnce sync.Once
	scopes     []*funcScopeAnalysis

	unusedOnce sync.Once
	unused     []*unusedFuncAnalysis

	varSitesOnce sync.Once
	varSites     []varNameSite

	funcArgsOnce sync.Once
	funcArgs     []namedArg

	querySyntaxOnce sync.Once
	querySyntax     *querySyntaxAnalysis

	codeCallsOnce sync.Once
	codeCalls     []CodeCall

	tagUsesOnce sync.Once
	tagUses     []tagUse // see scriptTagUses

	unscopedOnce sync.Once
	unscoped     []unscopedUse

	taintOnce sync.Once
	taint     *fileTaintMap

	treeOnce sync.Once
	tree     *sitter.Tree

	scriptTreeOnce sync.Once
	scriptTree     *sitter.Tree
}

// CodeCall is one function or method call: in CFScript, in a tag's expression
// (<cfset>, <cfif>, <cfelseif>, <cfreturn>) or attribute, or between #...# in a
// string or in the text of a <cfoutput>, <cfquery> or <cfmail>.
type CodeCall struct {
	Name     string
	Offset   int
	ArgsText string
	// ArgsStart is where ArgsText starts in the file.
	ArgsStart int
	IsMember  bool
}

// CodeCalls returns all function and method calls in the file, computed once
// and cached on FileContext.
func (fc *FileContext) CodeCalls() []CodeCall {
	fc.codeCallsOnce.Do(func() {
		fc.codeCalls = collectCodeCalls(fc)
	})

	return fc.codeCalls
}

// functionScopes lazily analyzes every FunctionSpan in the file once so all
// scope rules (MISSING_VAR, IMPLICIT_SCOPE, ARG_VAR_CONFLICT, ARG_VAR_MIXED)
// share a single pass.
func (fc *FileContext) functionScopes() []*funcScopeAnalysis {
	fc.scopesOnce.Do(func() {
		src := fc.Text()
		spans := fc.ParseResult().FunctionSpans()
		out := make([]*funcScopeAnalysis, len(spans))

		for i := range spans {
			out[i] = analyzeFunctionScope(&fc.tokens, src, &spans[i])
		}

		fc.scopes = out
	})

	return fc.scopes
}

// unusedAnalyses lazily computes per-function unused-variable/argument analysis
// once so UNUSED_LOCAL_VARIABLE and UNUSED_METHOD_ARGUMENT share a single pass.
func (fc *FileContext) unusedAnalyses() []*unusedFuncAnalysis {
	fc.unusedOnce.Do(func() {
		src := fc.Text()
		spans := fc.ParseResult().FunctionSpans()
		out := make([]*unusedFuncAnalysis, 0, len(spans))

		for i := range spans {
			sp := &spans[i]
			if sp.Body < 0 || sp.End <= sp.Body {
				continue
			}

			out = append(out, analyzeFuncUnused(&fc.tokens, src, sp))
		}

		fc.unused = out
	})

	return fc.unused
}

// varNameSites lazily collects variable naming sites once so all 7 VAR_* rules
// share a single pass over the file.
func (fc *FileContext) varNameSites() []varNameSite {
	fc.varSitesOnce.Do(func() {
		fc.varSites = collectVarNameSites(fc)
	})

	return fc.varSites
}

// functionArgs lazily collects function argument declarations once so ARGUMENT_*
// naming rules share a single pass.
func (fc *FileContext) functionArgs() []namedArg {
	fc.funcArgsOnce.Do(func() {
		fc.funcArgs = collectAllFunctionArgs(fc)
	})

	return fc.funcArgs
}

// querySyntaxAnalysis lazily scans SQL query bodies once so SQL_SEMICOLON,
// SQL_COMMENT, and future query-syntax rules share a single pass over the file.
func (fc *FileContext) querySyntaxAnalysis() *querySyntaxAnalysis {
	fc.querySyntaxOnce.Do(func() {
		fc.querySyntax = analyzeQuerySyntax(fc)
	})

	return fc.querySyntax
}

// ParseResult lazily parses the file with clif's internal parser and caches
// the result (including FunctionSpans) for rules that inspect function scopes.
func (fc *FileContext) ParseResult() *parser.ParseResult {
	fc.parseOnce.Do(func() {
		// KeepVars: several rules read AllVars, which parses the file again
		// when the first parse did not keep them.
		fc.parsed = parser.ParseWithOptions(cfpath.ToURI(fc.Path), fc.Text(), &parser.ParseOptions{KeepVars: true})
	})

	return fc.parsed
}

// functionBodies indexes the file's function spans once, for rules that ask
// whether an offset is inside a function's body.
func (fc *FileContext) functionBodies() *spanIndex {
	fc.bodiesOnce.Do(func() {
		fc.bodies = newSpanIndex(fc.ParseResult().FunctionSpans())
	})

	return fc.bodies
}

// Text returns Content as a string, cached once per file.
func (fc *FileContext) Text() string {
	fc.textOnce.Do(func() {
		if fc.text == "" && len(fc.Content) > 0 {
			fc.text = string(fc.Content)
		}
	})

	return fc.text
}

// BlankedText returns Text with every <!--- ---> comment blanked to spaces
// (preserving offsets and line breaks), cached once per file.
func (fc *FileContext) BlankedText() string {
	fc.blankedOnce.Do(func() {
		fc.blanked = blankComments(fc.Regions(), fc.Text())
	})

	return fc.blanked
}

// Tags returns every <cf...> tag in the file matching names (any <cf...> tag
// when names is empty), in source order. The underlying full-file tag scan runs
// at most once per FileContext and is shared across all rules.
func (fc *FileContext) Tags(names ...string) []parser.CFTag {
	fc.tagsOnce.Do(func() {
		src := fc.Text()

		var all []parser.CFTag

		if fc.IsScript() {
			for _, r := range fc.Regions() {
				if r.Kind != parser.RegionTag {
					continue
				}

				for _, t := range parser.CFTags(r.Text) {
					t.Start += r.Offset
					t.End += r.Offset
					all = append(all, t)
				}
			}
		} else {
			all = parser.CFTags(src)
		}

		fc.allTags = all
	})

	switch len(names) {
	case 0:
		return fc.allTags
	case 1:
		// A full or multi-name walk only uses source order. Build the
		// secondary index only when a rule requests a single name.
		fc.tagIndexOnce.Do(func() {
			if len(fc.allTags) == 0 {
				return
			}

			byKey := make(map[string][]parser.CFTag, 16)
			for _, t := range fc.allTags {
				byKey[t.Name] = append(byKey[t.Name], t)
			}

			fc.tagsByKey = byKey
		})

		return fc.tagsByKey[strings.ToLower(names[0])]
	}

	var out []parser.CFTag

	for _, t := range fc.allTags {
		for _, want := range names {
			if strings.EqualFold(t.Name, want) {
				out = append(out, t)

				break
			}
		}
	}

	return out
}

// LineTable returns the file's LineTable for O(log N) offset -> line mapping.
func (fc *FileContext) LineTable() parser.LineTable {
	fc.lineTableOnce.Do(func() {
		fc.lineTable = parser.NewLineTable(fc.Text())
	})

	return fc.lineTable
}

// Pos1 converts a 0-based byte offset into 1-based (line, column). The column
// counts UTF-16 units, as CFLint, an editor and SARIF do: counted in bytes, it
// was past the place on a line holding an accented letter or a dash before it.
func (fc *FileContext) Pos1(offset int) (line, col int) {
	lt := fc.LineTable()
	l := lt.LineOf(offset)
	start, _ := lt.Start(l)

	return l + 1, lex.UTF16Len(fc.Text()[start:max(start, min(offset, len(fc.Text())))]) + 1
}

// Line1 is the 1-based line of a 0-based byte offset.
func (fc *FileContext) Line1(offset int) int {
	return fc.LineTable().LineOf(offset) + 1
}

// IssueAt constructs a single-location report.Issue at byte offset.
func (fc *FileContext) IssueAt(offset int, msg, variable string) report.Issue {
	line, col := fc.Pos1(offset)

	return report.Issue{
		Message: msg,
		Locations: []report.Location{{
			File:     fc.Path,
			FileName: filepath.Base(fc.Path),
			Line:     line,
			Column:   col,
			Message:  msg,
			Variable: variable,
			Offset:   offset,
		}},
	}
}

// Lines returns the file split into lines (with trailing \r trimmed).
func (fc *FileContext) Lines() []string {
	fc.linesOnce.Do(func() {
		raw := strings.Split(fc.Text(), "\n")
		for i, l := range raw {
			raw[i] = strings.TrimSuffix(l, "\r")
		}

		fc.lines = raw
	})

	return fc.lines
}

// Tree lazily parses Content with tree-sitter-cfml (CFScript for .cfs, CFML
// for .cfm/.cfc) and returns the CST. Callers must not Close the returned tree;
// FileContext.Close owns its lifetime.
func (fc *FileContext) Tree() *sitter.Tree {
	fc.treeOnce.Do(func() {
		g := language.CFML
		if strings.EqualFold(filepath.Ext(fc.Path), ".cfs") {
			g = language.CFScript
		}

		fc.tree = language.Parse(g, fc.Content, nil)
	})

	return fc.tree
}

// ScriptTree is Content parsed as CFScript throughout, for a file IsScript says
// is script: the CFML grammar holds one as a single piece of text. Callers must
// not Close it, as with Tree.
func (fc *FileContext) ScriptTree() *sitter.Tree {
	fc.scriptTreeOnce.Do(func() {
		fc.scriptTree = language.Parse(language.CFScript, fc.Content, nil)
	})

	return fc.scriptTree
}

// Close releases any native resources held by the FileContext (such as the
// tree-sitter CST).
func (fc *FileContext) Close() {
	if fc.tree != nil {
		fc.tree.Close()
		fc.tree = nil
	}

	if fc.scriptTree != nil {
		fc.scriptTree.Close()
		fc.scriptTree = nil
	}
}
