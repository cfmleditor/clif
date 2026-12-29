package server

import (
	"slices"
	"strings"
	"testing"
)

// Every place that holds an expression offers what one can be made of.
func TestCompletionWhereAnExpressionStands(t *testing.T) {
	const svc = "component { function ping( required aa ) {} }"

	for src, want := range map[string]string{
		"<cfreturn v|>":                                 "vv",
		"<cfreturn svc.ping( v| )>":                     "aa=",
		"<cfreturn not p|>":                             "pp",
		"<cfreturn svc.|>":                              "ping",
		`<cfloop condition="v|"></cfloop>`:              "vv",
		`<cfloop condition="1 lt p|">`:                  "pp",
		`<cfloop condition="svc.|">`:                    "ping",
		`<cfloop condition="svc.ping( | )">`:            "aa=",
		`<cfwhile condition="svc.ping( | )">`:           "aa=",
		"<cfscript>x = { ...svc.p| };</cfscript>":       "ping",
		"<cfscript>x = { a: 1, ...svc.p| };</cfscript>": "ping",
	} {
		page := "<cfcomponent><cffunction name=\"f\">\n<cfargument name=\"pp\">\n<cfset var svc = new Svc()><cfset var vv = 1>\n" + src + "\n</cffunction></cfcomponent>"
		at := strings.Index(page, "|")
		page = strings.Replace(page, "|", "", 1)

		s, doc, _ := calledWorkspace(t, [][2]string{{"Page.cfc", page}, {"Svc.cfc", svc}})
		waitForOpenCacheBuild(t, s, doc)

		labels := labelsAt(t, s, string(doc), 3, at-strings.LastIndex(page[:at], "\n")-1)
		if !slices.Contains(labels, want) || slices.Contains(labels, "expr") {
			t.Errorf("%s: %d offered, without %s: %q", src, len(labels), want, labels[:min(5, len(labels))])
		}
	}
}

func labelsAt(t *testing.T, s *Server, doc string, line, char int) []string {
	t.Helper()

	list := completionList(t, s, makeCall(t, "textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": doc}, "position": map[string]any{"line": line, "character": char},
	}))

	labels := make([]string, len(list.Items))
	for i := range list.Items {
		labels[i] = list.Items[i].Label
	}

	return labels
}
