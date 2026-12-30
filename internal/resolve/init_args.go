package resolve

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// A component's constructor argument is what every construction passes it.
// cfwheels' CLI services are built as `new services.Templates( helpers = h )`
// and keep it as `variables.helpers = arguments.helpers;`, and ColdBox's
// BoxLangProvider makes its stats with `new BoxLangStats( this )`. Nothing in
// the component says what the argument is, and every call on the variable was
// "has no component ref".
//
// inferInitArgument is argumentFromCallers for init: its callers are found by
// the component's file name, since `init(` is in every file. A `new X( … )`
// whose path resolves to the component is a construction, as is an `init()`
// call the existing caller check places on it (createObject( … ).init( … )).
// Any other mention of the name in a string (getInstance( "X" ),
// createObject without an init on its line) is a construction that cannot be
// read, and leaves the argument untyped.
//
// initArgMember carries the answer into the component: a variables.x whose
// only assignments are `variables.x = arguments.p` inside init holds what p is
// given.

func (r *Resolver) inferInitArgument(fd *parser.FunctionDef, pos int, file string, ctx lookupCtx) string {
	return r.constructorArguments(fd, pos, file, ctx, "")
}

// ConstructorFieldTarget supplies confidence evidence only. A self-typed
// property can disagree with the required argument stored in it. Keep the
// declaration authoritative for normal lookup.
func (r *Resolver) ConstructorFieldTarget(pr *parser.ParseResult, variable, declared string) string {
	name, ok := strings.CutPrefix(strings.ToLower(variable), "variables.")
	if !ok || name == "" || pr == nil || !pr.URI.IsFile() || len(r.owner().InferArgsFiles) == 0 {
		return ""
	}

	file := fileuri.Path(pr.URI)
	if !slices.ContainsFunc(pr.PropertySymbols(), func(p parser.PropertySymbol) bool {
		return strings.EqualFold(p.Name, name) && strings.EqualFold(p.Type, declared)
	}) || !samePath(r.ComponentPath(declared, filepath.Dir(file)), file) {
		return ""
	}

	param := initStoredArg(pr, name)
	if param == "" {
		return ""
	}

	for i := range pr.Funcs {
		fd := &pr.Funcs[i]
		if !strings.EqualFold(fd.Name, "init") {
			continue
		}

		for j := range fd.Arguments {
			arg := &fd.Arguments[j]
			if !strings.EqualFold(arg.Name, param) || !arg.Required || arg.Type != "" && !strings.EqualFold(arg.Type, "any") {
				continue
			}

			path := r.constructorArguments(fd, j, file, lookupCtx{}, declared)
			if strings.Contains(path, "|") || samePath(path, file) {
				return ""
			}

			return path
		}
	}

	return ""
}

func (r *Resolver) constructorArguments(fd *parser.FunctionDef, pos int, file string, ctx lookupCtx, selfType string) string {
	base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))

	files := r.callerFiles(base)
	for _, f := range r.callerFiles(quotedCallerKey(base)) {
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}

	if len(files) == 0 || exceedsCallerLimit(len(files), r.CallerInferenceLimits.MaxConstructorFiles) {
		return ""
	}

	acc := &initArgSites{selfType: selfType, r: r, fd: fd, pos: pos, file: file, base: base, argName: fd.Arguments[pos].Name, ctx: ctx}

	for _, path := range files {
		if !acc.scan(path) {
			return ""
		}
	}

	if acc.sites == 0 {
		return ""
	}

	slices.Sort(acc.comps)

	return strings.Join(acc.comps, "|")
}

// initArgSites gathers what the constructions of one component pass one init
// argument, file by file.
type initArgSites struct {
	r          *Resolver
	fd         *parser.FunctionDef
	ctx        lookupCtx
	file, base string
	selfType   string
	argName    string
	comps      []string
	pos, sites int
}

// take records what one construction passes, expr read at line in caller of
// hpr. It reports false when the construction cannot be typed.
func (a *initArgSites) take(expr []parser.Token, line uint32, caller string, hpr *parser.ParseResult, dir string) bool {
	a.sites++
	if exceedsCallerLimit(a.sites, a.r.CallerInferenceLimits.MaxCallSites) {
		return false
	}

	comp := a.r.argumentExprComponent(expr, line, caller, hpr, dir, a.ctx)
	if a.selfType == "" && comp == "" && forwardedArg(expr) {
		a.sites--

		return true
	}

	if comp == "" {
		return false
	}

	for alt := range strings.SplitSeq(a.r.pathsOf(comp, dir), "|") {
		if !lex.ContainsFold(a.comps, alt) {
			a.comps = append(a.comps, alt)
		}
	}

	return true
}

// scan reads the constructions in the file at path. It reports false when
// one cannot be read or typed.
func (a *initArgSites) scan(path string) bool {
	hpr := a.r.handlerParse(path)
	if hpr == nil {
		return false
	}

	dir := filepath.Dir(path)
	tokens := rawTokens(hpr.Content)
	read := map[int]bool{}

	for _, site := range a.r.constructions(tokens, a.base, a.file, dir) {
		read[site.line] = true

		expr, passed := callArgumentAt(tokens, site.at, a.pos, a.argName)
		if !passed && a.selfType != "" {
			return false
		}

		if passed && !a.take(expr, conv.Uint32(site.line), hpr.FuncScopeAt(site.line).Name, hpr, dir) {
			return false
		}
	}

	calls := hpr.AllCalls()
	for ci := range calls {
		call := &calls[ci]
		if !strings.EqualFold(call.FuncName, "init") {
			continue
		}

		if ours, known := a.r.callIsTo(call, hpr, path, a.fd, a.file, dir, a.ctx); !ours || !known {
			continue
		}

		read[int(call.Line)] = true

		expr, passed := callSiteArgument(tokens, call, a.pos, a.argName)
		if !passed && a.selfType != "" {
			return false
		}

		if passed && !a.take(expr, call.Line, call.Caller, hpr, dir) {
			return false
		}
	}

	ignoreType := ""
	if samePath(path, a.file) {
		ignoreType = a.selfType
	}

	for _, line := range quotedNameLines(hpr, a.base, ignoreType) {
		if a.selfType != "" || !read[line] {
			return false
		}
	}

	return true
}

type construction struct {
	at   int // the index of the component's name token
	line int
}

// constructions are the `new a.b.Name(` sites in tokens whose path, read from
// dir, is file.
func (r *Resolver) constructions(tokens []parser.Token, base, file, dir string) []construction {
	var out []construction

	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].Kind != parser.TokIdent || !strings.EqualFold(tokens[i].Value, "new") {
			continue
		}

		j := i + 1

		var dotted strings.Builder

		for j < len(tokens) && tokens[j].Kind == parser.TokIdent {
			dotted.WriteString(tokens[j].Value)

			if j+1 < len(tokens) && tokens[j+1].Kind == parser.TokDot {
				dotted.WriteByte('.')

				j += 2

				continue
			}

			break
		}

		if j+1 >= len(tokens) || tokens[j+1].Kind != parser.TokLParen || !strings.EqualFold(tokens[j].Value, base) {
			continue
		}

		if p := r.ComponentPath(dotted.String(), dir); p != "" && cfpath.SamePath(p, file) {
			out = append(out, construction{at: j, line: int(tokens[j].Line)})
		}
	}

	return out
}

// quotedNameLines are the lines on which a string in pr's code ends with
// name, as a component's dotted path does: "a.b.Name" or 'Name'. A string in
// a comment is none.
func quotedNameLines(pr *parser.ParseResult, name, ignoreType string) []int {
	if name == "" || !mentions(pr.Content, name) {
		return nil
	}

	var out []int

	for k, list := range fileCode(pr) {
		for i, t := range list {
			lit, ok := stringLiteral(t)
			if !ok || len(lit) < len(name) {
				continue
			}

			at := len(lit) - len(name)
			if !strings.EqualFold(lit[at:], name) || at > 0 && lex.IsWord(lit[at-1]) {
				continue
			}

			// Only skip the property type itself. An injection name or a
			// factory lookup on the same line still prevents inference.
			if ignoreType != "" && k == 0 && strings.EqualFold(lit, ignoreType) && i >= 2 && list[i-1].Kind == parser.TokEquals && isWord(list[i-2], "type") && inProperty(pr, t) {
				continue
			}

			out = append(out, int(t.Line)+strings.Count(t.Value[:1+at], "\n"))
		}
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// initArgMember is what variables.name holds when the file stores only an
// init argument in it (initStoredArg): what every construction passes.
func (r *Resolver) initArgMember(variable string, pr *parser.ParseResult, ctx lookupCtx) string {
	name, ok := strings.CutPrefix(strings.ToLower(variable), "variables.")
	if !ok || name == "" || strings.ContainsAny(name, ".[(") || !pr.URI.IsFile() {
		return ""
	}

	param := initStoredArg(pr, name)
	if comp := r.initArgType(pr, param, ctx); comp != "" || param == "" {
		return comp
	}

	return r.lucliDependency(pr, param)
}

// initArgGetter is what the generated getter def returns when its property is
// only ever stored from an init argument: BoxLangStats' init does
// `setCacheProvider( arguments.cacheProvider )` and reads it back through
// getCacheProvider(). A getter the file writes itself is not generated.
func (r *Resolver) initArgGetter(def *parser.FunctionDef) string {
	if def == nil || !def.URI.IsFile() || len(def.Name) <= 3 || !strings.EqualFold(def.Name[:3], "get") {
		return ""
	}

	pr := r.handlerParse(fileuri.Path(def.URI))
	if pr == nil {
		return ""
	}

	// A getter the index holds and the source never writes is the one
	// generated for a property.
	name := def.Name[3:]
	if hasWrittenFunc(pr, def.Name) {
		return ""
	}

	return r.initArgType(pr, initStoredArg(pr, name), lookupCtx{})
}

// initArgType is what init's argument param holds: its declared component
// type (BoxLangStats documents its provider's), else what every construction
// passes it.
func (r *Resolver) initArgType(pr *parser.ParseResult, param string, ctx lookupCtx) string {
	if param == "" {
		return ""
	}

	if t := r.initArgDeclared(pr, param); t != "" {
		return t
	}

	return r.argumentFromCallers("arguments."+param, "init", pr, ctx)
}

// initArgDeclared is the component init's argument param declares: a dotted
// type, or a bare name read as namedType reads one. Blueprint's init takes
// `required SchemaBuilder schemaBuilder`.
func (r *Resolver) initArgDeclared(pr *parser.ParseResult, param string) string {
	arg := argumentOf(pr, "init", param)
	if param == "" || arg == nil {
		return ""
	}

	if strings.Contains(arg.Type, ".") {
		return arg.Type
	}

	return r.bareArgumentComponent(arg.Type, pr)
}

// hasWrittenFunc reports whether pr's source declares a function called name,
// as opposed to one generated for a property: whether the parse found one
// written in it, in either syntax.
func hasWrittenFunc(pr *parser.ParseResult, name string) bool {
	spans := pr.FunctionSpans()
	for i := range spans {
		if strings.EqualFold(spans[i].Name, name) {
			return true
		}
	}

	return false
}

// initStoredArg is the init argument p when every write to name in pr is
// `variables.name = arguments.p` or `setName( arguments.p )` inside init, and
// "" otherwise.
func initStoredArg(pr *parser.ParseResult, name string) string {
	scope, ok := funcScope(pr, "init")
	if !ok {
		return ""
	}

	// Every write below names the variable.
	if name == "" || !mentions(pr.Content, name) {
		return ""
	}

	param := ""

	// store reads one write of value on line: false when it is not the
	// argument the others store.
	store := func(line int, value []parser.Token) bool {
		if line < scope.Start || line > scope.End || len(value) != 3 || !isWord(value[0], "arguments") || value[1].Kind != parser.TokDot || value[2].Kind != parser.TokIdent {
			return false
		}

		if param != "" && !strings.EqualFold(param, value[2].Value) {
			return false
		}

		param = value[2].Value

		return true
	}

	// It is written by `[variables.]name = …`, or by a call to its setter.
	for _, w := range writesTo(pr.Assignments(), name, writeRule{scopes: []string{"variables"}}) {
		if !store(w.Line, significantTokens(w.ValueText(pr.Content))) {
			return ""
		}
	}

	for _, c := range codeCalls(fileCode(pr), "set"+name) {
		if !store(int(c.name().Line), c.args()) {
			return ""
		}
	}

	return param
}

func inProperty(pr *parser.ParseResult, t parser.Token) bool {
	line, col := parser.PositionAt(pr.Content, t.Offset)
	for _, p := range pr.PropertySymbols() {
		if (line > int(p.Line) || line == int(p.Line) && col >= int(p.Col)) && (line < int(p.EndLine) || line == int(p.EndLine) && col < int(p.EndCol)) {
			return true
		}
	}

	return false
}
