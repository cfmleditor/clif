package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/codemap"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/lint"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/unresolved"
	"github.com/cfmleditor/clif/internal/vfs"
)

const unresolvedUsage = `usage: clif unresolved [options] <dir> [...]

Report every component or method call that does not resolve: a receiver with
no known component, a method the component does not declare, a component that
does not exist. Reads the .clif.json above the first directory.

  --json               print the results as JSON, whose lines count from 0
  --known-issues       print them as a known-issues report, paths relative to
                       the config's directory
  --relative-to <dir>  with --known-issues, make paths relative to this instead
  --include-workspace  with --known-issues, keep entries outside that
                       directory, as ../ paths
  --write              write the report files the config's knownIssues entries
                       with "generate": "unresolved" name
  --verbose            also list each call that resolved, on stderr
  --global-defs        resolve bare calls against functions declared anywhere
                       in the workspace
  --confidence         separate inferred calls with evidence from unresolved calls
  --no-confidence      restore the standard report (default)
  --candidates         give each finding a category (object, variable,
                       return-type, method) and the liberal matches a strict
                       resolver refuses, each with a confidence; they never
                       resolve it. Shown with --json
  --speculative        opt in to unreliable sole-candidate receiver connections;
                       --verbose lists proposed guesses (off by default)
  --no-speculative     explicitly disable speculation; the last flag wins
  --speculative-native guess a native family, then a primitive family fallback
  --no-speculative-native explicitly disable native family guessing
  --speculative-methods link calls directly to ranked global source declarations
  --no-speculative-methods disable direct method shortcuts (off by default)
  --speculative-ranked guess the unique best candidate matching receiver roles
  --no-speculative-ranked disable ranked guesses; ties remain unresolved
  --assume-open-world classify unknown receivers/returns, absent components and
                       bare runtime mixins as assumptions, not resolved calls;
                       --json emits {calls, assumedCalls, ...} with audit evidence
  --no-assume-open-world restore ordinary diagnostic reporting
  --native-engine <name> runtime API profile: auto (default), generic or lucee
  --one-config         read every file under the first directory's .clif.json,
                       not the one that governs it
  --no-infer-args      do not type an untyped argument from what its callers
                       pass it
  --no-suppress        keep the calls an inline suppression silences:
                       <!--- @CFLintIgnore UNRESOLVED ---> or
                       // @CFLintIgnore UNRESOLVED on the line above a call

Optional batch limits are set with callerInferenceLimits in .clif.json.
They are unlimited by default; see README.md for the policy keys.

To see why one call resolved as it did: clif explain <file> <line>
`

// unresolvedFlags is what cmdUnresolved's flags ask for.
type unresolvedFlags struct {
	confidence         bool
	speculativeMethods bool
	speculativeRanked  bool
	assumeOpenWorld    bool
	relativeTo         string
	nativeEngine       string
	json               bool
	knownIssues        bool
	write              bool
	includeWorkspace   bool
	verbose            bool
	globalDefs         bool
	candidates         bool
	noInferArgs        bool
	noSuppress         bool
	oneConfig          bool
	speculative        bool
	speculativeNative  bool
	quiet              bool // clif check's --quiet: no progress, warnings only
}

// parseUnresolvedFlags splits the flags from the files and directories.
func parseUnresolvedFlags(args []string) (unresolvedFlags, []string) {
	var (
		fl    unresolvedFlags
		paths []string
	)

	for i := 0; i < len(args); i++ {
		a := args[i]

		if v, ok := strings.CutPrefix(a, "--relative-to="); ok {
			fl.relativeTo = v

			continue
		}

		if v, ok := strings.CutPrefix(a, "--native-engine="); ok {
			fl.nativeEngine = nativeEngineFlag(v)

			continue
		}

		if a == "--native-engine" && i+1 < len(args) {
			i++
			fl.nativeEngine = nativeEngineFlag(args[i])

			continue
		}

		if a == "--relative-to" && i+1 < len(args) {
			i++
			fl.relativeTo = args[i]

			continue
		}

		switch a {
		case "--confidence":
			fl.confidence = true
		case "--no-confidence":
			fl.confidence = false
		case "--json":
			fl.json = true
		case "--known-issues":
			fl.knownIssues = true
		case "--write":
			fl.write = true
		case "--include-workspace":
			fl.includeWorkspace = true
		case "--verbose":
			fl.verbose = true
		case "--global-defs":
			fl.globalDefs = true
		case "--speculative-methods":
			fl.speculativeMethods = true
		case "--no-speculative-methods":
			fl.speculativeMethods = false
		case "--candidates":
			fl.candidates = true
		case "--speculative":
			fl.speculative = true
		case "--speculative-ranked":
			fl.speculativeRanked = true
		case "--no-speculative-ranked":
			fl.speculativeRanked = false
		case "--assume-open-world":
			fl.assumeOpenWorld = true
		case "--no-assume-open-world":
			fl.assumeOpenWorld = false
		case "--speculative-native":
			fl.speculativeNative = true
		case "--no-speculative-native":
			fl.speculativeNative = false
		case "--no-speculative":
			fl.speculative = false
		case "--no-infer-args":
			fl.noInferArgs = true
		case "--no-suppress":
			fl.noSuppress = true
		case "--one-config":
			fl.oneConfig = true
		default:
			paths = append(paths, positional(a, unresolvedUsage))
		}
	}

	return fl, paths
}

func cmdUnresolved(args []string) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, unresolvedUsage)
		os.Exit(1)
	}

	fl, args := parseUnresolvedFlags(args)
	if fl.confidence && !fl.confidenceCompatible() {
		fmt.Fprintln(os.Stderr, "--confidence requires a strict scan and cannot be combined with speculative flags, --assume-open-world, --global-defs, --write or --known-issues")
		os.Exit(1)
	}

	if (fl.assumeOpenWorld || fl.speculativeMethods) && (fl.write || fl.knownIssues) {
		fmt.Fprintln(os.Stderr, "--assume-open-world and --speculative-methods need an audit report; use --json instead of --write or --known-issues")
		os.Exit(1)
	}

	if len(args) == 0 {
		fmt.Fprint(os.Stderr, unresolvedUsage)
		os.Exit(1)
	}

	rep, cfg, searchDir := scanUnresolved(args, &fl)
	if rep.Err != nil {
		fmt.Fprintf(os.Stderr, "unresolved scan incomplete: %v\n", rep.Err)
		os.Exit(exitCheckError)
	}

	if fl.confidence {
		if err := writeConfidence(os.Stdout, os.Stderr, &rep, fl.json); err != nil {
			fmt.Fprintf(os.Stderr, "writing confidence report: %v\n", err)
			os.Exit(1)
		}

		return
	}

	if (fl.assumeOpenWorld || fl.speculativeMethods) && fl.json && !fl.write {
		if err := writeOpenWorldJSON(os.Stdout, &rep); err != nil {
			fmt.Fprintf(os.Stderr, "writing JSON: %v\n", err)
			os.Exit(1)
		}
	} else if !writeUnresolved(rep.Calls, cfg, args, searchDir, &fl) {
		if fl.speculativeMethods {
			fmt.Fprintf(os.Stderr, "%d provisional method connections retained in audit (not resolved). Use --json to review.\n", len(rep.SpeculativeMethodConnections))
		}

		if fl.assumeOpenWorld {
			fmt.Fprintf(os.Stderr, "%d assumed calls retained in open-world audit (not resolved). Use --json to review.\n", len(rep.AssumedCalls))
		}

		return
	}

	fmt.Fprintf(os.Stderr, "%d unresolved calls found (%d resolved)\n", len(rep.Calls), rep.Resolved)

	if rep.Suppressed > 0 {
		fmt.Fprintf(os.Stderr, "%d more silenced by @CFLintIgnore UNRESOLVED; --no-suppress lists them\n", rep.Suppressed)
	}

	if fl.speculativeMethods {
		fmt.Fprintf(os.Stderr, "Method shortcuts: %d provisional declaration connections, separate from resolved calls. Use --json to review targets and original diagnostics.\n", len(rep.SpeculativeMethodConnections))
	}

	if fl.speculative || fl.speculativeNative || fl.speculativeRanked {
		fmt.Fprintf(os.Stderr, "Speculative mode: %d proposed receiver connections; reductions are not verified fixes. Use --verbose to review.\n", len(rep.SpeculativeConnections))
	}

	if fl.assumeOpenWorld {
		fmt.Fprintf(os.Stderr, "Open-world mode: %d assumed calls, separate from %d resolved calls. Assumptions can conceal defects; use --json to review original diagnostics.\n", len(rep.AssumedCalls), rep.Resolved)
	}

	if bases := unresolved.MissingBases(rep.Calls); len(bases) > 0 {
		fmt.Fprintf(os.Stderr, "\nBase components that do not resolve (a mapping or workspace path for each checks its calls):\n")

		for _, b := range bases {
			fmt.Fprintf(os.Stderr, "  %-50s %5d files %7d calls\n", b.Component, b.Files, b.Calls)
		}
	}

	if fl.verbose {
		writeRuleCounts(os.Stderr, rep.Rules)
	}

	if hint := presetHint(cfg, searchDir); hint != "" {
		fmt.Fprintf(os.Stderr, "\n%s\n", hint)
	}

	fmt.Fprintf(os.Stderr, "\nBenchmark:\n")
	fmt.Fprintf(os.Stderr, "  Index:  %v (%d files)\n", rep.IndexTime, rep.Indexed)
	fmt.Fprintf(os.Stderr, "  Scan:   %v (%d files)\n", rep.ScanTime, rep.Scanned)
	fmt.Fprintf(os.Stderr, "  Total:  %v\n", rep.IndexTime+rep.ScanTime)
}

func writeOpenWorldJSON(out io.Writer, rep *unresolved.Report) error {
	audit := struct {
		Calls        []unresolved.Call                        `json:"calls"`
		AssumedCalls []unresolved.AssumedCall                 `json:"assumedCalls"`
		Connections  []unresolved.SpeculativeConnection       `json:"speculativeConnections"`
		Methods      []unresolved.SpeculativeMethodConnection `json:"speculativeMethodConnections,omitempty"`
		Resolved     int                                      `json:"resolved"`
		Indexed      int                                      `json:"indexed"`
		Scanned      int                                      `json:"scanned"`
	}{Calls: rep.Calls, AssumedCalls: rep.AssumedCalls, Connections: rep.SpeculativeConnections, Methods: rep.SpeculativeMethodConnections, Resolved: rep.Resolved, Indexed: rep.Indexed, Scanned: rep.Scanned}

	return writeJSON(out, audit)
}

// scanUnresolved runs the scan the unresolved command reports: it indexes the
// workspace the config above the first path names, and checks the calls in the
// paths given. The MCP server's find_unresolved_calls runs it too.
func scanUnresolved(args []string, fl *unresolvedFlags) (unresolved.Report, *daemon.Config, string) {
	fsys := vfs.OS{}
	ws := loadUnresolvedWorkspace(fsys, args, fl, os.Stderr)

	scanFiles, targetErr := scanTargets(fsys, ws.args, ws.configuredRoots)

	if !fl.quiet {
		fmt.Fprintf(os.Stderr, "Indexing %d files, then scanning for unresolved calls...\n", len(ws.files))
	}

	rep := unresolved.Scan(fsys, ws.files, scanFiles, ws.opt)
	rep.Err = errors.Join(ws.walkErr, targetErr, rep.Err)

	return rep, ws.cfg, ws.searchDir
}

// unresolvedWorkspace is what a command reporting unresolved calls indexes and
// resolves with: the config governing the first path, the scan's options, and
// the CFML files of the workspace. The report and the lint rule UNRESOLVED
// build it here alike, so the rule reports what the report does; each had
// written its own, and the two copies were free to drift.
type unresolvedWorkspace struct {
	cfg *daemon.Config
	opt *unresolved.Options
	// args are the paths given, absolute; searchDir is the directory the
	// config was looked for from.
	args      []string
	searchDir string
	// files are the CFML files indexed: under the config's workspace folders
	// when it names some (configuredRoots), else under the paths given.
	files           []string
	configuredRoots bool
	walkErr         error
}

// loadUnresolvedWorkspace finds the config above args[0], builds the scan's
// options from it and fl, and lists the files to index. What it has to say
// about the config (the one used, a framework assumed, an unknown preset) goes
// to notes.
func loadUnresolvedWorkspace(fsys vfs.FS, args []string, fl *unresolvedFlags, notes io.Writer) unresolvedWorkspace {
	// The index and the report must name a file alike: the files to scan are
	// absolute (scanTargets), so the index is built from absolute paths too.
	// With `.` it was built from relative ones, a file's own functions were
	// not found under the name the scan asked with, and 129 more calls on
	// Galaxie Blog were reported unresolved than with the same root spelled
	// out.
	args = absolutePaths(args)

	searchDir := args[0]
	if info, err := os.Stat(searchDir); err == nil && !info.IsDir() {
		searchDir = filepath.Dir(searchDir)
	}

	cfg, _ := daemon.FindConfig(searchDir)
	opt := unresolvedOptionsTo(cfg, args, fl, notes)

	if !fl.oneConfig {
		opt.ResolverFor = perFileResolver(cfg)
	}

	scanRoots := args

	configuredRoots := cfg != nil && len(cfg.WorkspaceFolders()) > 0
	if configuredRoots {
		scanRoots = opt.WorkspaceFolders
	}

	files, walkErr := cfpath.CollectWithErrors(fsys, scanRoots, cfpath.IsCFMLFile)

	return unresolvedWorkspace{cfg: cfg, opt: opt, args: args, searchDir: searchDir, files: files, configuredRoots: configuredRoots, walkErr: walkErr}
}

// lintUnresolved is the lint rule UNRESOLVED's check for a lint run over
// roots: the calls `clif unresolved` reports, from the workspace the report
// would index (loadUnresolvedWorkspace) under the report's default flags. The
// index is built the first time the rule runs, so a lint run with the rule off
// builds none. The lint run has already named its config, so the notes are
// dropped.
func lintUnresolved(roots []string) lint.UnresolvedChecker {
	if len(roots) == 0 {
		return nil
	}

	return unresolved.LintChecker(sync.OnceValues(func() (*resolve.Resolver, *unresolved.Options) {
		fsys := vfs.OS{}
		ws := loadUnresolvedWorkspace(fsys, roots, &unresolvedFlags{}, io.Discard)

		return unresolved.NewResolver(fsys, ws.files, ws.opt), ws.opt
	}))
}

// unresolvedOptionsTo is unresolvedOptions with its notes about the config
// written to notes.
func unresolvedOptionsTo(cfg *daemon.Config, args []string, fl *unresolvedFlags, notes io.Writer) *unresolved.Options {
	opt := &unresolved.Options{Confidence: fl.confidence, SpeculativeMethods: fl.speculativeMethods, SpeculativeRanked: fl.speculativeRanked, AssumeOpenWorld: fl.assumeOpenWorld, SpeculativeNative: fl.speculativeNative, NativeEngine: fl.nativeEngine, Speculative: fl.speculative, GlobalDefs: fl.globalDefs, Candidates: fl.candidates, InferArgs: !fl.noInferArgs, NoSuppress: fl.noSuppress, WorkspaceFolders: cliWorkspaceFolders(vfs.OS{}, cfg, args)}
	if fl.verbose {
		opt.Verbose = os.Stderr
	}

	settings, assumed := batchSettings(vfs.OS{}, cfg, opt.WorkspaceFolders)
	// The native engine is a command-line choice, not the configuration's.
	settings.NativeEngine = fl.nativeEngine
	opt.Settings = settings

	if cfg != nil {
		if unknown := config.UnknownFrameworks(cfg.Frameworks()); len(unknown) > 0 {
			_, _ = fmt.Fprintf(notes, "frameworks: no preset named %s (known: %s)\n",
				strings.Join(unknown, ", "), strings.Join(config.KnownFrameworks(), ", "))
		}

		if regex := config.RegexMatches(cfg.ComponentResolvers()); len(regex) > 0 {
			_, _ = fmt.Fprintln(notes, config.RegexMatchWarning(regex))
		}

		if !fl.quiet {
			_, _ = fmt.Fprintf(notes, "Using config: %s\n", cfg.Path)
		}

		return opt
	}

	if fl.write {
		fmt.Fprintf(os.Stderr, "--write needs a .clif.json to say where the report goes\n")
		os.Exit(1)
	}

	if len(assumed) > 0 && !fl.quiet {
		_, _ = fmt.Fprintf(notes, "Assuming framework context from project source: %s (override with .clif.json)\n", strings.Join(assumed, ", "))
	}

	return opt
}

// writeUnresolved writes the results the way the flags ask, and reports
// whether the summary should follow: an empty result says so and stops.
func writeUnresolved(results []unresolved.Call, cfg *daemon.Config, args []string, searchDir string, fl *unresolvedFlags) bool {
	switch {
	case fl.write:
		configDir := filepath.Dir(cfg.Path)
		targets := config.GenerateTargets(cfg.KnownIssues(), config.GenerateUnresolved, configDir)
		roots := reportRoots(args, configDir)

		for _, t := range targets {
			if _, err := confine.Check(t, roots); err != nil {
				fmt.Fprintf(os.Stderr, "--write: %v\n", err)
				os.Exit(1)
			}
		}

		byTarget, rest := unresolved.SplitByTarget(results, targets)
		for _, t := range targets {
			n, err := writeReport(t, byTarget[t], unresolved.RegenerateHint, roots)
			if err != nil {
				fmt.Fprintf(os.Stderr, "could not write %s: %v\n", t, err)
				os.Exit(1)
			}

			fmt.Fprintf(os.Stderr, "Wrote %s (%d entries)\n", t, n)
		}

		if len(rest) > 0 {
			fmt.Fprintf(os.Stderr, "%d entries under no report's directory left out\n", len(rest))
		}
	case len(results) == 0:
		fmt.Fprintf(os.Stderr, "No unresolved calls found.\n")

		return false
	case fl.json:
		writeJSONOrExit(results)
	case fl.knownIssues:
		baseDir, _ := filepath.Abs(searchDir)
		if cfg != nil {
			baseDir = filepath.Dir(cfg.Path)
		}

		if fl.relativeTo != "" {
			if abs, err := filepath.Abs(fl.relativeTo); err == nil {
				baseDir = abs
			}
		}

		regenerate := "clif unresolved --known-issues " + strings.Join(args, " ")
		if skipped := unresolved.WriteKnownIssues(os.Stdout, results, baseDir, fl.includeWorkspace, regenerate, version); skipped > 0 {
			fmt.Fprintf(os.Stderr, "%d entries outside %s left out; --include-workspace writes them as ../ paths\n", skipped, baseDir)
		}
	default:
		for i := range results {
			r := &results[i]

			fmt.Printf("%s:%d: %s (%s)\n", r.File, r.Line+1, r.CallText(), r.Explanation())

			if err := writePossibleTargets(os.Stdout, r); err != nil {
				fmt.Fprintf(os.Stderr, "writing possible targets: %v\n", err)
				os.Exit(1)
			}
		}
	}

	return true
}

// writeReport writes calls to path as a known-issues file relative to its own
// directory, and returns how many entries it holds. The write stays under
// roots after symlinks (reportRoots).
func writeReport(path string, calls []unresolved.Call, regenerate string, roots []string) (int, error) {
	var b strings.Builder

	skipped := unresolved.WriteKnownIssues(&b, calls, filepath.Dir(path), false, regenerate, version)

	// Owner-only, as the server writes the same report for .exportUnresolved.
	return len(calls) - skipped, confine.WriteFile(path, []byte(b.String()), 0o600, roots)
}

// reportRoots is where --write may put a report named in the config: under a
// directory the command was asked to scan (a file's own directory, for a file)
// or the config's directory, after symlinks. The config names the report, and
// it comes with the repository, so a cloned project's .clif.json naming
// "../../.zshrc", or a committed symlink at the default report's name, would
// otherwise have the command overwrite that file.
func reportRoots(args []string, configDir string) []string {
	dirs := make([]string, 0, 1+len(args))
	dirs = append(dirs, configDir)

	for _, a := range args {
		if info, err := os.Stat(a); err == nil && !info.IsDir() {
			a = filepath.Dir(a)
		}

		dirs = append(dirs, a)
	}

	return confine.Roots(dirs...)
}

// presetHint suggests the framework presets the project's box.json implies
// and its config does not name — how a project finds out a preset exists.
// It reads box.json beside the config, or in the scanned directory without one.
func presetHint(cfg *daemon.Config, searchDir string) string {
	dir, have := searchDir, []string(nil)
	if cfg != nil {
		dir, have = filepath.Dir(cfg.Path), cfg.Frameworks()
	}

	data, err := vfs.ReadRegular(filepath.Join(dir, "box.json"))
	if err != nil {
		return ""
	}

	suggest := config.SuggestFrameworks(data, have)
	if len(suggest) == 0 {
		return ""
	}

	all := slices.Concat(have, suggest)

	where := "a .clif.json"
	if cfg != nil {
		where = cfg.Path
	}

	return fmt.Sprintf("box.json names %s, which have framework presets: add `\"frameworks\": [\"%s\"]` to %s\n"+
		"so the values those frameworks hand your code are typed rather than reported.",
		strings.Join(suggest, ", "), strings.Join(all, `", "`), where)
}

// absolutePaths is args with each made absolute, left as given when that fails.
func absolutePaths(args []string) []string {
	abs := make([]string, len(args))

	for i, a := range args {
		p, err := filepath.Abs(a)
		if err != nil {
			p = a
		}

		abs[i] = p
	}

	return abs
}

// scanTargets is the files a report covers, as absolute paths; nil covers
// everything indexed. Files are always named. A directory narrows the report
// only when the config's workspace folders set the index wider than the
// arguments: the index must stay whole, since resolving a call reads every
// other component, but the report should hold what was asked for. Without
// workspace folders the arguments are the whole index and nothing is narrowed.
func scanTargets(fsys vfs.FS, args []string, indexWiderThanArgs bool) ([]string, error) {
	abs := make([]string, 0, len(args))

	for _, a := range args {
		p, err := filepath.Abs(a)
		if err != nil {
			p = a
		}

		abs = append(abs, p)
	}

	if indexWiderThanArgs {
		files, err := cfpath.CollectWithErrors(fsys, abs, cfpath.IsCFMLFile)
		if files == nil {
			// Nil asks for the whole index: a directory with no CFML in it
			// would report the whole project.
			files = []string{}
		}

		return files, err
	}

	var (
		files      []string
		statErrors []error
	)

	for _, p := range abs {
		info, err := fsys.Stat(p)
		if err != nil {
			statErrors = append(statErrors, err)

			continue
		}

		if !info.IsDir() {
			files = append(files, p)
		}
	}

	return files, errors.Join(statErrors...)
}

func nativeEngineFlag(value string) string {
	switch value {
	case "auto":
		return ""
	case "generic", "lucee":
		return value
	default:
		fmt.Fprintln(os.Stderr, "native-engine must be auto, generic or lucee")
		os.Exit(1)

		return ""
	}
}

// perFileResolver reads each file under the .clif.json that governs it, as the
// code map does (configSet), instead of under the one above the first path. A
// workspace of several applications otherwise checks the others' code with
// resolvers that never fire. Every resolver shares the scan's index.
//
// Files under the config the scan's resolver was built from (cfg) are read under
// that resolver, not a second one built from the same file: on a workspace with
// one config, acmeweb, the copy cost 1.4s and 400MB for identical findings.
func perFileResolver(cfg *daemon.Config) func(base *resolve.Resolver, file string) *resolve.Resolver {
	var (
		mu   sync.Mutex
		set  *configSet
		seen = map[*resolve.Resolver]bool{}
	)

	return func(base *resolve.Resolver, file string) *resolve.Resolver {
		mu.Lock()
		defer mu.Unlock()

		if set == nil {
			set = newConfigSet(base.FS, base.Index, &codemap.FileConfig{Resolver: base})
			if cfg != nil && cfg.Path != "" {
				set.use(cfg.Path, codemap.FileConfig{Resolver: base})
			}

			if cfg == nil {
				set.assumeApps(base.WorkspaceFolders)
			}
		}

		r := set.For(file).Resolver
		if !seen[r] {
			// The engine profile is a command-line choice, not a config's.
			seen[r] = true
			if r != base {
				r.NativeEngine = base.NativeEngine
			}
		}

		return r
	}
}

// perFileLiveResolver behaves like perFileResolver for long-lived sessions
// (such as MCP): every child resolver exits batch mode immediately (dropping
// frozen metadata caches and SnapshotScan) and the returned invalidate function
// flushes path caches on all child resolvers after disk changes.
func perFileLiveResolver(cfg *daemon.Config) (func(base *resolve.Resolver, file string) *resolve.Resolver, func()) {
	var (
		mu       sync.Mutex
		set      *configSet
		seen     = map[*resolve.Resolver]bool{}
		children []*resolve.Resolver
	)

	resolverFor := func(base *resolve.Resolver, file string) *resolve.Resolver {
		mu.Lock()
		defer mu.Unlock()

		if set == nil {
			set = newConfigSet(base.FS, base.Index, &codemap.FileConfig{Resolver: base})
			if cfg != nil && cfg.Path != "" {
				set.use(cfg.Path, codemap.FileConfig{Resolver: base})
			}

			if cfg == nil {
				set.assumeApps(base.WorkspaceFolders)
			}
		}

		r := set.For(file).Resolver
		if !seen[r] {
			seen[r] = true

			if r != base {
				r.NativeEngine = base.NativeEngine
				r.EndBatchMode(base.FS)
				children = append(children, r)
			}
		}

		return r
	}

	invalidate := func() {
		mu.Lock()
		list := slices.Clone(children)
		mu.Unlock()

		for _, r := range list {
			r.InvalidatePaths()
		}
	}

	return resolverFor, invalidate
}

// writeRuleCounts lists the calls the report did not check, by the rule that
// let each through: the resolved count includes them, and a judgement rule is
// a guess about the receiver, not a proof.
func writeRuleCounts(w io.Writer, rules map[string]int) {
	if len(rules) == 0 {
		return
	}

	names := make([]string, 0, len(rules))
	for n := range rules {
		names = append(names, n)
	}

	sort.Slice(names, func(i, j int) bool {
		return cmp.Or(cmp.Compare(rules[names[j]], rules[names[i]]), cmp.Compare(names[i], names[j])) < 0
	})

	_, _ = fmt.Fprintf(w, "\nCalls set aside by rule (not proved by the resolver):\n")

	for _, n := range names {
		_, _ = fmt.Fprintf(w, "  %-30s %7d\n", n, rules[n])
	}
}
