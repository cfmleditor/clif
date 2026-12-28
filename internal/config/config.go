// Package config defines the shared .clif.json configuration types.
package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/route"
)

// CodeMap is the "codemap" block of .clif.json.
//
// These are properties of the codebase, not of one invocation: which directories
// hold code a runner invokes, which components are infrastructure. Keeping them in
// config rather than on a command line means every person and every tool that
// builds the map describes the same codebase — a map built without them reports
// different dead code and a different set of hubs, and nothing about the result
// says which run was configured correctly.
//
// It lives here rather than in internal/codemap because internal/config is the
// leaf every other package reads: codemap imports parser, and parser's tests
// import config, so config importing codemap is a cycle.
type CodeMap struct {
	// Entry marks files as entry points by path, for code a runner invokes by a
	// constructed name — release scripts, scheduled tasks, plugin directories.
	Entry []string `json:"entry,omitempty"`

	// Utility marks files as infrastructure rather than application code: the
	// logging, the PDF writer, the context accessor every request touches. They
	// are marked, never excluded — see codemap.Options.UtilityGlobs.
	Utility []string `json:"utility,omitempty"`

	// HideUtility opens a generated HTML report with utility code switched off.
	// The toggle is still there and the nodes are still in the page.
	HideUtility bool `json:"hideUtility,omitempty"`
}

// Set reports whether the block sets anything.
func (c *CodeMap) Set() bool { return len(c.Entry)+len(c.Utility) > 0 || c.HideUtility }

// JSON is the on-disk shape of .clif.json.
type JSON struct {
	// CallerInferenceLimits optionally bounds batch caller-based argument inference.
	CallerInferenceLimits *CallerInferenceLimits `json:"callerInferenceLimits,omitempty"`
	WorkspaceName         string                 `json:"workspaceName"`
	// CFMLEngine names the CFML engine the project runs on: "adobe" or "lucee". Unset means unspecified, and engine-specific tools
	// (clif debug) then detect it from the server they connect to.
	CFMLEngine string `json:"cfmlEngine"`
	// Debugger holds what clif debug needs to know about where this project
	// lives on the server it debugs. See DebuggerConfig.
	Debugger            *DebuggerConfig   `json:"debugger,omitempty"`
	WorkspacePaths      []string          `json:"workspacePaths"`
	WorkspaceIndexGlobs []string          `json:"workspaceIndexGlobs"`
	Mappings            map[string]string `json:"mappings"`
	ExpressionMappings  map[string]string `json:"expressionMappings"`
	// StartupFiles names templates that set up shared-scope variables for the
	// whole workspace — a bootstrap included by every application, say.
	// Their REQUEST, SESSION, APPLICATION and SERVER assignments type a
	// variable no nearer assignment types. Paths are relative to the config.
	StartupFiles []string `json:"startupFiles"`
	// ServicePropertyResolvers maps a "@serviceproperty" annotation kind (e.g. "package",
	// "service", "controller") to a dot-path template containing "${name}". Recognizes
	// "<!--- @serviceproperty varName kind|name --->" comments as documenting the real
	// component type of a generically-typed (e.g. <cfargument type="struct">) dependency.
	// E.g. {"service": "acmeweb.packages.${name}.service"} turns "@serviceproperty
	// objGLJournal service|gljournal" into a ComponentRef for objGLJournal pointing at
	// "acmeweb.packages.gljournal.service".
	ServicePropertyResolvers map[string]string `json:"servicePropertyResolvers"`

	// Routes describes a framework's convention for turning a dotted route string
	// into a component, a method and a view file. Static analysis cannot follow a
	// dispatcher, so without it every controller method in a routed application
	// looks uncalled and every view unreferenced. See internal/route.
	Routes route.Config `json:"routes"`

	// CodeMap holds the entry and utility globs the `graph` command uses. They
	// describe the codebase rather than one invocation, so they belong beside the
	// mappings and resolvers rather than on a command line somebody has to
	// remember to repeat.
	CodeMap CodeMap `json:"codemap"`

	// KnownIssues lists files of documented findings — known issues, TODOs, a
	// baseline of unresolved calls — whose entries the server publishes as
	// diagnostics, so they appear in an editor's problems panel. See
	// KnownIssuesConfig, and internal/knownissues for the format.
	KnownIssues *KnownIssuesConfig `json:"knownIssues"`

	// Frameworks names the framework presets the project uses — "coldbox"
	// — each adding the resolvers and implicit base components that framework
	// implies. See frameworks.go.
	Frameworks []string `json:"frameworks"`

	ComponentResolvers []Resolver        `json:"componentResolvers"`
	PropertyResolvers  []PropResolver    `json:"propertyResolvers"`
	BeanPaths          map[string]string `json:"beanPaths"`
	// CustomTagPaths are the directories the server searches for custom
	// tags, beyond the caller's own directory and this.customTagPaths. See
	// CustomTagPath.
	CustomTagPaths []CustomTagPath `json:"customTagPaths"`
	// JavaStubsPath is the dot-path prefix under which java stub CFCs live
	// (e.g. "acmeweb.packages.acme.javastubs"). When set, createObject("java",
	// "X") calls are automatically resolved to "<JavaStubsPath>.X" without
	// needing a hand-written componentResolver for the pattern.
	JavaStubsPath string       `json:"javaStubsPath"`
	Formatting    *Formatting  `json:"formatting"`
	Linting       *Linting     `json:"linting"`
	Completions   *Completions `json:"completions"`
	References    *References  `json:"references"`
	Features      *Features    `json:"features"`
	DocBlock      *DocBlock    `json:"docBlock"`
	// Check is what `clif check` runs and what fails it. See check.go.
	Check *Check `json:"check"`
	Debug bool   `json:"debug"`
}

// KnownIssuesConfig is the knownIssues block: the scope and severity its
// files inherit, and the files.
//
//	"knownIssues": {
//	  "scope": "open",
//	  "severity": "warning",
//	  "files": ["docs/todo.txt", {"file": "x.txt", "scope": "workspace", "severity": "inherit"}]
//	}
type KnownIssuesConfig struct {
	// Scope is "open" (the default): a file's entries are published only
	// while it is open, so a long list informs the file being worked on
	// rather than filling the problems panel. "workspace" publishes every
	// entry at startup, so the panel lists the whole project's.
	Scope string `json:"scope"`
	// Severity is error, warning (the default), information or hint. Warning
	// is the least severe level every editor's problems panel lists: Zed's lists
	// only errors and warnings, and VS Code's leaves out hints.
	Severity string        `json:"severity"`
	Files    []KnownIssues `json:"files"`
}

// KnownIssues is one known-issues file and how its entries are reported.
type KnownIssues struct {
	File string `json:"file"`
	// Severity is as KnownIssuesConfig's; empty or "inherit" takes the
	// block's. A [severity CODE] tag on an entry overrides it.
	Severity string `json:"severity"`
	// Source labels the diagnostics, "known issue" when empty.
	Source string `json:"source"`
	// Scope is as KnownIssuesConfig's; empty or "inherit" takes the block's.
	Scope string `json:"scope"`
	// Generate marks a file the server writes, so it is regenerated rather
	// than kept by hand: "unresolved" is the unresolved call report,
	// rewritten by the clif.exportUnresolved command and by
	// `clif unresolved --write`; "cflint" is a CFLint run over the
	// whole project, rewritten by clif.exportCFLint. Several files of one
	// kind split the report by directory; see GenerateTargets.
	//
	// A cflint file's entries are labelled cflint, and give way per file to a
	// live CFLint run: once a file is linted on save, its entries from the file
	// are hidden, so no issue is listed twice.
	Generate string `json:"generate"`
}

// The kinds of generated known-issues file. GenerateCFLint is the legacy alias
// for GenerateLint, still accepted in configs.
const (
	GenerateUnresolved = "unresolved"
	GenerateLint       = "lint"
	GenerateCFLint     = "cflint"
)

func normalizeGenerateKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == GenerateCFLint {
		return GenerateLint
	}

	return k
}

// IsGenerated reports whether k is regenerated as kind.
func (k *KnownIssues) IsGenerated(kind string) bool {
	return normalizeGenerateKind(k.Generate) == normalizeGenerateKind(kind)
}

// GenerateTargets returns the files a kind of report is written to: the
// resolved knownIssues entries marked generate kind, or, when none is, that
// kind's default file in configDir. Each file receives the findings under its
// own directory, so a config over several projects can keep one report in
// each of them.
func GenerateTargets(list []KnownIssues, kind, configDir string) []string {
	var out []string

	for i := range list {
		k := &list[i]

		if k.IsGenerated(kind) && !slices.Contains(out, k.File) {
			out = append(out, k.File)
		}
	}

	if len(out) == 0 && configDir != "" {
		if p := defaultReport(configDir, kind); p != "" {
			out = append(out, p)
		}
	}

	return out
}

// UnmarshalJSON accepts a bare path for the common case.
func (k *KnownIssues) UnmarshalJSON(b []byte) error {
	var path string
	if json.Unmarshal(b, &path) == nil {
		*k = KnownIssues{File: path}

		return nil
	}

	type plain KnownIssues

	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}

	*k = KnownIssues(p)

	return nil
}

// Inherit is the scope or severity value that takes the knownIssues block's.
// Leaving the key out does the same, and the implicit reports are given it.
const Inherit = "inherit"

// The knownIssues block's defaults.
const (
	defaultKnownIssuesScope    = "open"
	defaultKnownIssuesSeverity = "warning"
)

// ResolveKnownIssues flattens the knownIssues block into its files, each made
// absolute against dir, the config file's directory, with its scope and
// severity settled: a file's own, or the block's when it sets none or
// "inherit", or the defaults, open and warning, when the block sets none
// either. Entries that name no file are dropped.
//
// The generated reports' default files are implicit: an entry naming one
// without a generate kind takes that file's kind, so a bare path is enough to
// set its scope or severity, and a kind no entry is marked with gets its
// default file added, inheriting the block's scope and severity. A config with no knownIssues
// at all therefore shows .clif-unresolved.txt and .clif-cflint.txt (or their
// legacy .cfmleditor- names; see defaultReport) when they exist, and an export writes them where they will be picked up. A
// file that does not exist publishes nothing.
func ResolveKnownIssues(block *KnownIssuesConfig, dir string) []KnownIssues {
	var b KnownIssuesConfig
	if block != nil {
		b = *block
	}

	scope := settle(b.Scope, defaultKnownIssuesScope)
	severity := settle(b.Severity, defaultKnownIssuesSeverity)

	var out []KnownIssues

	for i := range b.Files {
		k := b.Files[i] // a copy: edited below, and kept

		if strings.TrimSpace(k.File) == "" {
			continue
		}

		k.File = abspath.From(dir, filepath.FromSlash(k.File))

		k.File = filepath.Clean(k.File)
		k.Scope = settle(k.Scope, scope)
		k.Severity = settle(k.Severity, severity)

		if strings.TrimSpace(k.Generate) == "" {
			if kind, ok := isDefaultReport(k.File, dir); ok {
				k.Generate = kind
			}
		} else {
			k.Generate = normalizeGenerateKind(k.Generate)
		}

		out = append(out, k)
	}

	if dir == "" {
		return out
	}

	for _, kind := range []string{GenerateUnresolved, GenerateLint} {
		if !slices.ContainsFunc(out, func(k KnownIssues) bool { return k.IsGenerated(kind) }) {
			out = append(out, KnownIssues{
				File:     defaultReport(dir, kind),
				Generate: kind,
				Scope:    settle(Inherit, scope),
				Severity: settle(Inherit, severity),
			})
		}
	}

	return out
}

// settle is v, lowercased, or parent when v is empty or "inherit".
func settle(v, parent string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || v == Inherit {
		return parent
	}

	return v
}

// Resolver maps a call pattern to a component path.
type Resolver struct {
	Match    string `json:"match"`
	Resolve  string `json:"resolve"`
	Prefix   string `json:"prefix"`
	NoFollow bool   `json:"noFollow"`
	// Anchored requires prefix to appear at the start of the call expression
	// instead of anywhere inside it, so a resolver cannot claim an unrelated
	// identifier that merely contains its prefix.
	Anchored bool `json:"anchored"`
	// DynamicIfMissing treats a component this resolver produces that names no
	// file as dynamic rather than reporting it missing. For a broad catch-all
	// such as get$1(): see parser.Resolver.
	DynamicIfMissing bool `json:"dynamicIfMissing"`
	// NameOnly says what a variable of that name holds, and nothing about
	// what a call on it returns: see parser.Resolver.
	NameOnly bool `json:"nameOnly"`
	// Call is a match written as the call it recognises instead of a pattern:
	// see CallMatch. A rule has Match or Call, and Call wins.
	Call *CallMatch `json:"call,omitempty"`
	// Matcher is the match of a built-in rule, written as code instead of a
	// pattern; a configuration's own rules have Match or Call.
	Matcher parser.Matcher `json:"-"`
}

// CallMatch recognises a call whose argument is a string, such as
// `getBean( "userService" )`, and captures the string for the rule's `$1`. The
// call must end the expression, so `getBean( "a" ).run()` is a call of run on
// what getBean returns, not a getBean call. It is what a pattern for the same
// call needed a regular expression to say.
type CallMatch struct {
	// Function is the name of the function called.
	Function string `json:"function"`
	// NamedArgument allows the string to be given by name, `getBean( name = "x" )`.
	NamedArgument bool `json:"namedArgument"`
	// MoreArguments allows further arguments after the string.
	MoreArguments bool `json:"moreArguments"`
}

func (c *CallMatch) matcher() parser.Matcher {
	named := parser.NoNamedArg
	if c.NamedArgument {
		named = parser.AnyNamedArg
	}

	return &parser.LiteralCall{Func: c.Function, Named: named, Form: parser.IDPath, Rest: c.MoreArguments}
}

// MatchText is how the rule's match reads in a listing: its pattern, or what
// its matcher recognises.
func (r *Resolver) MatchText() string {
	if r.Matcher != nil {
		return r.Matcher.String()
	}

	return r.Match
}

// Parser is the resolver as the parser and resolver use it. Every
// config-to-parser conversion goes through here, so a field added to one
// reaches the other everywhere at once.
func (r *Resolver) Parser() parser.Resolver {
	matcher, prefix := r.Matcher, r.Prefix
	if r.Call != nil && r.Call.Function != "" && matcher == nil {
		matcher = r.Call.matcher()
		if prefix == "" {
			prefix = r.Call.Function
		}
	}

	if prefix == "" && matcher == nil {
		prefix = matchStart(r.Match)
	}

	return parser.Resolver{
		Match: r.Match, Resolve: r.Resolve, Prefix: prefix, Matcher: matcher,
		NoFollow: r.NoFollow, Anchored: r.Anchored, DynamicIfMissing: r.DynamicIfMissing, NameOnly: r.NameOnly,
	}
}

// matchStart is the name a match begins with, `getBean` of `getBean("$1")` and
// `get` of `get$1()`: the prefix of a rule that gives none, which would
// otherwise match nothing. "" for a pattern, or a match that opens with neither.
func matchStart(match string) string {
	if parser.IsRegexMatch(match) {
		return ""
	}

	end := 0
	for end < len(match) && (lex.IsWord(match[end]) || match[end] == '.') {
		end++
	}

	return match[:end]
}

// PropResolver maps a property attribute to a component path.
type PropResolver struct {
	Match     string `json:"match"`
	Resolve   string `json:"resolve"`
	Attribute string `json:"attribute"`
}

// Parser is the rule as the parser takes it.
func (p PropResolver) Parser() parser.PropertyResolver {
	return parser.PropertyResolver{Match: p.Match, Resolve: p.Resolve, Attribute: p.Attribute}
}

// ParserResolvers converts a configuration's component resolvers for the parser.
// The server, the batch commands and the code map each looped over them by hand.
func ParserResolvers(rules []Resolver) []parser.Resolver {
	out := make([]parser.Resolver, len(rules))
	for i := range rules {
		out[i] = rules[i].Parser()
	}

	return out
}

// ParserPropertyResolvers converts a configuration's property resolvers for the
// parser, or nil for none.
func ParserPropertyResolvers(rules []PropResolver) []parser.PropertyResolver {
	if len(rules) == 0 {
		return nil
	}

	out := make([]parser.PropertyResolver, len(rules))
	for i, r := range rules {
		out[i] = r.Parser()
	}

	return out
}

// JavaStubResolver synthesizes the componentResolver equivalent of hand-writing
// a createObject("java", "X") -> "<javaStubsPath>.X" pattern, so a project only
// needs to set javaStubsPath once instead of writing the regex itself. Returns
// the zero Resolver (no Matcher) when javaStubsPath is empty.
func JavaStubResolver(javaStubsPath string) Resolver {
	if javaStubsPath == "" {
		return Resolver{}
	}

	return Resolver{
		Matcher: parser.JavaClass(),
		Resolve: javaStubsPath + ".$1",
		Prefix:  "createObject",
	}
}

// DebuggerConfig is the "debugger" block: where the project is on the server
// being debugged, so breakpoints and source line up without each editor's
// launch configuration repeating it. A path mapping an attach request carries
// is tried first.
type DebuggerConfig struct {
	// RemoteRoot is where the directory holding .clif.json is on the server,
	// e.g. "/app" for a project mounted there in a container.
	RemoteRoot string `json:"remoteRoot,omitempty"`
	// PathMappings are further roots, such as a CF mapping that points outside
	// the project. A relative LocalRoot is relative to .clif.json's directory.
	PathMappings []DebuggerPathMapping `json:"pathMappings,omitempty"`
}

// DebuggerPathMapping maps a directory on the server to one on this machine.
type DebuggerPathMapping struct {
	RemoteRoot string `json:"remoteRoot"`
	LocalRoot  string `json:"localRoot"`
}

// PathMap is a resolved DebuggerPathMapping.
type PathMap struct {
	Remote string
	Local  string
}

// The CFML engines cfmlEngine names. BoxLang is not supported.
const (
	EngineAdobe = "adobe"
	EngineLucee = "lucee"
)

// NormalizeCFMLEngine lowercases and trims a cfmlEngine value (accepting the
// common spellings: "coldfusion", "acf", "adobe coldfusion") and reports
// whether it names a known engine. The empty string is valid and means
// unspecified.
func NormalizeCFMLEngine(name string) (string, bool) {
	switch n := strings.ToLower(strings.TrimSpace(name)); n {
	case "":
		return "", true
	case EngineAdobe, "acf", "coldfusion", "adobe coldfusion", "adobe-coldfusion":
		return EngineAdobe, true
	case EngineLucee, "railo":
		return EngineLucee, true
	default:
		return n, false
	}
}

// LintEngineNative is the lint engine, the only one: the rules clif runs in
// process.
const LintEngineNative = "native"

// NormalizeLintEngine lowercases and trims a linting.engine value and reports
// whether lint runs under it: native, "" for the default, or one of the
// engines that ran CFLint, which native has replaced (LintEngineRemoved).
func NormalizeLintEngine(name string) (string, bool) {
	switch n := strings.ToLower(strings.TrimSpace(name)); n {
	case "", LintEngineNative, "cflint", "hybrid":
		return LintEngineNative, true
	default:
		return n, false
	}
}

// LintEngineRemoved is the warning for a linting.engine value naming an engine
// that ran CFLint, or "" for any other. Such a config lints with native, which
// has every rule CFLint had.
func LintEngineRemoved(name string) string {
	switch n := strings.ToLower(strings.TrimSpace(name)); n {
	case "cflint", "hybrid":
		return fmt.Sprintf("the %s lint engine was removed: linting with clif's own rules, which read the same .cflintrc files; drop the setting", n)
	default:
		return ""
	}
}

// Linting holds linting configuration.
//
// Enabled is a pointer for the reason the completions and features blocks
// document: the block now has more than one key, so a plain bool could not tell
// "the config turned linting off" from "the config named minSeverity and said
// nothing about enabled". Without that distinction a child config setting only
// `minSeverity` would switch linting off in the course of tuning it.
type Linting struct {
	Enabled *bool `json:"enabled"`

	// MinSeverity is the least severe lint level still reported, named on
	// the standard scale: FATAL, CRITICAL, ERROR, WARNING, CAUTION, INFO,
	// COSMETIC. Empty — the default — reports everything.
	//
	// It exists because mapSeverity folds INFO and COSMETIC up onto Warning so
	// they are not hidden by an editor that shows neither Hint nor Information
	// by default. That makes every advisory rule as loud as a real one, which
	// on a large legacy file is a lot of yellow; a floor of WARNING is the way
	// back to only the rules worth acting on, and it drops those issues rather
	// than merely making them quiet.
	MinSeverity string `json:"minSeverity"`

	// Engine named the lint engine when there were several. "native" is the
	// only one; see NormalizeLintEngine.
	Engine string `json:"engine"`

	// Includes specifies an explicit rule allowlist (replacing .cflintrc includes
	// when non-empty) so projects can configure linting solely in .clif.json
	// without maintaining a separate .cflintrc file.
	Includes []string `json:"includes,omitempty"`

	// Rules overrides individual native lint rules on top of .cflintrc / includes:
	// map of rule code -> "off" / "false" (disable), "on" / "true" (enable with
	// default severity), or a severity ("error", "warning", "info", etc.).
	Rules map[string]string `json:"rules,omitempty"`

	// Parameters supplies rule parameters (e.g. "QueryParamChecker.allowVariableExpression")
	// merged on top of any .cflintrc parameters so .cflintrc is not required.
	Parameters map[string]any `json:"parameters,omitempty"`

	// ExcludeFiles lists regular expressions matching file paths to skip during
	// native linting (appended to any .cflintrc excludeFiles patterns).
	ExcludeFiles []string `json:"excludeFiles,omitempty"`
}

// References holds textDocument/references configuration.
//
// Off by default, and advertised to the client only when enabled, so a session
// that has not opted in behaves exactly as before: the editor never offers
// "Find All References" and never sends the request. It is a flag rather than
// a plain capability because answering one request walks and parses every CFML
// file under the workspace roots — the same scan `clif.findRefs` and the
// `refs` CLI do — and how that feels on a large workspace is the thing being
// tried out.
type References struct {
	Enabled bool `json:"enabled"`
}

// Features switches off individual LSP capabilities, for when one misbehaves on
// a real workspace and the alternative is downgrading the binary.
//
// Every flag but RouteDiagnostics defaults to *on*: these are opt-outs, so no
// existing setup changes by adding the block or by upgrading into it. They are pointers for
// the reason the completions block documents at length — a defaults-true flag
// stored as a plain bool cannot tell "the config turned this off" from "the
// config did not mention it", so naming any one key would silently switch off
// its siblings.
//
// Disabling one *un-advertises* its capability rather than merely refusing the
// request. That matters: the editor then falls back to its own behaviour — its
// word-based highlighting, its indentation folding — instead of offering a
// command the server declines and leaving the user with nothing.
//
// `linting` and `references` are the same kind of switch and predate this
// block, so they keep their own top-level keys; `references` additionally
// defaults *off*, since answering one request scans the whole workspace.
//
// `folding` defaults on. It was opt-in while it cost a tree-sitter parse per
// request; the parser's span pass replaced that, reproduces 93.9% of the
// tree-sitter folds, and folds the whole corpus at 273 MB/s
// (.ai/docs/archive/FOLDING-PLAN.md §5). An editor given folding ranges uses them in
// place of its own indentation folding, so `{"features": {"folding": false}}`
// is the way back to that.
type Features struct {
	DocumentHighlight *bool `json:"documentHighlight"`
	Folding           *bool `json:"folding"`
	WatchedFiles      *bool `json:"watchedFiles"`
	// RangeFormatting is a second gate under formatting.enabled, not an
	// alternative to it. Range formatting is the one feature here that writes
	// to the buffer, and it shares every line of its machinery with
	// format-on-save — so without this, the only way to stop it is to switch
	// off formatting altogether and lose format-on-save with it.
	RangeFormatting *bool `json:"rangeFormatting"`
	// VariableDefinitions answers go-to-definition on a variable rather than a
	// component or a function. It is the newest of these and the one with the
	// most surface — nine scopes, two declaration sites the parser did not
	// record before, and a cross-file lookup for the shared scopes — so it is
	// the one most worth being able to switch off without giving up
	// go-to-definition entirely.
	VariableDefinitions *bool `json:"variableDefinitions"`
	// Routes answers go-to-definition and document links for framework routes.
	//
	// Switching it off stops the route scan, which is the most expensive thing
	// any of these do: it reads the document rather than an index, so its cost
	// is the size of the file and it is paid on every request that could be a
	// route. On a 64,000-line component that was three seconds per
	// go-to-definition before the scan was narrowed to the cursor, and document
	// links still pay the whole-file price because they are the whole file.
	Routes *bool `json:"routes"`
	// OutputContextInterpolation reads #...# in a tag file's text only where
	// ColdFusion evaluates it — output contexts such as <cfoutput>, and the
	// attributes of CF and custom tags — and reads a tag-free .cfm template as
	// HTML rather than CFScript. Off, every #...# pair in text is scanned, as
	// before, which finds calls in JavaScript, CSS and prose between two stray
	// hashes. It is here for a codebase whose templates do something the
	// rules do not know; see parser.outputContext for what they are.
	OutputContextInterpolation *bool `json:"outputContextInterpolation"`
	// TypeDefinition answers textDocument/typeDefinition: go to the component
	// a variable, argument or property holds, or a called function returns.
	// On by default (matching the VS Code extension's native provider); switch
	// it off with `{"features": {"typeDefinition": false}}`.
	TypeDefinition *bool `json:"typeDefinition"`
	// StructureDiagnostics publishes what is wrong with the structure of a
	// document's CF tags as the document is opened and edited: a tag left open,
	// a closing tag with no opener, a `<cfcatch>` outside a `<cftry>`, a
	// `<cffunction>` with no name, an attribute given twice, an argument
	// declared twice. On by default; an editor that draws its own such errors
	// would show each twice, so turn it off there.
	StructureDiagnostics *bool `json:"structureDiagnostics"`
	// RouteDiagnostics warns when a literal framework route string (e.g.
	// ColdBox setView/relocate, Wheels renderView/redirectTo) points to a
	// missing view file or missing handler action, with quick fixes to create
	// the missing target. Off by default; turn it on with
	// `{"features": {"routeDiagnostics": true}}`.
	RouteDiagnostics *bool `json:"routeDiagnostics"`
	// InlayHints answers textDocument/inlayHint: the component's own dot path
	// beside its declaration (`Path: (models.User)`) and parameter-name hints
	// before positional call arguments (`name:`). On by default; an editor
	// that draws its own hints would show each twice, so turn it off there.
	InlayHints *bool `json:"inlayHints"`
	// InlayHintsParameterNames controls parameter-name hints (`name:`) when
	// InlayHints is enabled (defaults to true).
	InlayHintsParameterNames *bool `json:"inlayHintsParameterNames"`
	// InlayHintsComponentPath controls the `Path: (models.User)` declaration
	// hint when InlayHints is enabled (defaults to true).
	InlayHintsComponentPath *bool `json:"inlayHintsComponentPath"`
	// Rename answers textDocument/prepareRename and textDocument/rename for a
	// local variable of a script function: the uses a function makes of a
	// variable it declares with `var` or `local`, and nothing else. It refuses
	// where it cannot show it has every use (the name in a string, `evaluate`,
	// a closure that shadows it). On by default.
	Rename *bool `json:"rename"`
	// RenameCrossFile extends textDocument/rename beyond local script variables
	// to component methods and properties across the workspace. Refuses when
	// callers are ambiguous/unresolved or inheritance overrides would break.
	// On by default; needs features.rename as well.
	RenameCrossFile *bool `json:"renameCrossFile"`
	// SemanticTokens answers textDocument/semanticTokens/full and
	// textDocument/semanticTokens/range with buffer-local semantic token
	// highlights (scopes, functions, methods, built-ins, parameters, `new`
	// types). On by default.
	SemanticTokens *bool `json:"semanticTokens"`
	// InlineCompletion answers textDocument/inlineCompletion with ghost text
	// the server can show is right: a call's required arguments after its
	// `(`, a cfinvoke's required attributes after its method, and the
	// component a `x = new ` most likely names. No guessing: where it is not
	// sure it offers nothing. Asked for only by an editor that declares
	// inline completion support.
	InlineCompletion *bool `json:"inlineCompletion"`
}

// ResolvedFeatures holds the feature switches with defaults applied.
type ResolvedFeatures struct {
	DocumentHighlight          bool
	Folding                    bool
	WatchedFiles               bool
	RangeFormatting            bool
	VariableDefinitions        bool
	Routes                     bool
	OutputContextInterpolation bool
	TypeDefinition             bool
	StructureDiagnostics       bool
	RouteDiagnostics           bool
	InlayHints                 bool
	InlayHintsParameterNames   bool
	InlayHintsComponentPath    bool
	Rename                     bool
	RenameCrossFile            bool
	SemanticTokens             bool
	InlineCompletion           bool
}

// foldingDefault is on. Named rather than inlined so the tests that assert the
// defaults read the same constant the resolver does, instead of restating it.
const foldingDefault = true

// typeDefinitionDefault is on, and named for the same reason.
const typeDefinitionDefault = true

// structureDiagnosticsDefault is on.
const structureDiagnosticsDefault = true

// routeDiagnosticsDefault is off: opt-in until verified on real workspaces.
const routeDiagnosticsDefault = false

// inlayHintsDefault is on.
const inlayHintsDefault = true

// renameDefault is on.
const renameDefault = true

// renameCrossFileDefault is on.
const renameCrossFileDefault = true

// semanticTokensDefault is on.
const semanticTokensDefault = true

// inlineCompletionDefault is on.
const inlineCompletionDefault = true

// ResolveFeatures applies the defaults for a `features` block: absent means
// every feature is on except structureDiagnostics, inlayHints, rename and
// semanticTokens, which are opt-in for the reasons the type above gives.
//
// As with ResolveCompletions, the defaults live here so that every path to a
// Server agrees on them. A path that skipped this and took the zero value
// would come up with every feature switched off — which is not a subtle
// failure, but is a silent one, indistinguishable from the features not
// existing. That trap is unchanged by folding's default: the zero value is
// still wrong for the other three.
func ResolveFeatures(f *Features) ResolvedFeatures {
	if f == nil {
		f = &Features{}
	}

	return ResolvedFeatures{
		DocumentHighlight:          BoolDefault(f.DocumentHighlight, true),
		Folding:                    BoolDefault(f.Folding, foldingDefault),
		WatchedFiles:               BoolDefault(f.WatchedFiles, true),
		RangeFormatting:            BoolDefault(f.RangeFormatting, true),
		VariableDefinitions:        BoolDefault(f.VariableDefinitions, true),
		Routes:                     BoolDefault(f.Routes, true),
		OutputContextInterpolation: BoolDefault(f.OutputContextInterpolation, true),
		TypeDefinition:             BoolDefault(f.TypeDefinition, typeDefinitionDefault),
		StructureDiagnostics:       BoolDefault(f.StructureDiagnostics, structureDiagnosticsDefault),
		RouteDiagnostics:           BoolDefault(f.RouteDiagnostics, routeDiagnosticsDefault),
		InlayHints:                 BoolDefault(f.InlayHints, inlayHintsDefault),
		InlayHintsParameterNames:   BoolDefault(f.InlayHintsParameterNames, true),
		InlayHintsComponentPath:    BoolDefault(f.InlayHintsComponentPath, true),
		Rename:                     BoolDefault(f.Rename, renameDefault),
		RenameCrossFile:            BoolDefault(f.RenameCrossFile, renameCrossFileDefault),
		SemanticTokens:             BoolDefault(f.SemanticTokens, semanticTokensDefault),
		InlineCompletion:           BoolDefault(f.InlineCompletion, inlineCompletionDefault),
	}
}

// Completions holds completion configuration.
//
// Pointers for the same reason the formatting flags are: all three default to
// true, so a plain bool cannot tell "the config turned this off" from "the
// config did not mention it". As plain bools, `{"completions": {"tagSnippets":
// false}}` also switched off global function resolution — the exact
// go-to-definition breakage this package was fixed for elsewhere.
type Completions struct {
	TagSnippets              *bool `json:"tagSnippets"`
	FunctionSnippets         *bool `json:"functionSnippets"`
	GlobalFunctionResolution *bool `json:"globalFunctionResolution"`
}

// ResolvedCompletions holds completion settings with defaults applied.
type ResolvedCompletions struct {
	TagSnippets              bool
	FunctionSnippets         bool
	GlobalFunctionResolution bool
}

// ResolveCompletions applies the defaults for a `completions` block: an absent
// block means all three are on, which is not what their zero value says.
//
// It exists so that the defaults are written down once. They used to live
// inside Resolve alone, and every path to a Server that did not run Resolve —
// a daemon session, or a standalone session with no config file and no editor
// settings — got the zero value instead, silently turning off global function
// resolution and both kinds of snippet.
func ResolveCompletions(c *Completions) ResolvedCompletions {
	if c == nil {
		c = &Completions{}
	}

	return ResolvedCompletions{
		TagSnippets:              BoolDefault(c.TagSnippets, true),
		FunctionSnippets:         BoolDefault(c.FunctionSnippets, true),
		GlobalFunctionResolution: BoolDefault(c.GlobalFunctionResolution, true),
	}
}

// DocBlock configures the doc block a `/**` expands to, as the extension's
// cfml.docBlock.* settings do.
//
// Gap is a pointer for the reason every flag here is: it defaults to true, so
// a plain bool cannot tell "turned off" from "not mentioned".
type DocBlock struct {
	// Gap puts a blank ` *` line between the hint and the tags (default true).
	Gap *bool `json:"gap"`
	// Extra are tags added to every block, for the structures in Types (all
	// of them when Types is empty): component, interface, function, property.
	Extra []DocBlockExtra `json:"extra"`
}

// DocBlockExtra is one extra tag of a doc block.
type DocBlockExtra struct {
	Name    string   `json:"name"`
	Default string   `json:"default"`
	Types   []string `json:"types"`
}

// ResolvedDocBlock holds the doc block settings with defaults applied.
type ResolvedDocBlock struct {
	Gap   bool
	Extra []DocBlockExtra
}

// ResolveDocBlock applies the defaults for a `docBlock` block: a gap, no
// extra tags. Like ResolveCompletions it is written once, so a session that
// never runs Resolve gets the documented defaults and not the zero value.
func ResolveDocBlock(d *DocBlock) ResolvedDocBlock {
	if d == nil {
		d = &DocBlock{}
	}

	return ResolvedDocBlock{Gap: BoolDefault(d.Gap, true), Extra: d.Extra}
}

// Formatting holds formatter configuration.
type Formatting struct {
	// Enabled and Debug are pointers for the same reason every other flag here
	// is: Merge has to tell "the file turned this off" from "the file did not
	// mention it". As plain bools, a config file naming any formatting key at
	// all silently switched formatting off for a client that had enabled it
	// through initializationOptions.
	Enabled                *bool `json:"enabled"`
	Debug                  *bool `json:"debug"`
	SelfCloseTags          *bool `json:"selfCloseTags"`
	WhitespaceOnly         *bool `json:"whitespaceOnly"`
	QueryFormat            *bool `json:"queryFormat"`
	LowercaseTags          *bool `json:"lowercaseTags"`
	LowercaseAttributes    *bool `json:"lowercaseAttributes"`
	DoubleQuoteAttributes  *bool `json:"doubleQuoteAttributes"`
	QueryUppercaseKeywords *bool `json:"queryUppercaseKeywords"`
	// BlankLinesInBlocks pads a block's body with a blank line after the
	// opening brace and before the closing one. Unset is true, what the
	// formatter has always emitted.
	BlankLinesInBlocks *bool `json:"blankLinesInBlocks"`
	// SwitchCaseIndent indents `case` and `default` labels one level inside the
	// switch, level with the statements under them. Unset is false, which keeps
	// the label pulled back to the `switch` keyword's own column.
	SwitchCaseIndent *bool `json:"switchCaseIndent"`
	// ParenSpacing is the padding inside parentheses: "pad" for `( a )`,
	// "tight" for `(a)`. Unset keeps what the formatter has always emitted,
	// which is neither consistently — conditions and grouping are padded,
	// call and parameter lists are not — so a project that wants one rule
	// everywhere has to say which.
	ParenSpacing string `json:"parenSpacing"`
	// BraceStyle is where a block's opening brace goes: "same-line" (K&R,
	// `function f() {`) or "next-line" (Allman, the brace alone on the line
	// under the header). Unset is same-line, what the formatter has always
	// emitted.
	BraceStyle         string `json:"braceStyle"`
	ScopeCase          string `json:"scopeCase"`
	CommaPosition      string `json:"commaPosition"`
	QueryCommaPosition string `json:"queryCommaPosition"`
	LineWidth          *int   `json:"lineWidth"`
	// ParamBreakThreshold is the number of parameters above which a function
	// declaration's parameter list is expanded onto separate lines. Unset
	// breaks every list that has parameters, as the formatter always has.
	ParamBreakThreshold *int `json:"paramBreakThreshold"`
	AttrBreakThreshold  *int `json:"attrBreakThreshold"`
	IndentWidth         *int `json:"indentWidth"`
}

// BoolDefault returns the value of a *bool or the default if nil.
func BoolDefault(p *bool, def bool) bool {
	if p == nil {
		return def
	}

	return *p
}

// IntDefault returns the value of a *int or the default if nil.
func IntDefault(p *int, def int) int {
	if p == nil {
		return def
	}

	return *p
}

// Resolved holds fully resolved configuration ready for use by the server.
type Resolved struct {
	// WorkspaceFolders are the project folders the config names, absolute, and
	// IndexGlobs the workspaceIndexGlobs resolved against them. The command line
	// and the daemon read them; a standalone editor session did not, and indexed
	// the folders the editor opened instead.
	WorkspaceFolders         []string
	IndexGlobs               []string
	CallerInferenceLimits    CallerInferenceLimits
	Mappings                 map[string]string
	StartupFiles             []string // absolute
	ExpressionMappings       map[string]string
	ServicePropertyResolvers map[string]string
	Routes                   route.Config
	CodeMap                  CodeMap
	KnownIssues              []KnownIssues
	ComponentResolvers       []Resolver
	PropertyResolvers        []PropResolver
	BeanPaths                map[string]string
	CustomTagPaths           []CustomTagPath // absolute, in priority order
	Frameworks               []string
	Formatting               ResolvedFormatting
	Features                 ResolvedFeatures
	Linting                  bool
	LintMinSeverity          string
	LintEngine               string
	// CFMLEngine is cfmlEngine normalized: "adobe", "lucee", or ""
	// when unset or not a known engine name.
	CFMLEngine string
	// DebuggerPathMaps are the debugger block's mappings, most specific first,
	// with local paths absolute.
	DebuggerPathMaps         []PathMap
	LintIncludes             []string
	LintRules                map[string]string
	LintParameters           map[string]any
	LintExcludeFiles         []string
	References               bool
	TagSnippets              bool
	FunctionSnippets         bool
	GlobalFunctionResolution bool
	DocBlock                 ResolvedDocBlock
	Check                    ResolvedCheck
}

// ResolvedFormatting holds formatting settings with defaults applied.
type ResolvedFormatting struct {
	Enabled                bool
	Debug                  bool
	SelfCloseTags          bool
	WhitespaceOnly         bool
	QueryFormat            bool
	LowercaseTags          bool
	LowercaseAttributes    bool
	DoubleQuoteAttributes  bool
	QueryUppercaseKeywords bool
	BlankLinesInBlocks     bool
	SwitchCaseIndent       bool
	ParenSpacing           string
	BraceStyle             string
	ScopeCase              string
	CommaPosition          string
	QueryCommaPosition     string
	LineWidth              int
	ParamBreakThreshold    int
	AttrBreakThreshold     int
	IndentWidth            int
	// IndentWidthSet says the config states indentWidth, which then outranks
	// the editor's tabSize.
	IndentWidthSet bool
}

// Resolve takes a parsed JSON config and its directory, returning a fully resolved config.
func Resolve(cfg *JSON, dir string) *Resolved {
	// An absent formatting block resolves to the documented defaults, as every
	// individually unset key in a present one does and as the command line has
	// always read it. It used to resolve to the zero value, which left the
	// formatter's whitespace-only guard off for anything that read it without
	// checking Enabled first.
	r := &Resolved{Formatting: DefaultResolvedFormatting()}
	if cfg.CallerInferenceLimits != nil {
		r.CallerInferenceLimits = *cfg.CallerInferenceLimits
	}

	r.WorkspaceFolders = ResolvePathList(cfg.WorkspacePaths, dir)
	r.IndexGlobs = resolveIndexGlobs(cfg.WorkspaceIndexGlobs, r.WorkspaceFolders)

	if len(cfg.StartupFiles) > 0 {
		r.StartupFiles = ResolvePathList(cfg.StartupFiles, dir)
	}

	if len(cfg.Mappings) > 0 {
		r.Mappings = ResolveMappings(cfg.Mappings, dir)
	}

	if len(cfg.ExpressionMappings) > 0 {
		r.ExpressionMappings = cfg.ExpressionMappings
	}

	if len(cfg.ServicePropertyResolvers) > 0 {
		r.ServicePropertyResolvers = cfg.ServicePropertyResolvers
	}

	if cfg.Routes.Enabled() {
		r.Routes = cfg.Routes
	} else if fr := FrameworkRoutes(cfg.Frameworks); fr.Enabled() {
		r.Routes = fr
	}

	if cfg.CodeMap.Set() {
		r.CodeMap = cfg.CodeMap
	}

	r.KnownIssues = ResolveKnownIssues(cfg.KnownIssues, dir)

	for i := range cfg.ComponentResolvers {
		cr := &cfg.ComponentResolvers[i]

		if (cr.Match != "" || cr.Call != nil && cr.Call.Function != "") && cr.Resolve != "" {
			r.ComponentResolvers = append(r.ComponentResolvers, *cr)
		}
	}

	if jr := JavaStubResolver(cfg.JavaStubsPath); jr.Matcher != nil {
		r.ComponentResolvers = append(r.ComponentResolvers, jr)
	}

	r.Frameworks = cfg.Frameworks
	r.ComponentResolvers = append(r.ComponentResolvers, FrameworkResolvers(cfg.Frameworks)...)

	for _, pr := range cfg.PropertyResolvers {
		if pr.Match != "" && pr.Resolve != "" && pr.Attribute != "" {
			r.PropertyResolvers = append(r.PropertyResolvers, pr)
		}
	}

	if len(cfg.BeanPaths) > 0 {
		r.BeanPaths = ResolvePaths(cfg.BeanPaths, dir)
	}

	r.CustomTagPaths = ResolveCustomTagPaths(cfg.CustomTagPaths, dir)

	if eng, ok := NormalizeCFMLEngine(cfg.CFMLEngine); ok {
		r.CFMLEngine = eng
	}

	r.DebuggerPathMaps = resolveDebuggerMaps(cfg.Debugger, dir)

	if cfg.Linting != nil {
		r.Linting = BoolDefault(cfg.Linting.Enabled, false)
		r.LintMinSeverity = cfg.Linting.MinSeverity
		r.LintEngine = strings.ToLower(strings.TrimSpace(cfg.Linting.Engine))

		if len(cfg.Linting.Includes) > 0 {
			r.LintIncludes = slices.Clone(cfg.Linting.Includes)
		}

		if len(cfg.Linting.Rules) > 0 {
			r.LintRules = make(map[string]string, len(cfg.Linting.Rules))
			maps.Copy(r.LintRules, cfg.Linting.Rules)
		}

		if len(cfg.Linting.Parameters) > 0 {
			r.LintParameters = make(map[string]any, len(cfg.Linting.Parameters))
			maps.Copy(r.LintParameters, cfg.Linting.Parameters)
		}

		if len(cfg.Linting.ExcludeFiles) > 0 {
			r.LintExcludeFiles = slices.Clone(cfg.Linting.ExcludeFiles)
		}
	}

	if cfg.References != nil {
		r.References = cfg.References.Enabled
	}

	r.Features = ResolveFeatures(cfg.Features)
	r.DocBlock = ResolveDocBlock(cfg.DocBlock)
	r.Check = ResolveCheck(cfg.Check, dir)

	comp := ResolveCompletions(cfg.Completions)
	r.TagSnippets = comp.TagSnippets
	r.FunctionSnippets = comp.FunctionSnippets
	r.GlobalFunctionResolution = comp.GlobalFunctionResolution

	if f := cfg.Formatting; f != nil {
		r.Formatting = ResolvedFormatting{
			Enabled:                BoolDefault(f.Enabled, false),
			Debug:                  BoolDefault(f.Debug, false),
			SelfCloseTags:          BoolDefault(f.SelfCloseTags, true),
			WhitespaceOnly:         BoolDefault(f.WhitespaceOnly, true),
			QueryFormat:            BoolDefault(f.QueryFormat, false),
			LowercaseTags:          BoolDefault(f.LowercaseTags, true),
			LowercaseAttributes:    BoolDefault(f.LowercaseAttributes, true),
			DoubleQuoteAttributes:  BoolDefault(f.DoubleQuoteAttributes, true),
			QueryUppercaseKeywords: BoolDefault(f.QueryUppercaseKeywords, true),
			BlankLinesInBlocks:     BoolDefault(f.BlankLinesInBlocks, true),
			SwitchCaseIndent:       BoolDefault(f.SwitchCaseIndent, false),
			ParenSpacing:           f.ParenSpacing,
			BraceStyle:             f.BraceStyle,
			ScopeCase:              f.ScopeCase,
			CommaPosition:          f.CommaPosition,
			QueryCommaPosition:     f.QueryCommaPosition,
			LineWidth:              IntDefault(f.LineWidth, 100),
			ParamBreakThreshold:    IntDefault(f.ParamBreakThreshold, 0),
			AttrBreakThreshold:     IntDefault(f.AttrBreakThreshold, 4),
			IndentWidth:            IntDefault(f.IndentWidth, 4),
			IndentWidthSet:         IntDefault(f.IndentWidth, 0) > 0,
		}
	}

	return r
}

// ResolveFile is [Resolve] for a configuration read from the file at path, which
// adds the one thing only a file has: the folder holding it maps under its own
// name, so `myapp.models.User` finds <config dir>/models/User.cfc from a config
// in a folder called myapp, whether or not workspacePaths lists that folder. An
// explicit mapping of the same name, in any case, wins. The command line applied
// this rule and the editor did not, so a dot-path resolved in one and not the
// other.
func ResolveFile(cfg *JSON, path string) *Resolved {
	dir := filepath.Dir(path)
	r := Resolve(cfg, dir)
	r.Mappings = ImpliedMapping(r.Mappings, dir)

	return r
}

// ImpliedMapping adds the mapping a config's own folder implies to mappings.
func ImpliedMapping(mappings map[string]string, configDir string) map[string]string {
	name := filepath.Base(configDir)
	if name == "" || name == "." || name == string(filepath.Separator) {
		return mappings
	}

	for k := range mappings {
		if strings.EqualFold(k, name) {
			return mappings
		}
	}

	if mappings == nil {
		mappings = make(map[string]string, 1)
	}

	mappings[name] = configDir

	return mappings
}

// resolveIndexGlobs turns workspaceIndexGlobs into absolute patterns, replacing
// the leading folder name with that workspace folder's path. If workspacePaths
// contains "../shared-lib" and workspaceIndexGlobs "shared-lib/**/*.cfc", the
// result is "/abs/path/to/shared-lib/**/*.cfc". A glob whose first segment names
// no workspace folder is dropped.
func resolveIndexGlobs(globs, folders []string) []string {
	if len(globs) == 0 {
		return nil
	}

	byName := make(map[string]string, len(folders))
	for _, f := range folders {
		byName[filepath.Base(f)] = f
	}

	out := make([]string, 0, len(globs))

	for _, g := range globs {
		g = strings.TrimPrefix(strings.ReplaceAll(g, "\\", "/"), "./")
		first, rest, hasRest := strings.Cut(g, "/")

		folder, ok := byName[first]
		switch {
		case !ok:
		case hasRest:
			out = append(out, folder+"/"+rest)
		default:
			out = append(out, folder)
		}
	}

	return out
}

// ResolvePathList resolves each relative path in raw against baseDir, keeping
// an absolute one as written.
func ResolvePathList(raw []string, baseDir string) []string {
	if len(raw) == 0 {
		return nil
	}

	out := make([]string, 0, len(raw))

	for _, p := range raw {
		out = append(out, abspath.From(baseDir, p))
	}

	return out
}

// ResolvePaths resolves relative paths in a map to absolute using baseDir.
func ResolvePaths(raw map[string]string, baseDir string) map[string]string {
	if len(raw) == 0 {
		return nil
	}

	out := make(map[string]string, len(raw))

	for k, v := range raw {
		out[k] = abspath.From(baseDir, v)
	}

	return out
}

// ResolveMappings is ResolvePaths for mappings, each named as a dot-path starts:
// CFML writes a mapping "/models", and one written so here was matched by no
// component path. Of two spellings of one name the plain one is kept.
func ResolveMappings(raw map[string]string, baseDir string) map[string]string {
	resolved := ResolvePaths(raw, baseDir)

	for _, k := range slices.Sorted(maps.Keys(resolved)) {
		name := strings.Trim(strings.ReplaceAll(k, "\\", "/"), "/")
		if name == k {
			continue
		}

		if _, taken := resolved[name]; !taken {
			resolved[name] = resolved[k]
		}

		delete(resolved, k)
	}

	return resolved
}

// Merge overlays over onto base and returns the combination. Any field over
// sets wins; fields it leaves unset fall through to base. Either side may be
// nil.
//
// This exists so a lower-priority configuration source (editor-supplied
// initializationOptions) can fill gaps in a higher-priority one (a project's
// .clif.json) without overriding anything the latter actually states.
// The merge has to happen on JSON rather than Resolved, because Resolve
// substitutes defaults and so loses the distinction between "set to the
// default" and "not set at all".
//
// Mappings and BeanPaths in either side should already be resolved to absolute
// paths, since their relative values are meaningless once the two sides no
// longer share a base directory.
func Merge(base, over *JSON) *JSON {
	switch {
	case base == nil && over == nil:
		return nil
	case base == nil:
		return over
	case over == nil:
		return base
	}

	out := *base

	if over.WorkspaceName != "" {
		out.WorkspaceName = over.WorkspaceName
	}

	if over.CFMLEngine != "" {
		out.CFMLEngine = over.CFMLEngine
	}

	if over.Debugger != nil {
		out.Debugger = over.Debugger
	}

	if len(over.WorkspacePaths) > 0 {
		out.WorkspacePaths = over.WorkspacePaths
	}

	if len(over.WorkspaceIndexGlobs) > 0 {
		out.WorkspaceIndexGlobs = over.WorkspaceIndexGlobs
	}

	if over.JavaStubsPath != "" {
		out.JavaStubsPath = over.JavaStubsPath
	}

	if len(over.StartupFiles) > 0 {
		out.StartupFiles = over.StartupFiles
	}

	out.Mappings = mergeStringMap(base.Mappings, over.Mappings)
	out.ExpressionMappings = mergeStringMap(base.ExpressionMappings, over.ExpressionMappings)
	out.ServicePropertyResolvers = mergeStringMap(base.ServicePropertyResolvers, over.ServicePropertyResolvers)

	// A routes block is taken whole rather than merged key by key. The rule list
	// is ordered and the order is load-bearing — a rule that matches early stops
	// the ones below it — so interleaving two projects' lists would produce a
	// convention neither of them wrote.
	out.Routes = base.Routes
	if over.Routes.Enabled() {
		out.Routes = over.Routes
	}

	// Taken whole for the same reason: the globs are a description of one
	// codebase, and interleaving two projects' lists describes neither.
	out.CodeMap = base.CodeMap
	if over.CodeMap.Set() {
		out.CodeMap = over.CodeMap
	}

	if over.KnownIssues != nil {
		out.KnownIssues = over.KnownIssues
	}

	out.BeanPaths = mergeStringMap(base.BeanPaths, over.BeanPaths)

	// Both sides' directories are searched, over's first, as resolvers are.
	out.CustomTagPaths = slices.Concat(over.CustomTagPaths, base.CustomTagPaths)

	// Resolvers from both sides stay active. Order is priority — the first
	// match wins at lookup time — so over's entries lead.
	out.ComponentResolvers = slices.Concat(over.ComponentResolvers, base.ComponentResolvers)

	// A child names the frameworks it adds; its parent's still apply.
	out.Frameworks = mergeFrameworks(base.Frameworks, over.Frameworks)
	out.PropertyResolvers = slices.Concat(over.PropertyResolvers, base.PropertyResolvers)

	// Limits are an explicit policy block; an empty block resets every limit.
	if over.CallerInferenceLimits != nil {
		out.CallerInferenceLimits = over.CallerInferenceLimits
	}

	out.Formatting = mergeFormatting(base.Formatting, over.Formatting)

	out.Linting = mergeLinting(base.Linting, over.Linting)
	out.Check = mergeCheck(base.Check, over.Check)

	out.Completions = mergeCompletions(base.Completions, over.Completions)
	out.DocBlock = mergeDocBlock(base.DocBlock, over.DocBlock)

	if over.References != nil {
		out.References = over.References
	}

	out.Features = mergeFeatures(base.Features, over.Features)

	out.Debug = base.Debug || over.Debug

	return &out
}

// mergeFeatures unions two feature blocks key by key, with over winning
// wherever over states a value — the same rule mergeFormatting follows, and for
// the same reason: replacing the block wholesale would let one side naming a
// single switch discard every switch the other had set.
// mergeLinting unions two linting blocks key by key, with over's value winning
// wherever over states one.
//
// Replacing the whole block was correct while `enabled` was its only key and is
// not now: a child config naming only `minSeverity` would have carried a
// zero-valued `enabled` with it and switched linting off, which is why Enabled
// became a pointer.
func mergeLinting(base, over *Linting) *Linting {
	if base == nil {
		return over
	}

	if over == nil {
		return base
	}

	out := *base

	if over.Enabled != nil {
		out.Enabled = over.Enabled
	}

	if over.MinSeverity != "" {
		out.MinSeverity = over.MinSeverity
	}

	if over.Engine != "" {
		out.Engine = over.Engine
	}

	if len(over.Includes) > 0 {
		out.Includes = slices.Clone(over.Includes)
	}

	if len(base.Rules) > 0 || len(over.Rules) > 0 {
		merged := make(map[string]string, len(base.Rules)+len(over.Rules))
		maps.Copy(merged, base.Rules)
		maps.Copy(merged, over.Rules)
		out.Rules = merged
	}

	if len(base.Parameters) > 0 || len(over.Parameters) > 0 {
		merged := make(map[string]any, len(base.Parameters)+len(over.Parameters))
		maps.Copy(merged, base.Parameters)
		maps.Copy(merged, over.Parameters)
		out.Parameters = merged
	}

	if len(over.ExcludeFiles) > 0 {
		out.ExcludeFiles = slices.Clone(over.ExcludeFiles)
	}

	return &out
}

func mergeFeatures(base, over *Features) *Features {
	if base == nil {
		return over
	}

	if over == nil {
		return base
	}

	out := *base

	for _, f := range []struct{ dst, src **bool }{
		{&out.DocumentHighlight, &over.DocumentHighlight},
		{&out.Folding, &over.Folding},
		{&out.WatchedFiles, &over.WatchedFiles},
		{&out.RangeFormatting, &over.RangeFormatting},
		{&out.VariableDefinitions, &over.VariableDefinitions},
		{&out.Routes, &over.Routes},
		{&out.OutputContextInterpolation, &over.OutputContextInterpolation},
		{&out.TypeDefinition, &over.TypeDefinition},
		{&out.StructureDiagnostics, &over.StructureDiagnostics},
		{&out.RouteDiagnostics, &over.RouteDiagnostics},
		{&out.InlayHints, &over.InlayHints},
		{&out.InlayHintsParameterNames, &over.InlayHintsParameterNames},
		{&out.InlayHintsComponentPath, &over.InlayHintsComponentPath},
		{&out.Rename, &over.Rename},
		{&out.RenameCrossFile, &over.RenameCrossFile},
		{&out.SemanticTokens, &over.SemanticTokens},
		{&out.InlineCompletion, &over.InlineCompletion},
	} {
		if *f.src != nil {
			*f.dst = *f.src
		}
	}

	return &out
}

// mergeFormatting unions two formatting blocks key by key, with over's value
// winning wherever over states one.
//
// It used to replace the whole block, which reads as "the file wins" but means
// something much stronger: a config file naming a single formatting key
// discarded every other formatting setting the editor had sent. That is how an
// IDE configures the formatter when it has no config file of its own to write
// — IntelliLucee sends all fourteen settings from its settings UI this way —
// so one `"formatting": {"lineWidth": 120}` in a project reverted the other
// thirteen to their defaults and switched the formatter off entirely.
func mergeFormatting(base, over *Formatting) *Formatting {
	if base == nil {
		return over
	}

	if over == nil {
		return base
	}

	out := *base

	for _, f := range []struct{ dst, src **bool }{
		{&out.Enabled, &over.Enabled},
		{&out.Debug, &over.Debug},
		{&out.SelfCloseTags, &over.SelfCloseTags},
		{&out.WhitespaceOnly, &over.WhitespaceOnly},
		{&out.QueryFormat, &over.QueryFormat},
		{&out.LowercaseTags, &over.LowercaseTags},
		{&out.LowercaseAttributes, &over.LowercaseAttributes},
		{&out.DoubleQuoteAttributes, &over.DoubleQuoteAttributes},
		{&out.QueryUppercaseKeywords, &over.QueryUppercaseKeywords},
		{&out.BlankLinesInBlocks, &over.BlankLinesInBlocks},
		{&out.SwitchCaseIndent, &over.SwitchCaseIndent},
	} {
		if *f.src != nil {
			*f.dst = *f.src
		}
	}

	for _, f := range []struct{ dst, src **int }{
		{&out.LineWidth, &over.LineWidth},
		{&out.ParamBreakThreshold, &over.ParamBreakThreshold},
		{&out.AttrBreakThreshold, &over.AttrBreakThreshold},
		{&out.IndentWidth, &over.IndentWidth},
	} {
		if *f.src != nil {
			*f.dst = *f.src
		}
	}

	for _, f := range []struct{ dst, src *string }{
		{&out.ParenSpacing, &over.ParenSpacing},
		{&out.BraceStyle, &over.BraceStyle},
		{&out.ScopeCase, &over.ScopeCase},
		{&out.CommaPosition, &over.CommaPosition},
		{&out.QueryCommaPosition, &over.QueryCommaPosition},
	} {
		if *f.src != "" {
			*f.dst = *f.src
		}
	}

	return &out
}

// mergeCompletions unions two completions blocks key by key, for the same
// reason mergeFormatting does: replacing the block wholesale would let a config
// file naming one completion setting silently reset the other two.
func mergeCompletions(base, over *Completions) *Completions {
	if base == nil {
		return over
	}

	if over == nil {
		return base
	}

	out := *base

	for _, f := range []struct{ dst, src **bool }{
		{&out.TagSnippets, &over.TagSnippets},
		{&out.FunctionSnippets, &over.FunctionSnippets},
		{&out.GlobalFunctionResolution, &over.GlobalFunctionResolution},
	} {
		if *f.src != nil {
			*f.dst = *f.src
		}
	}

	return &out
}

// mergeDocBlock unions two docBlock blocks: the gap by key, and the extra tags
// by name, a child's replacing the base's of the same name.
func mergeDocBlock(base, over *DocBlock) *DocBlock {
	if base == nil {
		return over
	}

	if over == nil {
		return base
	}

	out := *base
	if over.Gap != nil {
		out.Gap = over.Gap
	}

	out.Extra = slices.Clone(base.Extra)

	for _, e := range over.Extra {
		if i := slices.IndexFunc(out.Extra, func(x DocBlockExtra) bool { return x.Name == e.Name }); i >= 0 {
			out.Extra[i] = e
		} else {
			out.Extra = append(out.Extra, e)
		}
	}

	return &out
}

// mergeStringMap unions two maps, with over's entries winning per key.
func mergeStringMap(base, over map[string]string) map[string]string {
	if len(base) == 0 {
		return over
	}

	if len(over) == 0 {
		return base
	}

	out := make(map[string]string, len(base)+len(over))
	maps.Copy(out, base)

	maps.Copy(out, over)

	return out
}

// mergeFrameworks unions two frameworks lists, over's first, each name once.
func mergeFrameworks(base, over []string) []string {
	var out []string

	for _, f := range slices.Concat(over, base) {
		if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, f) }) {
			out = append(out, f)
		}
	}

	return out
}

// resolveDebuggerMaps lists the explicit mappings first, then the project
// root's, so a more specific root wins over the one that contains it.
func resolveDebuggerMaps(d *DebuggerConfig, dir string) []PathMap {
	if d == nil {
		return nil
	}

	var out []PathMap

	for _, m := range d.PathMappings {
		if m.RemoteRoot == "" || m.LocalRoot == "" {
			continue
		}

		local := m.LocalRoot
		local = abspath.From(dir, local)

		out = append(out, PathMap{Remote: m.RemoteRoot, Local: filepath.Clean(local)})
	}

	if d.RemoteRoot != "" {
		out = append(out, PathMap{Remote: d.RemoteRoot, Local: dir})
	}

	return out
}
