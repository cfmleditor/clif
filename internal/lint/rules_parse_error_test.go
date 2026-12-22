package lint

import (
	"strings"
	"testing"
)

func TestParseErrorIgnoresHTML(t *testing.T) {
	clean := map[string]string{
		"JavaScript with no script tag": "<cfoutput>\nfor(var i=0;i<list.length;i++){ if(a['b']=='c' && i<n.x){ y='##'; } }\nvar v='#url.v#';\n</cfoutput>\n",
		"a tag named by an expression":  "<cfoutput>\n<#tagName()# class=\"x\"><cfif a>b</cfif></#tagName()#>\n<#ctx#/index.cfm/[id]?</cfoutput>\n",
		"a quote closed in a cfif":      "<nav class=\"a<cfif b neq \"\"> #c#\"</cfif>>\n",
		"an HTML typo":                  "<table><tr><td colspan=\"7\" cl<ass=\"x\"><cfoutput>#a#</cfoutput></td></tr></table>\n",
		"a # outside output":            "<p style=\"display:none;\"\"><a href=\"#top\">x</a><b cl<ass=\"y\">\n<cfoutput>#a#</cfoutput>\n",
	}

	for name, src := range clean {
		if got := runNativeRule(t, "a.cfm", "PARSE_ERROR", src); len(got) != 0 {
			t.Errorf("%s: %v, want none", name, got)
		}

		// Each fails the grammar, or it shows nothing about blanking.
		fc := &FileContext{Path: "a.cfm", Content: []byte(src)}
		if len(parseErrorOffsets(fc.Tree(), fc.Content)) == 0 {
			t.Errorf("%s: the grammar parses it as it is", name)
		}

		blanked := blankHTML(fc)
		if len(blanked) != len(src) || strings.Count(blanked, "\n") != strings.Count(src, "\n") {
			t.Errorf("%s: blanking moved the text", name)
		}

		fc.Close()
	}

	// A CFML mistake is reported still, at its own line, beside HTML that
	// fails too.
	html := "<p cl<ass=\"x\">\n"

	for name, src := range map[string]string{
		"cfset":          `<cfset x = >`,
		"cfif":           "<cfif (a eq 1>x</cfif>",
		"cfif unclosed":  "<cfif a>x",
		"cfif unopened":  "<cfoutput>x</cfif></cfoutput>",
		"cfscript":       "<cfscript>a = 1;",
		"an expression":  "<cfoutput>#a(b#</cfoutput>",
		"in a script":    "<script>var a = 1; <cfset x = ></script>",
		"in an HTML tag": "<div class=\"<cfif (a>b</cfif>\"></div>",
	} {
		if got := runNativeRuleIssues(t, "a.cfm", "PARSE_ERROR", html+src+"\n"); len(got) == 0 || got[0].Locations[0].Line != 2 {
			t.Errorf("%s: %v, want an error on line 2", name, got)
		}
	}
}
