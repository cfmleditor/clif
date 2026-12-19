package lint

import (
	"slices"
	"strings"
	"testing"
)

// A control's name is its attribute's, whatever else the tag holds.
func TestFollowup_FormFieldNames(t *testing.T) {
	for body, want := range map[string][]string{
		`<input type="checkbox" <cfif on>checked</cfif> name="opt">`: {"opt"},
		`<input value="<b>" name="x">`:                               {"x"},
		`<input data-name="userKey" name="user_id">`:                 {"user_id"},
		`<input onclick="this.form.name='search'" name="q">`:         {"q"},
		// A stray quote hides no later control, even when a later quote would
		// pair with it.
		"<input name=\"a\" class=\"x\"\">\n<input name=\"b\">\n<input name=\"c\" value=\"\">": {"a", "b", "c"},
		// Here the shifted quotes do close, inside the last title.
		"<input name=\"a\" class=\"x\"\">\n<input name=\"b\">\n<p title=\"a>b\">":        {"a", "b"},
		"<input name=\"a\" class=\"x\"\">\n<ui:text fieldname=\"b\">\n<p title=\"a>b\">": {"a", "b"},
	} {
		if got := formFields(body, nil); !slices.Equal(got, want) {
			t.Errorf("formFields(%q) = %q, want %q", body, got, want)
		}
	}
}

// A CF tag in a query is not SQL, whichever tag it is.
func TestFollowup_AnyCFTagInAQueryIsSkipped(t *testing.T) {
	src := "<cfimport prefix=\"my\" taglib=\"/x\">\n<cfquery name=\"q\">\nselect 1 from t where " +
		"<cfinvoke component=\"#app.sql#\" method=\"f\"><cfinvokeargument name=\"id\" value=\"#arguments.id#\"></cfinvoke>\n" +
		"<my:filter value=\"#arguments.f#\">\n</cfquery>"

	if got := cfqueryParamExprsIn(t, "a.cfm", src); len(got) != 0 {
		t.Errorf("reported %q, all of them tag attributes", got)
	}
}

// A comment runs to its own close, past a "</script>" it holds.
func TestFollowup_CommentOverAScriptEnd(t *testing.T) {
	src := "<script>\n<!--- </script>\n<cfset request.a = form.a>\n--->\n</script>"

	fc := &FileContext{Path: "a.cfm", Content: []byte(src)}
	if got := fc.BlankedText(); strings.Contains(got, "cfset") {
		t.Errorf("BlankedText = %q", got)
	}
}

// Only a tag the server runs is skipped: a column named cf-something is SQL,
// and so is XML in a string, whatever its prefix.
func TestFollowup_WhatIsNotATagInAQuery(t *testing.T) {
	for name, src := range map[string]string{
		"a cf column":         "<cfquery name=\"q\">\nselect * from s where a <cfid and b = #url.b# and c > 0\n</cfquery>",
		"XML, no cfimport":    "<cfquery name=\"q\">\ninsert into t values ('<ns:item ref=\"#url.b#\"/>')\n</cfquery>",
		"XML in queryExecute": "<cfimport prefix=\"ns\" taglib=\"/x\">\n<cfscript>queryExecute(\"insert into t values ('<ns:item ref=#url.b#/>')\");</cfscript>",
	} {
		got := cfqueryParamExprsIn(t, "a.cfm", src)
		if name == "XML in queryExecute" {
			if found := runNativeRule(t, "a.cfm", "QUERYPARAM_REQ", src); len(found) != 1 {
				t.Errorf("%s: %d findings, want 1", name, len(found))
			}

			continue
		}

		if !slices.Equal(got, []string{"url.b"}) {
			t.Errorf("%s: reported %q, want url.b", name, got)
		}
	}
}
