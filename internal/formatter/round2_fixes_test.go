package formatter

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/language"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestCFScriptBodyPreservedWhenParseScriptNilOrReturnsNil(t *testing.T) {
	t.Parallel()

	src := "<cfscript>\n\tx = 1;\n</cfscript>\n"

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}

	t.Cleanup(tree.Close)

	for name, parseFn := range map[string]ParseFunc{
		"nil ParseScript":         nil,
		"ParseScript returns nil": func([]byte) *sitter.Tree { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := DefaultOptions()
			opts.ParseScript = parseFn

			out, err := Format([]byte(src), tree, &opts)
			if err != nil {
				t.Fatalf("Format failed: %v", err)
			}

			if !strings.Contains(string(out), "x = 1;") {
				t.Fatalf("expected cfscript body to be preserved, got:\n%s", out)
			}
		})
	}
}

func TestCFQueryBodyPreservedWhenParseQueryReturnsNil(t *testing.T) {
	t.Parallel()

	src := "<cfquery name=\"q\">\n\tSELECT 1 FROM dual\n</cfquery>\n"

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}
	defer tree.Close()

	opts := DefaultOptions()
	opts.QueryFormat = true
	opts.ParseQuery = func([]byte) *sitter.Tree { return nil }

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	if !strings.Contains(string(out), "SELECT 1 FROM dual") {
		t.Fatalf("expected cfquery body to be preserved, got:\n%s", out)
	}
}

func TestNormalizeCondDoesNotBreakInsideStringAndHasNoTrailingSpace(t *testing.T) {
	t.Parallel()

	src := `<cfif veryLongConditionNameOne eq "this string has and or inside it and should not break" and veryLongConditionNameTwo eq "value">` + "\n\t<cfset x = 1>\n</cfif>\n"

	opts := DefaultOptions()
	opts.LineWidth = 60
	opts.ParseScript = func(b []byte) *sitter.Tree { return language.Parse(language.CFScript, b, nil) }

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}
	defer tree.Close()

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	s := string(out)
	if !strings.Contains(s, `"this string has and or inside it and should not break"`) {
		t.Fatalf("string literal was broken by normalizeCond:\n%s", s)
	}

	for line := range strings.SplitSeq(s, "\n") {
		if strings.HasSuffix(line, " ") || strings.HasSuffix(line, "\t") {
			t.Fatalf("found trailing whitespace on line %q in:\n%s", line, s)
		}
	}
}

func TestScopeCaseDoesNotRewritePropertyAccessOrColonStructKey(t *testing.T) {
	t.Parallel()

	src := "component {\n\tfunction run() {\n\t\tvar s = { session: 1, form: 2 };\n\t\treturn obj.session & session.id;\n\t}\n}\n"

	opts := DefaultOptions()
	opts.ScopeCase = "upper"
	opts.WhitespaceOnly = false
	opts.ParseScript = func(b []byte) *sitter.Tree { return language.Parse(language.CFScript, b, nil) }

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}
	defer tree.Close()

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	s := string(out)
	if !strings.Contains(s, "session: 1") || !strings.Contains(s, "form: 2") {
		t.Fatalf("ScopeCase rewrote colon struct keys:\n%s", s)
	}

	if !strings.Contains(s, "obj.session") {
		t.Fatalf("ScopeCase rewrote property access:\n%s", s)
	}

	if !strings.Contains(s, "SESSION.id") {
		t.Fatalf("expected standalone scope identifier to be uppercased:\n%s", s)
	}
}

func TestTagBodiesOfSkipsSelfClosingScriptTag(t *testing.T) {
	t.Parallel()

	src := []byte(`<script src="app.js" />` + "\n<div>hello // not a comment</div>\n")

	spans := tagBodiesOf(src, "cfscript", "script")
	if len(spans) != 0 {
		t.Fatalf("expected no script body spans for self-closing <script />, got %+v", spans)
	}
}

func TestExprArgsBlockCommentDoesNotInsertComma(t *testing.T) {
	t.Parallel()

	src := "component {\n\tfunction run() {\n\t\tfoo(/* note */ a, b);\n\t}\n}\n"

	opts := DefaultOptions()
	opts.ParseScript = func(b []byte) *sitter.Tree { return language.Parse(language.CFScript, b, nil) }

	tree := language.Parse(language.CFML, []byte(src), nil)
	if tree == nil {
		t.Fatal("failed to parse cfml")
	}
	defer tree.Close()

	out, err := Format([]byte(src), tree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	if strings.Contains(string(out), "/* note */,") {
		t.Fatalf("inserted bogus comma after block comment:\n%s", out)
	}
}

// scopeCase recased every identifier spelled like a scope, the names of
// arguments, functions and components among them.
func TestScopeCaseLeavesNamesAlone(t *testing.T) {
	t.Parallel()

	opts := testOpts()
	opts.ScopeCase = "upper"
	opts.LineWidth = 30

	src := "<cfscript>\nfoo( url = url.a, session : session.b );\nurl();\nx = new session.models.checkout.pages.Cart( url = 1 );\n" +
		"r( function( url, form = 1 ){} );\nr( ( session = 1 ) => session );\nr( url => 1 );\nvariables.url = url;\n</cfscript>\n"

	got, err := Format([]byte(src), parse(t, src), &opts)
	if err != nil {
		t.Fatal(err)
	}

	joined := strings.Join(strings.Fields(string(got)), "")
	for _, want := range []string{
		"foo(url=URL.a,session:SESSION.b)", ";url();", "newsession.models.checkout.pages.Cart(url=1)",
		"(function(url,form=1)", "(session=1)=>SESSION", "(url=>1)", "VARIABLES.url=URL;",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}

	assertContains(t, string(got), "new session.models.checkout.pages.Cart(")
}

func TestAttributesOnTheirOwnLinesEndWithoutASpace(t *testing.T) {
	t.Parallel()

	src := "<cfparam name=\"a\" default=\"b\" type=\"string\" min=\"1\" max=\"3\">\n"

	got := format(t, src)
	assertContains(t, got, "\n    default=\"b\"\n")
	assertNotContains(t, got, " \n")
}

// A chain broken inside a condition was folded back with a space before the
// dot: `a .b()`.
func TestAConditionsChainFoldsWithoutASpace(t *testing.T) {
	t.Parallel()

	opts := testOpts()
	opts.LineWidth = 30

	src := "<cfif len( arguments.categoryBean.somewhat.getIsNew() ) or .5 gt x>\n\t<cfset a = 1>\n</cfif>\n" +
		"<cfscript>\nif( !arguments.categoryBean.somewhat.getIsNew( a ).orSomething() ){ a = 1; }\n</cfscript>\n"

	got, err := Format([]byte(src), parse(t, src), &opts)
	if err != nil {
		t.Fatal(err)
	}

	assertContains(t, string(got), "arguments.categoryBean.somewhat.getIsNew()")
	assertNotContains(t, string(got), " .get")
	assertNotContains(t, string(got), " .or")
}
