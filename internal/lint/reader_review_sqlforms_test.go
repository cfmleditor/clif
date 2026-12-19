package lint

import (
	"slices"
	"strings"
	"testing"
)

// A '<' in SQL must not be read as a tag that holds the CF tags after it.
func TestReviewFix_LessThanBeforeACFTagInSQL(t *testing.T) {
	src := "<cfquery name=\"q\">\nselect * from t where a <b <cfif x> and c = #url.c# </cfif> and d > 1\n</cfquery>"

	if got := cfqueryParamExprsIn(t, "a.cfm", src); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "url.c") }) {
		t.Errorf("reported %q, want url.c", got)
	}
}

// Only a CF tag is a tag in SQL: "<b" is a comparison, and no CF tag need
// follow it for the values after it to be checked.
func TestReviewFix_LessThanInSQLWithNoCFTag(t *testing.T) {
	src := "<cfquery name=\"q\">\nselect * from t where a <b and c = #url.c# and d > 1\n</cfquery>"

	if got := cfqueryParamExprsIn(t, "a.cfm", src); !slices.Equal(got, []string{"url.c"}) {
		t.Errorf("reported %q, want url.c", got)
	}
}

// A comment inside a CF tag in SQL does not end the tag.
func TestReviewFix_CommentInsideACFTagInSQL(t *testing.T) {
	src := "<cfquery name=\"q\">\nselect * from t\n<cfif a\n<!--- why --->\nand b EQ \"#x#\">\nwhere 1 = 1\n</cfif>\n</cfquery>"

	if got := cfqueryParamExprsIn(t, "a.cfm", src); len(got) != 0 {
		t.Errorf("reported %q, which the cfif condition holds", got)
	}
}

// A stray quote in one form control does not hide the form's other fields.
func TestReviewFix_StrayQuoteInAFormControl(t *testing.T) {
	body := "<input name=\"phone\" class=\"x\"\">\n<input name=\"fax\">"

	if got := formFields(body, nil); !slices.Contains(got, "phone") || !slices.Contains(got, "fax") {
		t.Errorf("fields = %q, want phone and fax", got)
	}
}

// A form control's name opens and closes with the same quote.
func TestReviewFix_MismatchedQuotesInAFormName(t *testing.T) {
	if got := findFormAttr(` name="foo'`, "name"); got != "" {
		t.Errorf("name = %q, want none", got)
	}
}
