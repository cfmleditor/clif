package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/uri"
)

// TargetKind classifies how a call site's callee was identified. It is the
// difference between an edge the call graph can trust and one it has to draw
// dashed: only TargetSameFile, TargetExtends, TargetInclude and
// TargetComponent name a real definition.
type TargetKind string

// The kinds a resolved call can land on.
const (
	// TargetNone means the call did not resolve at all. The accompanying reason
	// string from CanResolveCall says why.
	TargetNone TargetKind = ""

	// TargetSameFile is a bare or `this.` call to a function the calling file
	// declares itself.
	TargetSameFile TargetKind = "samefile"

	// TargetExtends is a call satisfied by walking the extends chain.
	TargetExtends TargetKind = "extends"

	// TargetInclude is a bare call to a function declared by a file the
	// calling file shares a variables scope with through cfinclude: its
	// includer, something that includes, or a component one of those extends.
	TargetInclude TargetKind = "include"

	// TargetComponent is a qualified call into a component whose file and
	// definition were both found.
	TargetComponent TargetKind = "component"

	// TargetDynamic is a call accepted without a definition: a `$any` receiver, a
	// noFollow resolver, an onMissingMethod dispatcher, or a function-reference
	// value held in a variable, argument or VARIABLES-scoped property. Component
	// may name where the call goes; URI never does.
	TargetDynamic TargetKind = "dynamic"

	// TargetBuiltin is a method on a built-in function's return value.
	TargetBuiltin TargetKind = "builtin"

	// TargetMember is a known member or Java-interop method, accepted without
	// being found in the component.
	TargetMember TargetKind = "member"
)

// Definite reports whether the target names an actual function definition, and so
// whether URI/FuncName/Line are populated. The dynamic kinds resolve a call
// without ever finding one.
func (k TargetKind) Definite() bool {
	switch k {
	case TargetSameFile, TargetExtends, TargetInclude, TargetComponent:
		return true
	case TargetNone, TargetDynamic, TargetBuiltin, TargetMember:
		return false
	default:
		return false
	}
}

// CallTarget is where a call site resolved to.
type CallTarget struct {
	Kind      TargetKind
	Component string // dot-path of the receiving component, when one was involved
	URI       uri.URI
	FuncName  string
	Line      uint32
}

// AnyMethod is the name of the call ReceiverOf is asked about where no method
// is written yet. Nothing declares it; an argument's declared type, which
// otherwise answers only for the methods it has, answers for it.
const AnyMethod = "clifCompletionProbe"

// Receiver is what a call's method is looked for on: components, by their
// files, more than one when it is either of several, or a built-in value
// (`$builtin.native.array`). Neither when that is not known.
type Receiver struct {
	Files []string
	Value string
}

// Known reports whether anything is known of the receiver.
func (r Receiver) Known() bool { return len(r.Files) > 0 || r.Value != "" }

// ReceiverOf is what a call's method is looked for on, whatever the method:
// what the receiver of a call still being written holds, by the resolution the
// call will get.
func (r *Resolver) ReceiverOf(call *parser.CallSite, pr *parser.ParseResult, baseDir string) Receiver {
	tr := &callTrace{}
	r = r.forCaller(baseDir)
	r.canResolveCall(call, pr, baseDir, tr)

	comps := tr.receiver
	if comps == "" {
		comps = tr.target.Component
	}

	// The report leaves a literal's method unchecked.
	if comps == "$any" && call.Variable == "" && len(call.Chain) == 0 && call.HasSpan && pr != nil {
		if value := literalBeforeDot(r.owner().fileTokens(pr), int(call.StartByte)); value != "" {
			return Receiver{Value: value}
		}
	}

	if strings.HasPrefix(comps, "$builtin.") && !strings.Contains(comps, "|") {
		return Receiver{Value: comps}
	}

	if strings.HasPrefix(comps, "$") && !strings.HasPrefix(comps, parser.MockPrefix) {
		return Receiver{}
	}

	var files []string

	for comp := range strings.SplitSeq(comps, "|") {
		comp = strings.TrimPrefix(comp, parser.MockPrefix)
		if comp == "" {
			continue
		}

		if file := r.ComponentPath(comp, baseDir); file != "" && !slices.Contains(files, file) {
			files = append(files, file)
		}
	}

	// A component that is not there: a componentResolver may name another
	// for the variable, as for a call on it (checkMethodOn).
	if len(files) == 0 && comps != "" && call.Variable != "" && len(call.Chain) == 0 {
		if comp, _ := parser.ResolveFromCallFull(call.Variable, r.Resolvers); comp != "" {
			if file := r.ComponentPath(comp, baseDir); file != "" {
				files = append(files, file)
			}
		}
	}

	return Receiver{Files: files}
}

// literalBeforeDot is the value of the string or array literal that the method
// whose name starts at byte methodStart is called on, `[ 1, 2 ].map( f )`, or
// "" when it is on something else, `rows[ 1 ].map( f )` too.
func literalBeforeDot(tokens []parser.Token, methodStart int) string {
	name, ok := slices.BinarySearchFunc(tokens, methodStart, func(t parser.Token, at int) int { return t.Offset - at })
	if !ok || name < 2 || tokens[name-1].Kind != parser.TokDot {
		return ""
	}

	switch end := name - 2; tokens[end].Kind {
	case parser.TokString:
		return nativetype.Type("string")
	case parser.TokRBracket:
		open := matchingOpenBackward(tokens, end, parser.TokLBracket, parser.TokRBracket)
		if open < 0 || open > 0 && isPostfixContinuation(tokens[open-1].Kind) && !beforeValue(tokens[open-1].Value) {
			return ""
		}

		return nativetype.Type("array")
	default:
		return ""
	}
}

// beforeValue reports whether word is one a value follows, so that a `[` after
// it opens an array: `return [ 1, 2 ].len()`.
func beforeValue(word string) bool {
	return lex.ContainsFold([]string{"return", "in", "and", "or", "not", "eq", "neq", "is", "contains"}, word)
}

// ResolveCallTarget runs exactly the resolution CanResolveCall runs and also
// reports where the call landed. The reason string is CanResolveCall's, unchanged:
// empty when the call resolved.
//
// This exists so a caller building a call graph does not have to re-derive the
// callee that CanResolveCall already found and discarded. It is not on the lint
// hot path — it allocates a recorder per call — so CanResolveCall still passes nil
// and pays nothing.
func (r *Resolver) ResolveCallTarget(call *parser.CallSite, pr *parser.ParseResult, baseDir string) (CallTarget, string) {
	tr := &callTrace{}
	reason := r.forCaller(baseDir).canResolveCall(call, pr, baseDir, tr)

	return tr.target, reason
}
