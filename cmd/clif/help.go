package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// subcommand is one entry in the CLI: what runs it and what its --help says.
// Holding both in one table is what keeps every subcommand answering --help:
// each used to parse its own arguments, and all but graph, mcp and routes took
// "--help" for a path, so `unresolved --help` scanned the current directory.
type subcommand struct {
	run   func(args []string)
	usage string
}

// subcommands returns the table main dispatches through. A function rather
// than a package variable, since a variable naming the cmd functions would be
// an initialisation cycle for any of them that reads it.
func subcommands() map[string]subcommand {
	return map[string]subcommand{
		"parse":           {cmdParse, parseUsage},
		"scan":            {cmdScan, scanUsage},
		"format":          {cmdFormat, formatUsage},
		"deps":            {cmdDeps, depsUsage},
		"graph":           {cmdGraph, graphUsage},
		"mcp":             {cmdMCP, mcpUsage},
		"routes":          {cmdRoutes, routesUsage},
		"refs":            {cmdRefs, refsUsage},
		"unresolved":      {cmdUnresolved, unresolvedUsage},
		"unresolved-diff": {cmdUnresolvedDiff, unresolvedDiffUsage},
		"lint":            {cmdCFLint, cflintUsage},
		"check":           {cmdCheck, checkUsage},
		"suppressions":    {cmdSuppressions, suppressionsUsage},
		"hook":            {cmdHook, hookUsage},
		"explain":         {cmdExplain, explainUsage},
		"debug":           {cmdDebug, debugUsage},
	}
}

// wantsHelp reports whether args ask for help anywhere in them, so
// `unresolved . --help` answers as `unresolved --help` does.
func wantsHelp(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return a == "-h" || a == "--help"
	})
}

const debugUsage = `usage: clif debug [options] [[host:]port]

Debug CFML running on Adobe ColdFusion: attach to the server's JVM over
JDWP (default localhost:5005), set breakpoints on template lines, step,
and read the CF scopes. Detaching (quit, Ctrl-C, end of input) clears every
breakpoint and resumes every thread.

The server must run with the JDWP agent, e.g. in cfusion/bin/jvm.config:
  -agentlib:jdwp=transport=dt_socket,server=y,suspend=n,address=127.0.0.1:5005
JDWP lets whoever connects run code in the server: keep it on localhost or
behind an SSH tunnel, never on production.

  --break, -b <file>:<line>[ if <cond>]
                            set a breakpoint on attaching (repeatable)
  --map <server>=<local>    map a server path prefix to a local one, to show source
  --src <dir>               look for templates under dir by their trailing path
  --suspend-all             suspend the whole server on a stop, not just the request
  --java                    let steps stop in Java code as well as CFML
  --engine <name>           the CFML engine: adobe or lucee. Defaults to
                            cfmlEngine in .clif.json, else it is detected on attaching.
                            Adobe ColdFusion is debugged over JDWP. For lucee, clif
                            talks DAP to Lucee's own debugger (its Extension
                            Debugger): at the prompt, or with --dap as a proxy for
                            an editor
  --connect <host:port>     lucee: where its debugger listens (default
                            localhost:10000); either part may be left out
  --secret <s>              lucee: the debugger's LUCEE_DAP_SECRET (prefer setting
                            that environment variable so the secret is not visible
                            in process listings). With --dap the attach request's
                            own secret is used
  --listen <host:port>      with --dap: serve one DAP client on this TCP address
                            (not stdio), attached to the JDWP address given
                            as the positional argument. Refuses non-loopback
                            addresses unless --allow-non-loopback is also passed
  --allow-non-loopback      with --dap --listen: allow binding to a non-loopback
                            address (unsafe on untrusted networks)
  --trace <file>            with --dap: append every DAP message to this file, to see what
                            an editor sends (or set CLIF_DAP_TRACE; secrets are hidden)
  --dap                     speak the Debug Adapter Protocol on stdin/stdout instead
                            of showing a prompt, for an editor's debug extension. The
                            editor's attach request carries host, port, pathMappings
                            and sourceRoots; the other options here do not apply

Type help at the (clif debug) prompt for its commands.
`

const parseUsage = `usage: clif parse <file-or-dir> [...]

Parse CFML files and report, per file, how long the parse took and how many
functions and component references it found, then the totals.
`

const scanUsage = `usage: clif scan [options] <file-or-dir> [...]

Parse CFML files with the tree-sitter grammar and report every file it could
not parse, with the position of each error.

  --out <file>   write the report here instead of stdout
  --format <f>   text, md, or json (defaults from --out extension, or text)
  --json         shorthand for --format json
`

const formatUsage = `usage: clif format [-w] [--allow-non-whitespace] [--root <dir>] [--follow-symlinks] <file> [...]

Format CFML files to stdout, or in place with -w. The formatting settings are
read from each file's governing .clif.json.

  -w                      rewrite the file in place
  --allow-non-whitespace  permit changes beyond whitespace (off by default)
  --root <dir>            read formatting config from this directory's
                          .clif.json instead of each file's own
  --follow-symlinks       with -w, rewrite a symlinked file's target wherever
                          it is. Without it a link is followed only to a file
                          in its own directory or beneath it, or beneath --root
`

const depsUsage = `usage: clif deps [--mermaid] <dir-or-file> [...]

Print the transitive dependency graph of the given files, as JSON.

  --mermaid   print a Mermaid diagram instead
`

const refsUsage = `usage: clif refs [--mermaid] <component-or-function> <dir> [...]

Find references to a component (a dot-path) or a function (a bare name) in
the given directories, as JSON. Lines in it count from 0. The references to a
controller's action include the framework routes to it.

  --mermaid   print a Mermaid diagram instead

  e.g. clif refs packages.finance.service ./src
       clif refs getReport ./src
`

const explainUsage = `usage: clif explain [--root <dir>] [--no-infer-args] <file> <line> [call-substring]

Trace how each call site on a line resolved, or why it did not: which rule
typed the receiver, which resolver fired for each hop of a chain, and whether
the method was found. A last line says what the unresolved report does with the
call: counts it, sets it aside as a built-in, or reports it. The line is
1-based. A call-substring keeps only the calls whose text contains it.

  --root <dir>   read .clif.json and index files from this directory,
                 as unresolved's directory argument does (default: the
                 file's own directory, whose nearest config can differ from
                 the one a project-wide scan used)
  --no-infer-args  do not type an untyped argument from what its callers
                 pass it, as unresolved --no-infer-args (inference is on
                 by default, as it is for unresolved)

  e.g. clif explain directcontent.cfc 104
       clif explain directcontent.cfc 104 createTemplate
       clif explain --root ../acmeweb/webroot directcontent.cfc 104
`

// positional returns a as a path or other plain argument, or exits naming it
// when it looks like an option the command did not recognise. Without it a
// mistyped flag was taken for a path: `cflint --wirte .` linted a directory
// called --wirte, and `parse -x` reported that no such file exists.
func positional(a, usage string) string {
	return positionalOr(a, usage, 1)
}

// positionalOr is positional for a command whose usage errors exit with code,
// as clif cflint's do with 2, keeping 1 to mean findings.
func positionalOr(a, usage string, code int) string {
	if strings.HasPrefix(a, "-") && a != "-" {
		fmt.Fprintf(os.Stderr, "unknown option %q\n\n%s", a, usage)
		os.Exit(code)
	}

	return a
}
