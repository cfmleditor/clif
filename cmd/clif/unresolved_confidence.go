package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/cfmleditor/clif/internal/unresolved"
)

func (fl unresolvedFlags) confidenceCompatible() bool {
	return !fl.write && !fl.knownIssues && !fl.globalDefs && !fl.speculative && !fl.speculativeNative && !fl.speculativeRanked && !fl.speculativeMethods && !fl.assumeOpenWorld
}

// Split only at presentation time. Strict counts and known-issue exports
// must never depend on a provisional target.
func writeConfidence(out, summary io.Writer, rep *unresolved.Report, jsonOutput bool) error {
	audit := struct {
		Calls          []unresolved.Call `json:"calls"`
		InferredCalls  []unresolved.Call `json:"inferredCalls"`
		Resolved       int               `json:"resolved"`
		Inferred       int               `json:"inferred"`
		Unresolved     int               `json:"unresolved"`
		StrictFindings int               `json:"strictFindings"`
		Indexed        int               `json:"indexed"`
		Scanned        int               `json:"scanned"`
		Suppressed     int               `json:"suppressed"`
		Rules          map[string]int    `json:"rules,omitempty"`
	}{Calls: []unresolved.Call{}, InferredCalls: []unresolved.Call{}, Resolved: rep.Resolved, StrictFindings: len(rep.Calls), Indexed: rep.Indexed, Scanned: rep.Scanned, Suppressed: rep.Suppressed, Rules: rep.Rules}
	for i := range rep.Calls {
		c := &rep.Calls[i]
		if c.Inference == nil {
			audit.Calls = append(audit.Calls, *c)
		} else {
			audit.InferredCalls = append(audit.InferredCalls, *c)
		}
	}

	audit.Inferred = len(audit.InferredCalls)

	audit.Unresolved = len(audit.Calls)
	if _, err := fmt.Fprintf(summary, "%d resolved, %d inferred, %d unresolved (%d strict findings)\n", rep.Resolved, audit.Inferred, audit.Unresolved, audit.StrictFindings); err != nil {
		return err
	}

	if jsonOutput {
		return writeJSON(out, audit)
	}

	for i := range audit.Calls {
		c := &audit.Calls[i]
		if _, err := fmt.Fprintf(out, "[unresolved] %s:%d: %s (%s)\n", c.File, c.Line+1, c.CallText(), c.Reason); err != nil {
			return err
		}
	}

	for i := range audit.InferredCalls {
		c := &audit.InferredCalls[i]
		if _, err := fmt.Fprintf(out, "[inferred] %s:%d: %s -> %s (%s, ownership unproven) %s [%s]\n", c.File, c.Line+1, c.CallText(), c.Inference.Target, c.Inference.Policy, strings.Join(c.Inference.Evidence, ", "), c.Reason); err != nil {
			return err
		}
	}

	return nil
}
