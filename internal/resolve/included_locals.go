package resolve

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// A template runs where it is included: in its includer's variables scope,
// and inside the includer's function when the include is written in one, so
// an unscoped name the template reads but never sets is whatever the includer
// holds by that name at the include. Mura's configBean.applyDbUpdates declares
// `var dbUtility = getBean("dbUtility")` and includes every dbUpdates/*.cfm,
// each of which calls dbUtility.setTable() and nothing else gives it a type.
//
// includerHeld asks each include site that reaches the template what the name
// holds at that line, as any receiver is asked. Every site must answer; the
// answer is their union. A template that assigns or declares the name itself
// is not asked about, since its own value may be the one read.

const maxIncluderSites = 16

func (r *Resolver) includerHeld(variable string, pr *parser.ParseResult, tr *callTrace, ctx lookupCtx) string {
	if pr == nil || pr.URI == "" || ctx.depth >= maxAssignedDepth {
		return ""
	}

	name := variable
	if rest, ok := strings.CutPrefix(strings.ToLower(variable), "local."); ok {
		name = variable[len(variable)-len(rest):]
	}

	// `variables.helper` in an included template is the includer's variables
	// scope, which is where the includer sets `helper`: TestBox's reporters
	// set variables.helper and every partial they render reads it so.
	if len(name) > len("variables.") && strings.EqualFold(name[:len("variables.")], "variables.") {
		name = name[len("variables."):]
	}

	// A name, or a member of one: an FW/1 view's partial reads rc.contentBean
	// as the view including it holds it.
	base, member, dotted := strings.Cut(name, ".")
	if base == "" || strings.ContainsAny(name, "[(") || isCFMLScope(base) || dotted && (member == "" || strings.Contains(member, ".")) {
		return ""
	}

	g := r.includes()
	if g == nil {
		return ""
	}

	file := cfpath.FromURI(string(pr.URI))

	extra := r.frameworkIncludeHosts(file)
	if len(g.rev[pathKey(file)]) == 0 && len(extra) == 0 {
		return ""
	}

	// The answer does not depend on where in the template the name is read,
	// and a template's untyped names are read once per call made on them.
	// ctx.callers is in the key because pass 1 runs with callers=false and
	// lateReceiverComponent retries with callers=true at the same depth.
	key := pathKey(file) + "\x00" + strings.ToLower(variable) + "\x00" + strconv.Itoa(ctx.depth) + "\x00" + strconv.FormatBool(ctx.callers) + "\x00" + strconv.FormatUint(g.gen, 10)

	r.mu.RLock()
	cached, hit := r.includerCache[key]
	r.mu.RUnlock()

	if hit {
		if cached != "" {
			tr.addf("resolved %q to %q: what every file including this one holds by that name at the include", variable, cached)
		}

		return cached
	}

	reentry := markHandlerReentry()
	answer := ""

	if !setsName(pr.Content, pr.Assignments, name) {
		answer = r.includerHeldUncached(variable, file, g, extra, ctx)
	}

	if !reentry.tainted() {
		r.mu.Lock()
		if r.includerCache == nil || len(r.includerCache) >= 8192 {
			r.includerCache = map[string]string{}
		}

		r.includerCache[key] = answer
		r.mu.Unlock()
	}

	if answer != "" {
		tr.addf("resolved %q to %q: what every file including this one holds by that name at the include", variable, answer)
	}

	return answer
}

func (r *Resolver) includerHeldUncached(variable, file string, g *includeGraph, extra []includeHost, ctx lookupCtx) string {
	includers := g.rev[pathKey(file)]

	if len(includers) == 0 && len(extra) == 0 {
		return ""
	}

	var (
		comps   []string
		sites   int
		dynamic bool
	)

	for _, k := range includers {
		path := g.paths[k]

		hpr := r.handlerParse(path)
		if hpr == nil {
			return ""
		}

		dir := filepath.Dir(path)

		for _, site := range hpr.IncludeSites() {
			if !slices.ContainsFunc(r.includeTargets(site.Path, path), func(t string) bool { return cfpath.SamePath(t, file) }) {
				continue
			}

			sites++
			if sites > maxIncluderSites {
				return ""
			}

			line := uint32(hpr.LineOf(site.Offset)) //nolint:gosec // a file offset's line count is non-negative
			caller := hpr.FuncScopeAt(int(line)).Name

			comp, _ := r.receiverComponentD(variable, line, caller, "", hpr, dir, nil, lookupCtx{depth: ctx.depth + 1, callers: ctx.callers})
			if !heldAt(comp, dir, r, &comps, &dynamic) {
				return ""
			}
		}
	}

	// A framework's own computed include (coldboxErrorHosts).
	for _, h := range extra {
		hpr := r.handlerParse(h.path)
		if hpr == nil {
			return ""
		}

		sites++

		line := conv.Uint32(h.line)
		caller := hpr.FuncScopeAt(h.line).Name

		comp, _ := r.receiverComponentD(variable, line, caller, "", hpr, filepath.Dir(h.path), nil, lookupCtx{depth: ctx.depth + 1, callers: ctx.callers})
		if !heldAt(comp, filepath.Dir(h.path), r, &comps, &dynamic) {
			return ""
		}
	}

	if sites == 0 {
		return ""
	}

	// An includer that holds the name as `$any` (a component created from a
	// runtime path, `<cfobject component="#application.htmlUtilsPath#">`) has
	// not failed to type it: the value is dynamic, and the template reads a
	// dynamic value. `$any` swallows the other alternatives, as it does in a
	// union of branches.
	if dynamic {
		return "$any"
	}

	slices.Sort(comps)

	return strings.Join(comps, "|")
}

// heldAt adds what an include site's includer holds to comps, or to dynamic
// when it holds `$any`, and reports whether the site answered at all. A site
// that holds nothing typed, or a built-in or native value, does not.
func heldAt(comp, dir string, r *Resolver, comps *[]string, dynamic *bool) bool {
	if comp == "$any" {
		*dynamic = true

		return true
	}

	if comp == "" || strings.HasPrefix(comp, "$") {
		return false
	}

	for alt := range strings.SplitSeq(r.pathsOf(comp, dir), "|") {
		if !lex.ContainsFold(*comps, alt) {
			*comps = append(*comps, alt)
		}
	}

	return true
}

// setsName reports whether content assigns or declares name anywhere in its
// code, as the parse reads its assignments (writes, asked only once content
// mentions name): an assignment (=, op= or ++/--, with a local. or
// variables. scope or none), a var, a for-in loop variable, a cfset, or a
// CF tag's attribute or a named argument naming it as the variable it fills.
// A write in a comment, spelled inside a string or in markup, sets nothing.
func setsName(content string, writes func() []parser.Assignment, name string) bool {
	// Every form below names the variable.
	if name == "" || !mentions(content, name) {
		return false
	}

	return setsNameIn(writes(), name)
}

// setsNameIn is setsName over the assignments as.
func setsNameIn(as []parser.Assignment, name string) bool {
	return len(writesTo(as, name, writeRule{scopes: []string{"local", "variables"}, compound: true})) > 0 || declaresName(as, name)
}

// isCFMLScope reports whether s names one of CFML's own scopes. An FW/1 or
// ColdBox view's rc and prc are not among them: they are variables the view
// holds, and a template it includes reads them.
func isCFMLScope(s string) bool {
	switch strings.ToLower(s) {
	case "local", "variables", "this", "arguments", "session", "application", "request", "server", "url", "form", "cgi", "cookie", "client":
		return true
	default:
		return false
	}
}

// frameworkIncludeHosts are the include sites the include graph cannot see
// for file: ColdBox's error template and a computed include naming the file's
// directory. Cached per file, since includerHeld asks for every untyped name
// a template reads, and finding them reads files.
func (r *Resolver) frameworkIncludeHosts(file string) []includeHost {
	o := r.owner()
	key := r.mappingsKey + "\x00" + pathKey(file)

	o.mu.RLock()
	hosts, ok := o.extraIncludeHosts[key]
	o.mu.RUnlock()

	if ok {
		return hosts
	}

	hosts = append(r.coldboxErrorHosts(file), r.computedIncludeHosts(file)...)

	o.mu.Lock()
	if o.extraIncludeHosts == nil {
		o.extraIncludeHosts = map[string][]includeHost{}
	}

	o.extraIncludeHosts[key] = hosts
	o.mu.Unlock()

	return hosts
}
