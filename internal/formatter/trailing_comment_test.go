package formatter

import (
	"strings"
	"testing"
)

// TestACommentStaysOnTheLineItEnds covers a comment at the end of a line of
// code. It was moved to the line below, where it reads as being about the next
// statement.
func TestACommentStaysOnTheLineItEnds(t *testing.T) {
	t.Parallel()

	script := "<cfscript>\ncomponent {\n" +
		"\tproperty name=\"rate\"; // percent\n" +
		"\tfunction run() {\n" +
		"\t\tvar total=0; // pence\n" +
		"\t\tlink=\"http://x.test\"; // where\n" +
		"\t\tnext(); /* once */\n" +
		"\t\tlast() // no semicolon\n" +
		"\t\tvar o = {\n\t\t\ta: 1, // first\n\t\t\tb: 2 // second\n\t\t};\n" +
		"\t\tif(total){ // why\n\t\t\tnext();\n\t\t} // end if\n" +
		"\t\tq.each(function(r){\n\t\t\tr.go(); // now\n\t\t}); // each\n" +
		"\t\treturn total; // done\n" +
		"\t} // end run\n" +
		"\tfunction pick() {\n\t\tif(a){\n\t\t\tnext();\n\t\t} // two\n\t\telse{\n\t\t\tlast();\n\t\t}\n\t}\n" +
		"\tfunction other() {\n\t\tnext();\n\t} // end other\n" +
		"}\n</cfscript>\n"

	out := formatStable(t, script)
	allIn(t, out,
		`property name="rate"; // percent`,
		"var total = 0; // pence",
		`link = "http://x.test"; // where`,
		"next(); /* once */",
		"last(); // no semicolon",
		"a: 1, // first",
		"b: 2 // second",
		"} // end if",
		"r.go(); // now",
		"}); // each",
		"return total; // done",
		"    } // end run",
		"} // two",
		"    } // end other",
	)
	assertNotContains(t, out, "{ // why")

	tags := formatStable(t, "<cfset a = 1> <!--- one --->\n<cfif a> <!--- why --->\n\t<cfset b = 2><!--- two --->\n"+
		"<cfelse>\n\t<cfset b = 3> <!--- three --->  \n</cfif> <!--- end --->\n<cfset c = 1>\n")
	allIn(t, tags, "<cfset a = 1 /> <!--- one --->", "<cfset b = 2 /> <!--- two --->", "<cfset b = 3 /> <!--- three --->",
		"</cfif> <!--- end --->")
	assertNotContains(t, tags, "<cfif a> <!---")
}

// TestACommentOnALineOfItsOwnStaysThere: only a comment written after code is
// put after code, and not after a block that was one line when it was written.
func TestACommentOnALineOfItsOwnStaysThere(t *testing.T) {
	t.Parallel()

	out := formatStable(t, "<cfscript>\na = 1;\n// about b\nb = 2;\n/* and\n c */\nif(a){ b(); } // short\nc = 3;\n</cfscript>\n")

	for _, own := range []string{"// about b", "// short"} {
		if !strings.Contains(out, "\n    "+own+"\n") {
			t.Errorf("%q is not on a line of its own:\n%s", own, out)
		}
	}

	assertNotContains(t, out, "2; /*")
}

// TestStaticBlock covers a component's `static { … }`: its body lost its
// indentation, and with the brace on the next line, which the grammar reads as
// a variable and a block, a `;` came between the two.
func TestStaticBlock(t *testing.T) {
	t.Parallel()

	for _, head := range []string{"static {", "static{", "static\n\t{"} {
		out := formatStable(t, "<cfscript>\ncomponent {\n\t"+head+"\n\t\ta=1; // one\n\t\tpublic final B=2;\n\t}\n}\n</cfscript>\n")
		allIn(t, out, "        static {\n", "            a = 1; // one\n", "            public final B = 2;\n")
	}
}

// TestADeclarationKeepsItsAccessModifier covers `public name = "x";` in a
// component. The modifier was written as one of the names declared, and the
// file was refused.
func TestADeclarationKeepsItsAccessModifier(t *testing.T) {
	t.Parallel()

	out := formatStable(t, "<cfscript>\ncomponent {\n\tpublic name=\"x\";\n\tprivate final LIMIT=2;\n}\n</cfscript>\n")
	allIn(t, out, `public name = "x";`, "private final LIMIT = 2;")
}

// TestElvisIsFormatted covers `?:`, which was copied as typed with both of its
// sides.
func TestElvisIsFormatted(t *testing.T) {
	t.Parallel()

	out := formatStable(t, "<cfscript>\nx=a?.b(1,2)?:c( [1,2] );\ny = /* one */ z ?: 1;\n</cfscript>\n")
	allIn(t, out, "x = a?.b(1, 2) ?: c([1, 2]);", "/* one */", "z ?: 1;")

	long := strings.Repeat("a", 70)
	out = formatStable(t, "<cfscript>\nx = "+long+"?:"+long+";\n</cfscript>\n")
	allIn(t, out, "x = "+long+"\n        ?: "+long+";")
}

// TestEmptyClausesLeaveNoSpace covers a `for` with nothing in it and the `;` of
// a function with no body, each written with a stray space.
func TestEmptyClausesLeaveNoSpace(t *testing.T) {
	t.Parallel()

	out := formatStable(t, "<cfscript>\nabstract component {\n\tabstract function a();\n\tabstract function b() output=false;\n"+
		"\tfunction c(){ for(;;){ x(); } for(;i<2;){ x(); } }\n}\n</cfscript>\n")
	allIn(t, out, "abstract function a();\n", "abstract function b() output=false;\n", "for ( ;; ) {", "for ( ; i < 2; ) {")
}

// TestACommentStaysByItsArgument covers a comment at the end of the line of an
// argument or a parameter, which went on the line below as other comments did.
func TestACommentStaysByItsArgument(t *testing.T) {
	t.Parallel()

	src := "<cfscript>\nfunction f( required any a, // one\n\tb = 1 // two\n\t, c // three\n) {\n" +
		"\tgo( a, // first\n\t\tb // second\n\t);\n\tgo(\n\t\ta,\n\t\t// about b\n\t\tb );\n}\n</cfscript>\n"

	out := formatStable(t, src)
	allIn(t, out, "required any a, // one\n", "b = 1, // two\n", "c // three\n", "a, // first\n", "b // second\n", "a,\n            // about b\n            b\n")
}
