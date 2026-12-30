package resolve

import (
	"fmt"
	"io"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// CallsOnLine returns the call sites on a 0-based line, in the order
// [parser.ParseResult.AllCalls] gives them. A non-empty filter keeps only the
// calls whose function name or receiver contains it, ignoring case.
//
// The `explain` CLI and clif.explainCall both select through here, so the
// same file, line and filter pick the same calls in both.
//
// named is the calls by name the parse records no call for (refs.NamedCalls).
func CallsOnLine(pr *parser.ParseResult, line int, filter string, named ...parser.CallSite) []parser.CallSite {
	filter = strings.ToLower(filter)

	var out []parser.CallSite

	calls := pr.AllCalls()

	for i := range len(calls) + len(named) {
		var call *parser.CallSite

		if i < len(calls) {
			call = &calls[i]
		} else {
			call = &named[i-len(calls)]
		}

		if int(call.Line) != line {
			continue
		}

		if filter != "" && !strings.Contains(strings.ToLower(call.FuncName), filter) &&
			!strings.Contains(strings.ToLower(call.Variable), filter) {
			continue
		}

		out = append(out, *call)
	}

	return out
}

// CallText renders a call site as the explain report heads it: the receiver,
// any chained hops, then the method.
func CallText(call *parser.CallSite) string {
	if len(call.Chain) > 0 {
		hops := make([]string, len(call.Chain))
		for i, hop := range call.Chain {
			hops[i] = parser.CallHopName(hop)
		}

		return call.Variable + "." + strings.Join(hops, "().") + "()." + call.FuncName
	}

	if call.Variable != "" {
		return call.Variable + "." + call.FuncName
	}

	return call.FuncName
}

// WriteExplanation writes the explain report for calls, which sit on the
// 0-based line of file: per call, a heading, each step [Resolver.ExplainCall]
// recorded, and the verdict. Calls are separated by a blank line.
//
// This is the report text itself, shared by the `explain` CLI and
// clif.explainCall, so the two cannot drift apart.
func (r *Resolver) WriteExplanation(w io.Writer, file string, line int, calls []parser.CallSite, pr *parser.ParseResult, baseDir string) {
	for i := range calls {
		call := &calls[i]

		if i > 0 {
			_, _ = fmt.Fprintln(w)
		}

		_, _ = fmt.Fprintf(w, "%s:%d: %s\n", file, line+1, CallText(call))

		reason, steps := r.ExplainCall(call, pr, baseDir)
		for _, s := range steps {
			_, _ = fmt.Fprintf(w, "  - %s\n", s)
		}

		if reason == "" {
			_, _ = fmt.Fprintf(w, "  => resolved\n")
		} else {
			_, _ = fmt.Fprintf(w, "  => unresolved: %s\n", reason)

			if owner := NewLocalHints(pr).Owner(call); owner != "" && strings.HasPrefix(reason, "variable '") {
				_, _ = fmt.Fprintf(w, "     note: it is a local variable of %s(), not visible here\n", owner)
			}
		}

		// What the report does with the call: the same classification
		// unresolved and the code map make, from the reason just printed.
		verdict, base, rule := r.ClassifyReasonRule(call, reason, ClassifyOptions{}, pr, baseDir)

		line := verdict.Describe(base)
		if rule != "" && rule != "builtin" && rule != "globalDefinition" && rule != "missingBase" {
			line += " (rule: " + rule + ")"
		}

		_, _ = fmt.Fprintf(w, "  report: %s\n", line)
	}
}
