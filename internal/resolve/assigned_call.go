package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
)

// The parse types `x = svc.get( id )` from the refs its own file holds. When
// svc is a variable the file never types — an abstract handler's
// variables.ormService, which only its subclasses inject — the parse leaves x
// untyped, and every call on x and on prc.x in the view the action renders was
// "has no component ref".
//
// assignedFromCall reads the answer at lookup time instead: the last
// `x = receiver.method( … )` before the call, on one line, with the receiver
// typed as any receiver is (subclassComponent among the steps) and the
// method's return taken per alternative, each alternative of a receiver
// standing for the components its subclasses hold. Every alternative must
// return a component, or there is no answer.
//
// Only a bare or local. name, prc.name and FW/1's rc.name, and only a single call: a chain
// (`svc.get().x()`) or an expression is the parse's. It runs after the other
// steps and so never overrides one.

const maxAssignedDepth = 3

// lookupCtx is what a receiver lookup carries beyond the variable: how many
// assignments deep it is (assignedFromCall), and, when the view handoff is
// reading a handler action on behalf of one subclass, that leaf: the base's
// own receivers are then what that subclass holds, not what every one does.
type lookupCtx struct {
	depth int
	leaf  string
	call  *parser.CallSite
	// callers lets an untyped argument be typed by what its callers pass,
	// inside the lookup. It is set only when canResolveCall asks again for
	// a call nothing else answered: asked for every receiver, inference was
	// most of an acmeweb scan's CPU.
	callers bool
}

// assignedKeyedElement is the element an assignment of a keyed read proves:
// `field = fields[idx]` is the element of the collection the read indexes,
// whose contract elementOf answers — or "" when the read is not one.
func (r *Resolver) assignedKeyedElement(variable, rhs string, line uint32, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, tr *callTrace, depth int, leaf string) string {
	start := 0
	if scope, ok := enclosingScope(pr, line); ok {
		start = scope.Start
	}

	// An element of what a call returns: `rc.order.getOrderDeliveries()[ i ]`
	// is an element of the relationship the getter returns.
	if m := chainKeyedRead(rhs); m != nil {
		comp := r.elementOfAt(m[1], int(line), start, beforeByte, caller, pr, baseDir, depth+1, leaf)
		if comp != "" && !strings.HasPrefix(comp, "$") {
			tr.addf("resolved %q to %q: it is assigned an element of %q, whose elements are %q", variable, comp, m[1], comp)

			return comp
		}

		return ""
	}

	if !isExactKeyedRead(rhs) {
		if target, ok := subscriptTarget(rhs); ok {
			comp := r.elementOfAt(target, int(line), start, beforeByte, caller, pr, baseDir, depth+1, leaf)
			if comp != "" && !strings.HasPrefix(comp, "$") {
				tr.addf("resolved %q to %q: it is assigned an element of %q, whose elements are %q", variable, comp, target, comp)

				return comp
			}
		}

		return ""
	}

	k := indexedRead(rhs)
	if k == nil || isScopeWord(k[1]) {
		return ""
	}

	comp := r.elementOfAt(rhs, int(line), start, beforeByte, caller, pr, baseDir, depth+1, leaf)

	if comp == "" {
		// An element of a value that is itself dynamic is dynamic:
		// `msg = messages[ 1 ]` where messages is a Java list's result.
		if held, _ := r.receiverComponentD(k[1], line, caller, "", pr, baseDir, nil, lookupCtx{depth: depth + 1, leaf: leaf}); held == "$any" {
			tr.addf("resolved %q to \"$any\": it is assigned an element of %q, which is dynamic", variable, k[1])

			return "$any"
		}
	}

	if comp != "" {
		tr.addf("resolved %q to %q: it is assigned the keyed element %q, whose collection's elements are %q", variable, rhs, rhs, comp)
	}

	return comp
}

// assignedFamily is the family an assignment of the receiver proves over a
// parse-time dynamic guess: the construction of a registry listing read —
// createObject("component", listing[key]) — is a member of the family the
// recipes' guards serve. Only a family answers here; anything else leaves
// the parse's guess standing.
func (r *Resolver) assignedFamily(variable string, line uint32, caller string, pr *parser.ParseResult, baseDir string, ctx lookupCtx) string {
	comp := r.assignedFromCall(variable, line, caller, pr, baseDir, nil, lookupCtx{depth: ctx.depth, callers: ctx.callers})
	if strings.HasPrefix(comp, familyPrefix) {
		return comp
	}

	return ""
}

// splitAssignedVariable is the bare name a lookup of variable reads the
// assignment of, the container it is a key of (prc, rc or arguments, "" for a
// plain variable), and whether it was written variables.x.
func splitAssignedVariable(variable string) (name, container string, scoped bool) {
	name = variable

	switch lower := strings.ToLower(variable); {
	case strings.HasPrefix(lower, "variables."):
		// The component's own variable, which any function may have set.
		name, scoped = variable[10:], true
	case strings.HasPrefix(lower, "prc."):
		name, container = variable[4:], "prc"
	case strings.HasPrefix(lower, "rc."):
		// FW/1's request context, as a controller fills it.
		name, container = variable[3:], "rc"
	case strings.HasPrefix(lower, "arguments.rc."):
		name, container = variable[13:], "rc"
	case strings.HasPrefix(lower, "arguments."):
		// A defaulted or re-set argument: the body writes arguments.x itself.
		name, container = variable[10:], "arguments"
	case strings.HasPrefix(lower, "local."):
		name = variable[6:]
	}

	return name, container, scoped
}

// foundAssignment is the last assignment a variable's lookup reads: its
// right-hand side, the line it is on (-1 when not known), and the line and
// function the right-hand side is typed in.
type foundAssignment struct {
	rhs        string
	evalCaller string
	at         int
	atByte     int
	evalLine   uint32
}

// lastAssignment finds the assignment of name that reaches line: a key of a
// container (prc, rc, arguments) written in the enclosing function, a local,
// or the component's variable some other function set. Where the assignment
// was made in another function, it is typed there, not at the lookup's line.
func (r *Resolver) lastAssignment(variable, name, container string, scoped bool, line uint32, beforeByte int, caller string, start int, pr *parser.ParseResult) (foundAssignment, bool) {
	f := foundAssignment{evalLine: line, evalCaller: caller}

	var ok bool

	if container != "" {
		if !mentions(sourceText(pr.Content, start, int(line)), container+"."+name) {
			return f, false
		}

		f.rhs, f.at, ok = lastMemberWrite(pr.Content, onLines(pr.Assignments(), start, int(line)-1), container, name)

		return f, ok
	}

	f.rhs, f.at, f.atByte, _, ok = r.localAssignmentBefore(pr, name, start, int(line), beforeByte)
	if ok && scoped && lineDeclaresLocal(lineOfContent(pr.Content, f.at)) {
		// `var x = …` is a local, not the variables.x asked about.
		ok = false
	}

	if !ok && start > 0 && (variable == name || scoped) {
		f.rhs, f.at, ok = r.variablesAssignment(pr, name, caller, start, int(line), scoped)
		if ok {
			// Typed where it was assigned: `variables.x = arguments.x` in
			// init() reads init's argument, not the caller's.
			f.evalLine = conv.Uint32(f.at)
			if scope, found := enclosingScope(pr, f.evalLine); found {
				f.evalCaller = scope.Name
			}
		}
	}

	return f, ok
}

func (r *Resolver) assignedFromCall(variable string, line uint32, caller string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	depth := ctx.depth
	if pr == nil || depth >= maxAssignedDepth || variable == "" || strings.ContainsAny(variable, "[(") {
		return ""
	}

	name, container, scoped := splitAssignedVariable(variable)

	if name == "" || strings.Contains(name, ".") {
		return ""
	}

	start := 0
	if scope, ok := enclosingScope(pr, line); ok {
		start = scope.Start
	}

	beforeByte := 0
	if ctx.call != nil && ctx.call.HasSpan {
		beforeByte = int(ctx.call.StartByte)
	}

	found, ok := r.lastAssignment(variable, name, container, scoped, line, beforeByte, caller, start, pr)
	if !ok {
		return ""
	}

	rhs, at, evalLine, evalCaller := found.rhs, found.at, found.evalLine, found.evalCaller

	// A conditional's branches are read where the assignment is made, so a
	// name one of them gives and the function reassigns after it is read
	// before that.
	shapeLine := evalLine
	if at >= 0 {
		shapeLine = conv.Uint32(at)
	}

	if comp := r.assignedShape(variable, rhs, line, shapeLine, found.atByte, evalCaller, pr, baseDir, tr, ctx); comp != "" {
		return comp
	}

	if native := reachingLiteral(rhs, evalCaller == caller, container, pr.Assignments(), pr.Content, name, start, at, int(line)); native != "" {
		return r.resolveReachingLiteral(native, rhs, variable, name, caller, evalCaller, container, baseDir, scoped, start, at, line, pr, tr, ctx)
	}

	// `var mmRBF = application.rbFactory`: an alias of a name, which is
	// typed as that name is at the line (Masa's form builder reads the
	// resource bundle factory a startup template assigns).
	if isDottedName(rhs) && !strings.EqualFold(rhs, variable) && !strings.EqualFold(rhs, name) {
		return r.aliasedComponent(variable, rhs, evalLine, evalCaller, pr, baseDir, tr, lookupCtx{depth: depth + 1, leaf: ctx.leaf, callers: ctx.callers})
	}

	recv, calls, isCall := collectionCallChain(rhs)
	if static := staticQualifierOf(rhs); static != "" {
		// It is called on a component, which nothing the variable held is.
		recv = ""
		_, calls, isCall = collectionCallChain(strings.TrimSpace(rhs)[len(static)+len("::"):])
	}

	if !isCall || recv == "" && isScopeWord(calls[0].name) {
		return ""
	}

	// `x = x.save()`: the call is made on what x held before the line, so
	// the receiver is read there. Without the assignment's line it cannot be.
	at32 := evalLine

	if selfAssigned(recv, variable, container, name) {
		if at < 0 {
			return ""
		}

		at32 = conv.Uint32(at)
	} else if strings.EqualFold(strings.TrimPrefix(strings.ToLower(recv), "variables."), strings.ToLower(name)) {
		return ""
	}

	callCtx := ctx
	if found.atByte > 0 {
		callCtx.call = &parser.CallSite{
			Line:      at32,
			Caller:    evalCaller,
			StartByte: conv.Uint32(found.atByte),
			HasSpan:   true,
		}
	}

	answer := r.typeCallExpr(rhs, at32, evalCaller, pr, baseDir, callCtx, true)

	if placeholderOverwritten(variable, rhs, answer, ctx.call, tr) {
		return ""
	}

	if answer != "" {
		tr.addf("resolved %q to %q: the last assignment to it is %s", variable, answer, rhs)
	}

	return answer
}

// assignedShape is what a right-hand side of one of three shapes holds: a
// conditional, the union of its branches; an element of a registry a
// component registry recipe fills; or an element read under a key the
// assignment spells. "" when it is none of them, or holds nothing known.
func (r *Resolver) assignedShape(variable, rhs string, line, evalLine uint32, beforeByte int, evalCaller string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	// `copy = duplicate( orig )` is a copy of orig, an instance of the same
	// component: it is typed as orig is at the line.
	if m := duplicateCall(rhs); m != nil && !strings.EqualFold(m[1], variable) && !strings.EqualFold(m[1], strings.TrimPrefix(strings.ToLower(variable), "local.")) {
		// A function written onto either one (`orig.injected = function(){}`) is
		// a member the component does not declare, and the duplicate carries
		// it: Lucee's mixin tests. Such a pair has members the component does
		// not declare, so it is dynamic rather than the component.
		if r.membersWrittenOn(pr, line, m[1], variable) {
			tr.addf("resolved %q to \"$any\": it is a duplicate of %s and a function was written onto one of them", variable, m[1])

			return "$any"
		}

		comp, _ := r.receiverComponentD(m[1], evalLine, evalCaller, "", pr, baseDir, nil, lookupCtx{depth: ctx.depth + 1, leaf: ctx.leaf, callers: ctx.callers})
		if comp != "" && !strings.HasPrefix(comp, "$") {
			tr.addf("resolved %q to %q: it is a duplicate of %s", variable, comp, m[1])

			return comp
		}

		return ""
	}

	// `x = cond ? a : b`. Without an answer the rules below may still read
	// it: an element read that falls back to null is the registry's.
	if branches, ok := ternaryBranches(rhs); ok {
		if comp := r.assignedTernary(variable, branches, evalLine, evalCaller, pr, baseDir, tr, ctx); comp != "" {
			return comp
		}
	}

	// `x = dynamic.prop`: a property of a dynamic value is dynamic.
	if prefix, _, ok := strings.CutLast(rhs, "."); ok && isDottedName(rhs) {
		if held, _ := r.receiverComponentD(prefix, evalLine, evalCaller, "", pr, baseDir, nil, lookupCtx{depth: ctx.depth + 1, leaf: ctx.leaf, callers: ctx.callers}); held == "$any" {
			tr.addf("resolved %q to \"$any\": it is assigned a property of %q, which is dynamic", variable, prefix)

			return "$any"
		}
	}

	// An element of a registry a component registry recipe fills: the struct
	// the listing loop stores components in, whose elements are the family
	// the loop's package holds. Before the call-chain typing, which is the
	// other thing a right-hand side can be.
	if comp := r.registryElementRes(rhs, pr, tr); comp != "" {
		return comp
	}

	// An element read under a key the assignment spells —
	// `field = fields[idx]` — is the element of the collection the read
	// indexes, whose contract elementOf answers. Only a read that is a
	// keyed element and nothing else: a chain that starts at one runs on
	// the element, and the chain's own hops answer for the read.
	return r.assignedKeyedElement(variable, rhs, line, beforeByte, evalCaller, pr, baseDir, tr, ctx.depth, ctx.leaf)
}

// typeCallExpr is the component(s) the single call rhs (`receiver.method( … )`)
// returns, written in pr at line, with the receiver typed as any receiver is
// and the method's return taken per alternative: every one must return a
// component, or there is none. With dynamic, a method returning a dynamic
// value ("$any") makes the answer "$any", as the parse types the same
// assignment when it can see the receiver: `paragraph =
// document.createParagraph()` on acmeweb's resolver-typed document, whose
// createParagraph returns a string or one of three paragraph kinds.
func (r *Resolver) typeCallExpr(rhs string, line uint32, caller string, pr *parser.ParseResult, baseDir string, ctx lookupCtx, dynamic bool) string {
	// `Foo::build( x )`: a static method, called on the component it names.
	static := staticQualifierOf(rhs)
	if static != "" {
		rhs = strings.TrimSpace(rhs)[len(static)+len("::"):]
	}

	receiver, calls, ok := collectionCallChain(rhs)
	if !ok || static != "" && receiver != "" {
		return ""
	}

	beforeByte := 0
	if ctx.call != nil && ctx.call.HasSpan {
		beforeByte = int(ctx.call.StartByte)
	}

	var comp string

	chain := calls

	switch {
	case static != "":
		comp = r.staticPath(static)
	case receiver == "":
		comp = r.typeBareCallExpr(calls[0].name, calls[0].args, line, beforeByte, caller, pr, baseDir, ctx.depth)
		calls = calls[1:]
	case strings.EqualFold(receiver, "super"):
		comp = r.typeSuperCallExpr(calls[0], pr, baseDir, dynamic)
		calls = calls[1:]
	case !strings.HasPrefix(receiver, "["):
		var member bool

		comp, member = r.receiverComponentD(receiver, line, caller, calls[0].name, pr, baseDir, nil, lookupCtx{depth: ctx.depth + 1, leaf: ctx.leaf, callers: ctx.callers})
		if member && isReduceMethod(calls[0].name) {
			comp = ""
		}

		if comp == "" {
			// A receiver only a configured resolver names (a preset's
			// application.wo), as ComponentOf reads it.
			comp, _, _ = parser.ResolveFromCallMatch(receiver, r.Resolvers)
		}
	}

	lookup := r.FuncLookup(baseDir)

	// Each call in a chain is made on what the one before it returns. A
	// registry family is a receiver the walk itself answers: the chain past
	// it runs on the element the family proves, dynamic as it is.
	for i, c := range calls {
		if isReduceMethod(c.name) && !r.isCustomComponentMethod(comp, c.name, baseDir) {
			if reduced := r.reduceResult(c.args, 1, line, beforeByte, caller, pr, baseDir, ctx.depth); reduced != "" {
				comp = reduced

				continue
			}
		}

		if isEndMethod(c.name) && comp == nativetype.Type("array") && static == "" {
			before := chain[:len(chain)-len(calls)+i]
			if element := r.endElement(collectionExpression(receiver, before), line, beforeByte, caller, pr, baseDir, ctx.depth); element != "" {
				comp = element

				continue
			}
		}

		// A call on a dynamic value returns a dynamic value.
		if dynamic && comp == "$any" {
			return "$any"
		}

		if comp == "" || strings.HasPrefix(comp, "$") && !strings.HasPrefix(comp, "$builtin.") && !strings.HasPrefix(comp, familyPrefix) {
			return ""
		}

		next := hopReturns(lookup, comp, c, dynamic)
		if next == "" && dynamic && i == len(calls)-1 && r.untypedOnEvery(lookup, comp, c.name, baseDir) {
			// The parse types `x = svc.get()` as dynamic when it sees svc
			// and get declares no component; read here, the same assignment
			// must not say less.
			return "$any"
		}

		comp = next
	}

	if dynamic && comp == "$any" {
		return comp
	}

	if strings.HasPrefix(comp, "$") && !strings.HasPrefix(comp, "$builtin.") && !strings.HasPrefix(comp, familyPrefix) {
		return ""
	}

	return comp
}

// staticQualifierOf is the component a right-hand side starting with a static
// call names, `models.Foo` of `models.Foo::build()`, or "". `super::` and
// `static::` name none.
func staticQualifierOf(rhs string) string {
	name, _, ok := strings.Cut(strings.TrimSpace(rhs), "::")
	if !ok || !isIdent(name) && !isDottedName(name) || strings.EqualFold(name, "super") || strings.EqualFold(name, "static") {
		return ""
	}

	return name
}

// typeSuperCallExpr is what `super.f()` returns: what the parent's f does, or
// this component when that returns itself.
func (r *Resolver) typeSuperCallExpr(c chainCall, pr *parser.ParseResult, baseDir string, dynamic bool) string {
	base := r.fileExtends(pr)
	if base == "" {
		return ""
	}

	ret := hopReturns(r.FuncLookup(baseDir), base, c, dynamic)

	if own := r.selfTyped(fileuri.Path(pr.URI), baseDir, r.ResolveFunc(base, c.name, baseDir), ret); own != "" {
		return own
	}

	return ret
}

// untypedOnEvery reports whether every alternative of comp declares method
// and none of them returns a component: a value the method hands back, which
// is dynamic to whatever calls on it. One alternative lacking the method, or
// returning a component the others do not, is no answer.
func (r *Resolver) untypedOnEvery(lookup func(string, string) string, comp, method, baseDir string) bool {
	if strings.HasPrefix(comp, "$") {
		return false
	}

	for alt := range strings.SplitSeq(comp, "|") {
		if r.ResolveFunc(alt, method, baseDir) == nil {
			return false
		}

		if ret := lookup(alt, method); ret != "" && ret != "$any" {
			return false
		}
	}

	return true
}

// hopReturns is what method c returns on each alternative of comp, or "" when
// any alternative returns no component. With dynamic, "$any" when one returns
// a dynamic value and none returns nothing.
func hopReturns(lookup func(string, string) string, comp string, c chainCall, dynamic bool) string {
	var returns []string

	anyDynamic := false

	for alt := range strings.SplitSeq(comp, "|") {
		ret := lookup(alt, c.name)
		if ret == "" {
			// What some methods return depends on what they are handed
			// (Wheels' controller( "name" )); the parse asks the same way.
			// The call is spelled as a resolver matches it: `cart( )` is
			// `cart()`.
			ret = lookup(alt, parser.CallHop(c.name+"("+strings.TrimSpace(c.args)+")"))
		}

		if dynamic && ret == "$any" {
			anyDynamic = true

			continue
		}

		if ret == "" || strings.HasPrefix(ret, "$") && !strings.HasPrefix(ret, "$builtin.") {
			return ""
		}

		if !lex.ContainsFold(returns, ret) {
			returns = append(returns, ret)
		}
	}

	if anyDynamic {
		return "$any"
	}

	return strings.Join(returns, "|")
}

// typeBareCallExpr is what the unqualified call method( args ) returns, when
// only its arguments decide it (expressionReturn): a spec's
// `pluginObj = $pluginObj( config )`, whose wrapper hands config to Wheels'
// $createObjectFromRoot. A struct literal held in an argument's local is
// written into the call in its place (inlineStructArg).
func (r *Resolver) typeBareCallExpr(method, args string, line uint32, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	if r.builtinCallShadowed(method, line, caller, pr) {
		return r.localFactory(pr, method, line, caller, baseDir, depth+1)
	}

	def := r.bareFunc(method, pr, baseDir, caller)
	if def == nil {
		if strings.EqualFold(method, "createObject") {
			if comp := r.createObjectComponent(args, baseDir); comp != "" {
				return comp
			}
		}

		if isGlobalReduceBuiltin(method) {
			if comp := r.reduceResult(args, 2, line, beforeByte, caller, pr, baseDir, 0); comp != "" {
				return comp
			}
		}

		// A component registry recipe's listing read names the construction:
		// createObject("component", drivernames[dbdriver]) — the recipes
		// that walk the listing create exactly this per key and guard what
		// they keep into their containers, so the construction is a member
		// of the family their guards serve.
		if comp := r.registryListingConstruction(method, args, pr); comp != "" {
			return comp
		}

		return r.BuiltinReturnLookup(method)
	}

	// A declared return answers when the parse could not see the function:
	// a module's helper stub (cbvalidation's validate()) is found only here.
	if ret := r.ReturnComponentOf(def); ret != "" {
		if strings.HasPrefix(ret, "$") && !strings.HasPrefix(ret, "$builtin.") {
			return ""
		}

		return ret
	}

	// A factory call the configured bean rules name: the container's
	// getBean( "content" ), whose construction the policy spells.
	if comp, _, _ := parser.ResolveFromCallMatch(method+"("+args+")", r.Resolvers); comp != "" {
		return comp
	}

	if name := strings.TrimSpace(args); isIdent(name) {
		start := 0
		if scope, ok := enclosingScope(pr, line); ok {
			start = scope.Start
		}

		if lit := inlineStructArg(pr.Content, name, start, int(line)); lit != "" {
			args = lit
		}
	}

	ret := r.expressionReturn(def, method+"("+args+")", baseDir, fileuri.Path(pr.URI))
	if strings.HasPrefix(ret, "$") && !strings.HasPrefix(ret, "$builtin.") {
		return ""
	}

	return ret
}

// registryListingConstruction is the family a component construction of a
// registry listing read is a member of: createObject("component",
// listing[key]) — the second argument the listing's element read, its
// brackets not a chain. The construction of any other builtin answers
// nothing here.
func (r *Resolver) registryListingConstruction(method, args string, pr *parser.ParseResult) string {
	if !strings.EqualFold(method, "createObject") {
		return ""
	}

	pieces := producerSplit(producerTokens(args))
	if len(pieces) != 2 {
		return ""
	}

	if kind := strings.Trim(producerText(pieces[0]), "\"'"); !strings.EqualFold(strings.TrimSpace(kind), "component") {
		return ""
	}

	path := strings.TrimSpace(producerText(pieces[1]))

	m := listingRead(path)
	if m == nil {
		return ""
	}

	fact, ok := r.registryListingFamily(m[1], pr)
	if !ok {
		return ""
	}

	return familyComp(fact)
}

// lineDeclaresLocal reports whether a source line declares a local, `var x` or
// `local.x`, in its code: not in a comment or a string, and not a member
// named var or local (`x.local.y`).
func lineDeclaresLocal(line string) bool {
	tokens := significantTokens(line)

	for i := 0; i+1 < len(tokens); i++ {
		if i > 0 && tokens[i-1].Kind == parser.TokDot {
			continue
		}

		if isWord(tokens[i], "var") && tokens[i+1].Kind == parser.TokIdent || isWord(tokens[i], "local") && tokens[i+1].Kind == parser.TokDot {
			return true
		}
	}

	return false
}

// chainCall is one call of a chain: its name and its argument text.
type chainCall struct{ name, args string }

// callChain splits rhs into the dotted name it starts from and the calls made
// on it, each on what the one before returns: `svc.get( id )` is svc and get,
// `getBean( "x" ).loadBy( id = 1 ).set( rc )` no receiver and three calls. It
// fails on anything else — a property read between calls, an operator, a
// bracket — since that is not a chain of calls. Names may hold `$`, as CFML's
// do: Wheels' internal methods are $-prefixed.
func callChain(rhs string) (receiver string, calls []chainCall, ok bool) {
	s := strings.TrimSpace(rhs)

	var segs []string

	for {
		n := 0
		for n < len(s) && (s[n] == '_' || s[n] == '$' || s[n] >= '0' && s[n] <= '9' || s[n] >= 'a' && s[n] <= 'z' || s[n] >= 'A' && s[n] <= 'Z') {
			n++
		}

		if n == 0 || s[0] >= '0' && s[0] <= '9' {
			return "", nil, false
		}

		word := s[:n]
		s = strings.TrimLeft(s[n:], " \t\r\n")

		switch {
		case strings.HasPrefix(s, "("):
			end := closingParen(s)
			if end < 0 {
				return "", nil, false
			}

			// Only the first call has a receiver: after it a bare word is a
			// property read, which the default case below refuses.
			if len(calls) == 0 {
				receiver = strings.Join(segs, ".")
			}

			calls = append(calls, chainCall{word, s[1:end]})
			s = strings.TrimLeft(s[end+1:], " \t\r\n")

			if s == "" {
				return receiver, calls, true
			}
		case len(calls) == 0:
			segs = append(segs, word)
		default:
			return "", nil, false
		}

		// `?.` is the same call, made only when the receiver is not null.
		s = strings.TrimPrefix(s, "?")
		if !strings.HasPrefix(s, ".") {
			return "", nil, false
		}

		s = strings.TrimLeft(s[1:], " \t\r\n")
	}
}

// closingParen is the index of the ) closing the ( at s[0], stepping over
// quoted strings, or -1.
func closingParen(s string) int {
	depth := 0

	var quote byte

	for i := range len(s) {
		c := s[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// inlineStructArg is the literal struct name holds at line, its fields that
// are string literals, as `{a="x",b="y"}`: the last `name = { … }` between
// start and line, with every `name.key = …` after it applied (a field set to
// anything but a string literal is dropped). "" when there is none.
func inlineStructArg(content, name string, start, line int) string {
	if _, ok := lineOffset(content, start); !ok {
		return ""
	}

	tokens := significantTokens(sourceText(content, start, line))

	open := -1

	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].Kind == parser.TokIdent && strings.EqualFold(tokens[i].Value, name) &&
			(i == 0 || tokens[i-1].Kind != parser.TokDot) &&
			tokens[i+1].Kind == parser.TokEquals && tokens[i+2].Kind == parser.TokLBrace {
			open = i + 2
		}
	}

	if open < 0 {
		return ""
	}

	end := matchingBrace(tokens, open)
	if end < 0 {
		return ""
	}

	type field struct{ key, value string }

	var fields []field

	set := func(key, value string) {
		for i := range fields {
			if strings.EqualFold(fields[i].key, key) {
				fields = append(fields[:i], fields[i+1:]...)

				break
			}
		}

		if value != "" {
			fields = append(fields, field{key, value})
		}
	}

	depth := 0

	for i := open + 1; i < end; i++ {
		switch tokens[i].Kind {
		case parser.TokLBrace, parser.TokLParen, parser.TokLBracket:
			depth++
		case parser.TokRBrace, parser.TokRParen, parser.TokRBracket:
			depth--
		case parser.TokIdent:
			if depth == 0 && i+2 < end && (tokens[i+1].Kind == parser.TokEquals || tokens[i+1].Kind == parser.TokColon) {
				value := ""
				if tokens[i+2].Kind == parser.TokString && (i+3 == end || tokens[i+3].Kind == parser.TokComma) {
					value = tokens[i+2].Value
				}

				set(tokens[i].Value, value)
			}
		default:
		}
	}

	for i := end + 1; i+4 < len(tokens); i++ {
		if tokens[i].Kind == parser.TokIdent && strings.EqualFold(tokens[i].Value, name) &&
			tokens[i+1].Kind == parser.TokDot && tokens[i+2].Kind == parser.TokIdent && tokens[i+3].Kind == parser.TokEquals {
			value := ""
			if tokens[i+4].Kind == parser.TokString && (i+5 >= len(tokens) || tokens[i+5].Kind != parser.TokDot && tokens[i+5].Kind != parser.TokAmpersand) {
				value = tokens[i+4].Value
			}

			set(tokens[i+2].Value, value)
		}
	}

	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, f.key+"="+f.value)
	}

	return "{" + strings.Join(parts, ",") + "}"
}

// variablesAssignment is the last assignment to an unscoped name above the
// function the lookup is in, which CFML makes a variables-scope write:
// TestBox's `_controller = …` in beforeAll(), read by every spec in run().
// It is the parse's own rule for such a name (fileLevelRef: the nearest
// preceding assignment in the file). A variables.-scoped receiver reads the
// same assignment. Not when the function declares name as
// a local or an argument, which hides the variable, nor when the assignment
// found is a `var` or local. one, which never left its function.
func (r *Resolver) variablesAssignment(pr *parser.ParseResult, name, caller string, start, line int, scoped bool) (string, int, bool) {
	from := min(start, line)

	// A local or an argument of the same name hides an unscoped one; a
	// variables.-scoped receiver is the component's whatever the function
	// declares.
	if !scoped && (argumentOf(pr, caller, name) != nil || windowDeclaresLocal(pr.Content, from, line, name)) {
		return "", 0, false
	}

	rhs, at, ok := r.localAssignmentAt(pr, name, 0, start)
	if !ok || textDeclaresLocal(lineOfContent(pr.Content, at), name) {
		return "", 0, false
	}

	return rhs, at, true
}

// placeholderReplaced reports whether the component variable name, whose
// write at line at (in another function, or none) gives it the native type
// native, is written elsewhere in the file a value that is not that native:
// `<cfset variables._w = "">` in the pseudo-constructor and
// `<cfset variables._w = arguments.w>` in a setter. Which one a call in a
// third function sees depends on whether the setter has run, which the order
// the functions are written in does not say; the variable was a string when
// the setter came after the call and untyped when it came before. A write of
// a local or an argument of that name is not the component's.
func placeholderReplaced(pr *parser.ParseResult, name, native string, at int) bool {
	content := pr.Content

	as := pr.Assignments()
	for i := range as {
		a := &as[i]
		if a.Line == at || a.Local || !assignsName(a, content, name) {
			continue
		}

		scope, _, _ := strings.Cut(a.Target, ".")
		if strings.EqualFold(scope, "local") {
			continue
		}

		if !strings.EqualFold(scope, "variables") {
			if fn, ok := enclosingScope(pr, conv.Uint32(a.Line)); ok && (argumentOf(pr, fn.Name, name) != nil || windowDeclaresLocal(content, fn.Start, a.Line+1, name)) {
				continue
			}
		}

		if nativeLiteral(a.ValueLine(content, len(content))) != native {
			return true
		}
	}

	return false
}

func (r *Resolver) resolveReachingLiteral(native, rhs, variable, name, caller, evalCaller, container, baseDir string, scoped bool, start, at int, line uint32, pr *parser.ParseResult, tr *callTrace, ctx lookupCtx) string {
	outside := evalCaller != caller || at < start

	// An empty-string placeholder on a component field whose own getter
	// documents or declares a component return type (e.g. ColdBox's
	// `property name="stats" default=""` + `@return ...IStats getStats()`)
	// holds that component, not a string.
	if outside && native == "$builtin.native.string" && isEmptyStringLiteral(rhs) {
		if comp := r.getterFieldComponent(pr, name, baseDir); comp != "" {
			tr.addf("resolved %q to %q from its getter's return type (replacing empty-string placeholder)", variable, comp)

			return comp
		}
	}

	// A placeholder set outside the function asking, which another
	// function's write replaces, is not that native whatever the order
	// the functions are written in.
	if outside && placeholderReplaced(pr, name, native, at) {
		tr.addf("%q is %s where it is set, but another function writes it a value that is not one — left untyped", variable, native)

		return ""
	}

	if container == "" && !scoped && evalCaller == caller {
		if output, written := r.literalQueryOutput(pr, name, at, int(line), caller, baseDir, ctx.call); written {
			native = output
			if native == "" {
				return ""
			}
		}
	}

	// A loop header assigns its receiver anew. An earlier literal
	// initializer does not describe an unknown collection element.
	end := -1
	if scope, found := enclosingScope(pr, line); found {
		end = scope.End
	}

	if _, loop := enclosingLoop(r.loopsOf(pr)[strings.ToLower(name)], strings.ToLower(name), int(line), start, end); loop {
		return ""
	}

	tr.addf("resolved %q to %q from its local assignment and output lifetime", variable, native)

	return native
}

func isEmptyStringLiteral(rhs string) bool {
	s := strings.TrimSpace(rhs)

	return s == `""` || s == `''`
}

func isNonComponentReturn(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "any", "void", "string", "numeric", "boolean", "struct", "array", "query", "date", "binary", "xml", "uuid", "guid", "function", "component":
		return true
	default:
		return false
	}
}

// getterFieldComponent returns the component type of a component-level field
// when the same file defines a zero-argument getter `get<Name>()` whose
// declared or documented return type resolves to a component file and whose
// body returns `variables.<name>` (or `<name>`).
func (r *Resolver) getterFieldComponent(pr *parser.ParseResult, name, baseDir string) string {
	want := "get" + strings.ToLower(name)
	wantVar := "variables." + strings.ToLower(name)
	wantBare := strings.ToLower(name)

	for i := range pr.Funcs {
		f := &pr.Funcs[i]
		if len(f.Arguments) != 0 || !strings.EqualFold(f.Name, want) {
			continue
		}

		cand := f.ReturnType
		if cand == "" || isNonComponentReturn(cand) {
			cand = f.DocReturn
		}

		if cand == "" || isNonComponentReturn(cand) {
			continue
		}

		if r.ComponentPath(cand, baseDir) == "" {
			continue
		}

		if getterReturnsField(pr, f.Name, wantVar, wantBare) {
			return cand
		}
	}

	return ""
}

func getterReturnsField(pr *parser.ParseResult, funcName, wantVar, wantBare string) bool {
	spans := pr.FunctionSpans()
	for i := range spans {
		sp := &spans[i]
		if !strings.EqualFold(sp.Name, funcName) {
			continue
		}

		sc := parser.NewScriptScanner(sp.BodyText(pr.Content))

		tok := sc.NextSkipComments()
		if tok.Kind != parser.TokIdent || !strings.EqualFold(tok.Value, "return") {
			continue
		}

		var b strings.Builder

		for {
			t := sc.NextSkipComments()
			if t.Kind == parser.TokEOF || t.Kind == parser.TokSemicolon {
				break
			}

			b.WriteString(t.Value)
		}

		expr := strings.ToLower(b.String())
		if expr == wantVar || expr == wantBare {
			return true
		}
	}

	return false
}

// textDeclaresLocal reports whether text declares name as a local or an argument:
// `var name`, `local.name` or a <cfargument …name="name">, case-insensitively,
// as the expression
//
//	(?i)(?:\bvar\s+|\blocal\.|<cfargument\s[^>]*name\s*=\s*["'])<name>\b
//
// matched it. It looks only where name is, and what precedes it there: the
// expression, compiled per name and run over the function above every call,
// was 4% of an acmeweb scan's CPU. TestTextDeclaresLocalMatchesTheExpression holds
// the two together.
func textDeclaresLocal(text, name string) bool {
	if name == "" {
		return false
	}

	for at := 0; ; {
		i := parser.IndexFoldFrom(text, name, at)
		if i < 0 {
			return false
		}

		at = i + 1

		// \b after the name: its last character and the next differ in being
		// word characters, or it ends the text on a word character.
		end := i + len(name)
		last := lex.IsWord(text[end-1])

		if end < len(text) && last == lex.IsWord(text[end]) || end == len(text) && !last {
			continue
		}

		if precededByLocal(text, i) || precededByVar(text, i) || precededByArgumentName(text, i) {
			return true
		}
	}
}

func precededByLocal(text string, i int) bool {
	const p = "local."

	return i >= len(p) && strings.EqualFold(text[i-len(p):i], p) && wordStart(text, i-len(p))
}

func precededByVar(text string, i int) bool {
	_, ok := varMarker(text, i)

	return ok
}

// precededByArgumentName is <cfargument\s[^>]*name\s*=\s*["'] ending at i.
func precededByArgumentName(text string, i int) bool {
	_, ok := argumentNameMarker(text, i)

	return ok
}

// wordStart is \b before text[i] when text[i] is a word character.
func wordStart(text string, i int) bool {
	return i == 0 || !lex.IsWord(text[i-1])
}

// selfAssigned reports whether receiver, the receiver of the call assigned to
// variable, is variable itself, however its arguments. prefix is spelled.
func selfAssigned(receiver, variable, container, name string) bool {
	if strings.EqualFold(receiver, variable) {
		return true
	}

	return container != "" && strings.EqualFold(strings.TrimPrefix(strings.ToLower(receiver), "arguments."), container+"."+strings.ToLower(name))
}

// placeholderOverwritten reports whether answer, what rhs types the variable
// as, is a bare placeholder struct that the call contradicts: `var document =
// StructNew()` that a custom tag then fills, called with a method a struct
// lacks, was replaced by something the parse could not see
// (nativeDefaultOverwritten).
func placeholderOverwritten(variable, rhs, answer string, call *parser.CallSite, tr *callTrace) bool {
	if call == nil || !placeholderStruct(rhs) {
		return false
	}

	method := receiverMethod(call.FuncName, call)
	if !nativeDefaultOverwritten(answer, method) {
		return false
	}

	tr.addf("set aside %q's %q: it has no method %q, so the variable holds something assigned since", variable, answer, method)

	return true
}

// placeholderStruct reports whether rhs is an empty struct made only to be
// filled or replaced: `StructNew()` with no arguments, or `{}`.
func placeholderStruct(rhs string) bool {
	compact := strings.ToLower(strings.Join(strings.Fields(rhs), ""))

	return compact == "structnew()" || compact == "{}"
}

// windowDeclaresLocal is textDeclaresLocal(sourceText(content, from, to),
// name), answered from the declarations in content found once. Asked for
// every call on an unscoped name, with the text from the function's start to
// the call, it rescanned a longer prefix of the function for each: quadratic
// in a function's length (a function of 32,000 loops took 15s). A name with a
// character that is not a word character keeps the scan.
func windowDeclaresLocal(content string, from, to int, name string) bool {
	from = max(from, 0)

	begin, ok := lineOffset(content, from)
	if !ok || to <= from {
		return false
	}

	end := len(content)
	if e, ok := lineOffset(content, to); ok {
		end = e - 1
	}

	if !allWordBytes(name) {
		return textDeclaresLocal(content[begin:end], name)
	}

	for _, d := range declaredNames.of(content, declarationsIn)[strings.ToLower(name)] {
		if d.marker >= begin && d.end <= end {
			return true
		}
	}

	return false
}

// allWordBytes reports whether name is a non-empty run of word characters.
func allWordBytes(name string) bool {
	for i := range len(name) {
		if !lex.IsWord(name[i]) {
			return false
		}
	}

	return name != ""
}

// localDeclaration is a word declared by `var `, `local.` or a <cfargument>'s
// name attribute: marker is where the declaring text starts and end where
// the word ends.
type localDeclaration struct{ marker, end int }

// declarationsIn finds every declaration textDeclaresLocal would accept in
// content, by lowercased name. Each predicate needs the name to start a word,
// and textDeclaresLocal's \b after it needs the name to end one, so a word
// declared is the whole run of word characters.
func declarationsIn(content string) map[string][]localDeclaration {
	out := map[string][]localDeclaration{}

	for s := 0; s < len(content); s++ {
		if !lex.IsWord(content[s]) || s > 0 && lex.IsWord(content[s-1]) {
			continue
		}

		e := s
		for e < len(content) && lex.IsWord(content[e]) {
			e++
		}

		marker := -1

		if precededByLocal(content, s) {
			marker = s - len("local.")
		}

		if m, ok := varMarker(content, s); ok {
			marker = max(marker, m)
		}

		if m, ok := argumentNameMarker(content, s); ok {
			marker = max(marker, m)
		}

		if marker >= 0 {
			name := strings.ToLower(content[s:e])
			out[name] = append(out[name], localDeclaration{marker: marker, end: e})
		}

		s = e - 1
	}

	return out
}

// varMarker reports whether `var` and spacing end at i, and where the "var"
// starts.
func varMarker(text string, i int) (int, bool) {
	j := i
	for j > 0 && lex.IsRegexpSpace(text[j-1]) {
		j--
	}

	if j < i && j >= 3 && strings.EqualFold(text[j-3:j], "var") && wordStart(text, j-3) {
		return j - 3, true
	}

	return 0, false
}

// argumentNameMarker reports whether <cfargument\s[^>]*name\s*=\s*["'] ends
// at i, and where the nearest "<cfargument" it accepts starts, which is the
// one a window must hold.
func argumentNameMarker(text string, i int) (int, bool) {
	if i == 0 || text[i-1] != '"' && text[i-1] != '\'' {
		return 0, false
	}

	j := i - 1
	for j > 0 && lex.IsRegexpSpace(text[j-1]) {
		j--
	}

	if j == 0 || text[j-1] != '=' {
		return 0, false
	}

	j--
	for j > 0 && lex.IsRegexpSpace(text[j-1]) {
		j--
	}

	if j < 4 || !strings.EqualFold(text[j-4:j], "name") {
		return 0, false
	}

	// [^>]* back to a "<cfargument" followed by a space character.
	j -= 4
	for k := j - 1; k >= 0 && text[k] != '>'; k-- {
		if k+len("<cfargument") < j && strings.EqualFold(text[k:k+len("<cfargument")], "<cfargument") && lex.IsRegexpSpace(text[k+len("<cfargument")]) {
			return k, true
		}
	}

	return 0, false
}

// declaredNames remembers declarationsIn's answer for the texts asked about
// most recently, as lineStarts does for line tables.
var declaredNames = &textCache[map[string][]localDeclaration]{size: declarationsSize}

// declarationsSize is roughly what a declarationsIn map holds: each name and
// its slice header, and 16 bytes per declaration.
func declarationsSize(m map[string][]localDeclaration) int {
	n := 0
	for name, ds := range m {
		n += len(name) + 48 + 16*len(ds)
	}

	return n
}

// membersWrittenOn reports whether the function holding line assigns a member
// (`name.member = …`) of either name before it: the component then has a member
// its source does not declare.
func (r *Resolver) membersWrittenOn(pr *parser.ParseResult, line uint32, names ...string) bool {
	start := 0
	if scope, ok := enclosingScope(pr, line); ok {
		start = scope.Start
	}

	var writes []parser.Assignment

	for _, name := range names {
		name = strings.TrimPrefix(strings.ToLower(name), "local.")
		if name == "" || strings.Contains(name, ".") {
			continue
		}

		if writes == nil {
			writes = onLines(pr.Assignments(), start, int(line))
		}

		if len(writesTo(writes, name, writeRule{qualified: true, member: true})) > 0 {
			return true
		}
	}

	return false
}

// aliasedComponent is what `variable = rhs` holds when rhs is a name: the
// component the name is typed as, or dynamic when it is.
func (r *Resolver) aliasedComponent(variable, rhs string, line uint32, caller string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	comp, _ := r.receiverComponentD(rhs, line, caller, "", pr, baseDir, nil, ctx)
	if comp == "$any" || (comp != "" && !strings.HasPrefix(comp, "$") && !strings.HasPrefix(comp, "$builtin.")) {
		tr.addf("resolved %q to %q: it is assigned %s", variable, comp, rhs)

		return comp
	}

	return ""
}

// reachingLiteral is the native type of a literal assignment's right-hand side
// that holds at line, or "": a struct literal is claimed of a local only (a
// field may have grown a closure key since), and none where another path may
// reach the use with another value.
func reachingLiteral(rhs string, sameFunction bool, container string, as []parser.Assignment, content, name string, start, at, line int) string {
	native := nativeLiteral(rhs)
	if native == "" || !sameFunction && strings.HasPrefix(strings.TrimSpace(rhs), "{") {
		return ""
	}

	if container == "" && at >= 0 && nativeClaimMayNotReach(as, content, name, start, at, line) {
		return ""
	}

	return native
}
