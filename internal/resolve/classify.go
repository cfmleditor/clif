package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// Verdict is what a batch run makes of one call site.
type Verdict int

const (
	// Accepted means the call resolved, to a definition or to something dynamic.
	// Target says which.
	Accepted Verdict = iota
	// Builtin means the call is a bare call to an engine function or member
	// method that the workspace does not define, which no report or map is about.
	Builtin
	// GlobalDef means the call was accepted only because
	// ClassifyOptions.GlobalDefs counts a definition anywhere in the workspace.
	GlobalDef
	// MissingBase means the call is left unchecked because a component in its
	// extends chain names no file; Classified.Base is that component.
	MissingBase
	// Unresolved means nothing accounts for the call; Classified.Reason says why.
	Unresolved
)

// ClassifyOptions are the choices a batch run makes beyond what the resolver
// itself decides.
type ClassifyOptions struct {
	// GlobalDefs accepts a bare call that any indexed file defines.
	GlobalDefs bool
	// KeepUntypedHops reports a call chained on a method that declares no
	// return type, as the open-world mode sets such calls apart as assumed
	// rather than leaving them out.
	KeepUntypedHops bool
	// WantTarget also records where an accepted call landed. It allocates a
	// recorder per call, so a run that only counts leaves it off.
	WantTarget bool
	// DeferCounts leaves a call whose fate rests on how many components
	// declare a name to be settled once the run has indexed everything it will
	// (Classified.Pending, Pending.Settle). The index grows during a scan: a
	// framework stub joins it the first time something resolves to one, which
	// in a parallel scan is whenever a worker gets there, and a count read at
	// that moment moved by one or two between runs of the same build. It is
	// ignored with GlobalDefs, whose check counts too.
	DeferCounts bool
}

// Classified is the verdict on one call, with what produced it.
type Classified struct {
	Target CallTarget
	Reason string
	Base   string
	// Rule names what decided a call set aside for its reason alone (see
	// classifyRules); empty when the resolver proved it.
	Rule    string
	Verdict Verdict
	// Pending is set instead of a verdict for a call DeferCounts left open.
	// Verdict is Unresolved until it is settled.
	Pending *Pending
}

// ClassifyCall is the one place a batch run decides whether a call resolved.
//
// `unresolved` and the code map each had their own copy of this decision, and
// the copies had drifted: the map hid a call as a builtin when it had a chain
// (`f().len()`), and by a smaller list of names, so the two disagreed about what
// was left to report. The order here is `unresolved`'s: the resolver decides
// first, so a function the workspace declares is not mistaken for the builtin
// that shares its name; only then is a builtin set aside, then the global
// definition, then a missing base.
func (r *Resolver) ClassifyCall(call *parser.CallSite, pr *parser.ParseResult, baseDir string, opt ClassifyOptions) Classified {
	var c Classified

	if opt.WantTarget {
		c.Target, c.Reason = r.ResolveCallTarget(call, pr, baseDir)
	} else {
		c.Reason = r.CanResolveCall(call, pr, baseDir)
	}

	if opt.DeferCounts && !opt.GlobalDefs {
		c.Verdict, c.Base, c.Rule, c.Pending = r.classifyPending(call, c.Reason, opt, pr, baseDir)
	} else {
		c.Verdict, c.Base, c.Rule = r.ClassifyReasonRule(call, c.Reason, opt, pr, baseDir)
	}

	// A call set aside for its reason alone is accepted as dynamic.
	if c.Verdict == Accepted && c.Reason != "" && opt.WantTarget {
		c.Target = CallTarget{Kind: TargetDynamic, FuncName: call.FuncName, Line: call.Line}
	}

	return c
}

// ClassifyReason is the verdict on a call whose resolution has already been
// run and gave reason (empty when it resolved), and the missing base when that
// is the verdict. It is the half of [Resolver.ClassifyCall] after the
// resolver, for a caller that holds the reason already, as explain does.
func (r *Resolver) ClassifyReason(call *parser.CallSite, reason string, opt ClassifyOptions) (Verdict, string) {
	return r.ClassifyReasonIn(call, reason, opt, nil, "")
}

// ClassifyReasonIn is ClassifyReason for a call whose file is at hand: with it
// a variable can be traced to the assignment that made it.
func (r *Resolver) ClassifyReasonIn(call *parser.CallSite, reason string, opt ClassifyOptions, pr *parser.ParseResult, baseDir string) (Verdict, string) {
	v, base, _ := r.ClassifyReasonRule(call, reason, opt, pr, baseDir)

	return v, base
}

// classifyInput is what a rule is asked about.
type classifyInput struct {
	call    *parser.CallSite
	reason  string
	opt     ClassifyOptions
	pr      *parser.ParseResult
	baseDir string
}

// classifyRule sets a call aside, or accepts it, for its reason alone.
type classifyRule struct {
	// name is what a trace says decided the call.
	name string
	// judgement marks a rule that is a judgement about the receiver, not a
	// proof: it is off in the strict view (ClassifyOptions.KeepUntypedHops),
	// which reports the calls nothing proves. The table's order and these
	// flags are pinned by TestTheClassifyRulesAreInTheirDocumentedOrder.
	judgement bool
	verdict   Verdict
	applies   func(r *Resolver, in *classifyInput) bool
	// guard, when set, is the part of applies that does not read what the
	// index holds of other files: a rule with one is decided by how many
	// components declare a name, or by which templates they include, so a call
	// it could apply to is settled after the run
	// (classifyPending). applies is guard and the index's test.
	guard func(r *Resolver, in *classifyInput) bool
}

// classifyRules are tried in order after the checks every view makes (an
// empty reason, a builtin, a global definition); the first that applies
// decides. The order is part of the answer: a proof is tried before a
// judgement, and among the judgements the cheaper and narrower first.
var classifyRules = []classifyRule{
	{"untypedHop", true, Accepted, func(_ *Resolver, in *classifyInput) bool { return isUntypedHop(in.reason) }, nil},
	{
		"undeclaredMember", false, Builtin, func(r *Resolver, in *classifyInput) bool { return r.isUndeclaredMemberCall(in.call, in.reason) },
		func(r *Resolver, in *classifyInput) bool { return r.undeclaredMemberGuard(in.call, in.reason) },
	},
	{"injectedDefault", true, Accepted, func(r *Resolver, in *classifyInput) bool { return r.injectedDefault(in) }, nil},
	{"assignedFromUntypedFunction", false, Accepted, func(r *Resolver, in *classifyInput) bool {
		return r.assignedFromUntypedFunction(in.call, in.reason, in.pr, in.baseDir)
	}, nil},
	{
		"sharedMember", true, Accepted, func(r *Resolver, in *classifyInput) bool { return r.isSharedMemberCall(in.call, in.reason) },
		func(r *Resolver, in *classifyInput) bool { return r.sharedMemberGuard(in.call, in.reason) },
	},
	{"namedComponentDeclares", true, Accepted, func(r *Resolver, in *classifyInput) bool { return r.namedComponentDeclares(in.call, in.reason) }, nil},
	{"nativeMemberOfUnknown", true, Builtin, func(r *Resolver, in *classifyInput) bool { return r.isNativeMemberOfUnknown(in.call, in.reason) }, nil},
	{
		"templateFunction", true, Accepted, func(r *Resolver, in *classifyInput) bool { return r.isTemplateFunctionCall(in.call, in.reason) },
		func(_ *Resolver, in *classifyInput) bool { return templateFunctionGuard(in.call, in.reason) },
	},
	{
		"distinctiveMember", true, Accepted, func(r *Resolver, in *classifyInput) bool { return r.isDistinctiveMember(in.call, in.reason) },
		func(r *Resolver, in *classifyInput) bool { return r.distinctiveGuard(in.call, in.reason) },
	},
	{"beanAccessorOfUnknown", true, Accepted, func(_ *Resolver, in *classifyInput) bool { return isBeanAccessorOfUnknown(in.call, in.reason) }, nil},
	{
		"knownNativeMember", true, Accepted, func(r *Resolver, in *classifyInput) bool { return r.isKnownNativeMember(in.call, in.reason) },
		func(r *Resolver, in *classifyInput) bool { return r.knownNativeGuard(in.call, in.reason) },
	},
}

// ClassifyReasonRule is ClassifyReasonIn that also says which rule decided,
// by name: "" for the checks every view makes and for an unresolved call.
func (r *Resolver) ClassifyReasonRule(call *parser.CallSite, reason string, opt ClassifyOptions, pr *parser.ParseResult, baseDir string) (v Verdict, base, rule string) {
	switch {
	case reason == "":
		return Accepted, "", ""
	case IsBuiltinCall(call):
		return Builtin, "", "builtin"
	case opt.GlobalDefs && r.Index.CountFunctions(call.FuncName) > 0:
		return GlobalDef, "", "globalDefinition"
	}

	in := classifyInput{call: call, reason: reason, opt: opt, pr: pr, baseDir: baseDir}

	for i := range classifyRules {
		cr := &classifyRules[i]
		if cr.judgement && opt.KeepUntypedHops {
			continue
		}

		if cr.applies(r, &in) {
			return cr.verdict, "", cr.name
		}
	}

	if base, ok := MissingBaseOf(reason); ok {
		return MissingBase, base, "missingBase"
	}

	return Unresolved, "", ""
}

// isUntypedHop reports whether reason is a chain hop whose method declares no
// return type: `svc.get().foo()` with get() untyped. What it returns is as
// dynamic as `x = svc.get()` makes x, which the same run accepts, so the run
// does not report the chained form.
func isUntypedHop(reason string) bool {
	return strings.HasPrefix(reason, "method '") && strings.Contains(reason, " has no component return type (chain to '")
}

// isUndeclaredMemberCall reports whether a call on a receiver nothing is known
// of is by the name of a member function the engine's own types have, which no
// component the workspace holds declares: it can only be that member function,
// of whatever value the receiver is. `listenerChain.len()` and
// `registry.keyExists( k )` name no component to check.
func (r *Resolver) isUndeclaredMemberCall(call *parser.CallSite, reason string) bool {
	return r.undeclaredMemberGuard(call, reason) && !r.hasWorkspaceFunction(call.FuncName)
}

// hasWorkspaceFunction reports whether any component of the workspace's own
// source in the index declares a function with this name. Bundled stubs are
// loaded into the index on demand: the Java ones declare common JVM names
// (length, size, flush, replaceAll, lastModified), which must not mask CFML
// member-method guards, and a framework's are there only once something in
// the run reached them. TestBox's Assertion declares toPath, and a scan that
// had reached it reported Lucee's `file.toPath()` on a java.io.File, which
// `explain` and the editor, not having reached it, accepted.
func (r *Resolver) hasWorkspaceFunction(name string) bool {
	if r.Index.CountFunctions(name) == 0 {
		return false
	}

	for _, d := range r.Index.Lookup(name) {
		if !frameworkapi.IsStubURI(string(d.URI)) {
			return true
		}
	}

	return false
}

// undeclaredMemberGuard is isUndeclaredMemberCall but for how many components
// declare the name.
func (r *Resolver) undeclaredMemberGuard(call *parser.CallSite, reason string) bool {
	if call.Variable == "" || !strings.HasSuffix(reason, "' has no component ref") || !strings.HasPrefix(reason, "variable '") {
		return false
	}

	return IsBuiltin(call.FuncName) && r.Index != nil
}

// sharedMemberFiles is how many components must declare a method for a call of
// it on an untyped receiver to be taken as a call on one of them.
const sharedMemberFiles = 5

// isSharedMemberCall reports whether a call on a receiver nothing is known of
// is of a method that many components of the workspace declare (`getValue`,
// `validate`, `getErrors`): a duck-typed call on one of those components, which
// nothing in the source says which. Unlike a method no component declares, it
// can be a real call, and the receiver is as untyped as `x = svc.get()` makes it.
func (r *Resolver) isSharedMemberCall(call *parser.CallSite, reason string) bool {
	return r.sharedMemberGuard(call, reason) && r.sharedMemberCount(call.FuncName) >= sharedMemberFiles
}

// sharedMemberCount is how many declarations of a function name the
// workspace has: its own source's, in the index, and those of the stubs of
// the frameworks its configuration names.
//
// The index alone will not do: it holds a stub only once something in the run
// reached it, so a full scan, reaching more of them, counted more than
// `explain` or the editor did. Wheels' `os.flush()` on an untyped stream was
// accepted by the scan, which had loaded six java.io stubs declaring flush,
// and reported by both of the others. So the stubs counted are read from the
// bundled set, every one of the named frameworks', whatever a run reached; a
// Java stub, or one of a framework the configuration does not name, counts
// for nothing, as `isDistinctiveMember` and `hasWorkspaceFunction` count it.
func (r *Resolver) sharedMemberCount(name string) int {
	n := r.namedStubFunctions()[strings.ToLower(name)]
	if r.Index.CountFunctions(name)+n < sharedMemberFiles {
		return 0
	}

	for _, d := range r.Index.Lookup(name) {
		if !frameworkapi.IsStubURI(string(d.URI)) {
			n++
		}
	}

	return n
}

// namedStubFunctions counts, by lowercased name, the functions the stubs of
// the configured frameworks declare. A stub whose dot-path the workspace's
// own source answers is left out: the framework is checked out, and its
// source, in the index, is what declares the name.
func (r *Resolver) namedStubFunctions() map[string]int {
	r.mu.RLock()
	counts := r.namedStubFuncs
	epoch := r.pathCacheEpoch
	r.mu.RUnlock()

	if counts != nil {
		return counts
	}

	counts = map[string]int{}

	for _, decl := range r.Stubs.Declarations() {
		if p := r.ComponentPath(decl.Dotted, ""); p != "" && !frameworkapi.IsStub(p) {
			continue
		}

		for _, name := range decl.Funcs {
			counts[name]++
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Counted before an invalidation that ran meanwhile: the answer for this
	// call, but not one to keep.
	if r.pathCacheEpoch == epoch {
		r.namedStubFuncs = counts
	}

	return counts
}

// sharedMemberGuard is isSharedMemberCall but for how many components declare
// the name.
func (r *Resolver) sharedMemberGuard(call *parser.CallSite, reason string) bool {
	if call.Variable == "" || len(call.Chain) > 0 || !strings.HasSuffix(reason, "' has no component ref") || !strings.HasPrefix(reason, "variable '") {
		return false
	}

	return r.Index != nil
}

// Describe says, in a line, what a batch report does with a call of this
// verdict, so a trace can end with the answer to "and then?".
func (v Verdict) Describe(base string) string {
	switch v {
	case Accepted:
		return "counted as resolved"
	case Builtin:
		return "set aside as a built-in function or member method; the report and the map leave it out"
	case GlobalDef:
		return "accepted because a function of that name is defined somewhere in the workspace"
	case MissingBase:
		return "left unchecked because " + base + " in its extends chain does not resolve; reported once per file, not per call"
	case Unresolved:
		return "reported as unresolved"
	}

	return ""
}

// IsBuiltinCall reports whether a call is a bare call by a built-in's name:
// no receiver and no chain, since `f().len()` is a call on what f returns.
func IsBuiltinCall(call *parser.CallSite) bool {
	return call.Variable == "" && len(call.Chain) == 0 && IsBuiltin(call.FuncName)
}

// IsBuiltin reports whether name is a built-in function or member function,
// which a report or a map leaves out.
func IsBuiltin(name string) bool {
	return docs.IsBuiltinFunction(name) || parser.IsMemberMethod(name) || IsMemberFunction(name)
}

var memberFuncSet = func() map[string]bool {
	m := make(map[string]bool)
	for _, mf := range docs.AllMemberFunctions() {
		m[strings.ToLower(mf.Name)] = true
	}

	return m
}()

// IsMemberFunction reports whether name is a documented member function.
func IsMemberFunction(name string) bool {
	return memberFuncSet[strings.ToLower(name)]
}

// assignedFromUntypedFunction reports whether the receiver nothing is known of
// was assigned the result of a call to a function of the file or its bases
// that declares no return type and whose body gives none to infer: what it
// returns is as dynamic as what `x = svc.get()` gives x when get() is untyped,
// which the same run accepts.
func (r *Resolver) assignedFromUntypedFunction(call *parser.CallSite, reason string, pr *parser.ParseResult, baseDir string) bool {
	if pr == nil || call.Variable == "" || !strings.HasSuffix(reason, "' has no component ref") || !strings.HasPrefix(reason, "variable '") {
		return false
	}

	name := lex.TrimPrefixFold(call.Variable, "local.")
	if name == "" || strings.ContainsAny(name, ".[(") {
		return false
	}

	start := 0
	if scope, ok := enclosingScope(pr, call.Line); ok {
		start = scope.Start
	}

	rhs, _, ok := r.localAssignmentAt(pr, name, start, int(call.Line)+1)
	if !ok {
		return false
	}

	receiver, calls, ok := callChain(rhs)
	if !ok || receiver != "" || len(calls) != 1 || !pr.URI.IsFile() {
		return false
	}

	fd := r.ResolveFunc(fileuri.Path(pr.URI), calls[0].name, baseDir)

	return fd != nil && declaresNoReturnType(fd) && fd.ReturnComponent == "" && fd.DocReturn == "" && len(fd.ReturnSources) == 0
}

// declaresNoReturnType reports whether fd declares no return type or `any`:
// it may return anything, and nothing here says what.
func declaresNoReturnType(fd *parser.FunctionDef) bool {
	switch strings.ToLower(strings.TrimSpace(fd.ReturnType)) {
	case "", "any":
		return true
	}

	return false
}

// isTemplateFunctionCall reports whether a bare call nothing answers is of a
// function an included template declares (`parseXML` in a backport template the
// application includes): it exists in code the application runs, in a scope the
// include graph cannot place. A component with a base reaches the same answer
// by its extends chain not holding the name, which is no more proof that the
// base's own include does not declare it.
func (r *Resolver) isTemplateFunctionCall(call *parser.CallSite, reason string) bool {
	return templateFunctionGuard(call, reason) && r.templateDeclares(call.FuncName)
}

// templateFunctionGuard is isTemplateFunctionCall but for which templates are
// included: a component outside the index's globs joins it, with what it
// includes, when something in the scan first resolves to it.
func templateFunctionGuard(call *parser.CallSite, reason string) bool {
	return call.Variable == "" && len(call.Chain) == 0 && isBareReason(reason)
}

// isBareReason reports whether reason is a bare call's that nothing answers.
func isBareReason(reason string) bool {
	return strings.Contains(reason, "no qualifier") || strings.Contains(reason, "not found in extends chain")
}
