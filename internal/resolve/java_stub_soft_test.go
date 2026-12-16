package resolve

import (
	"testing"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
)

func TestJavaStubResolverIsSoftWhenMissing(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"javastubs/com/example/CustomLib.cfc": `component {
	string function ok() {}
}`,
		"Service.cfc": `<cfcomponent>
	<cffunction name="run">
		<cfset var okVal = CreateObject("java", "com.example.CustomLib").ok() />
		<cfset var bad = CreateObject("java", "com.example.CustomLib").notAMethod() />
		<cfset var formatted = CreateObject("java", "java.time.format.DateTimeFormatter").ofPattern("yyyy").format(CreateObject("java", "java.time.Instant").ofEpochMilli(100)) />
		<cfset var signIn = CreateObject("java", "java.time.Instant").parse("2026-01-01T00:00:00Z").atOffset(CreateObject("java", "java.time.ZoneOffset").UTC) />
		<cfset var schema = CreateObject("java", "javax.xml.validation.SchemaFactory").newInstance("http://www.w3.org/2001/XMLSchema").newSchema("x") />
	</cffunction>
</cfcomponent>`,
	})

	r := &Resolver{
		Resolvers: []parser.Resolver{
			{
				Matcher: parser.JavaClass(),
				Match:   `createObject\s*\(\s*['"]java['"]\s*,\s*['"](.+?)['"]\s*\)`,
				Resolve: "javastubs.$1",
				Prefix:  "createObject",
			},
		},
	}

	got := reasonsWithOptions(t, r, dir, "Service.cfc", func(_ string, o *parser.ParseOptions) {
		o.Resolvers = r.Resolvers
	})

	expectReasons(t, got, map[string]string{
		"ok":                    "",
		"notAMethod":            "method 'notAMethod' not found in javastubs.com.example.CustomLib",
		"ofPattern":             "",
		"ofPattern.format":      "",
		"ofEpochMilli":          "",
		"parse":                 "",
		"parse.atOffset":        "",
		"newInstance":           "",
		"newInstance.newSchema": "",
	})
}

func TestIntermediateParentReassigningFieldAsAnyShadowsGrandparent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Persist.cfc": `component {
	function load() {}
}`,
		"BaseService.cfc": `<cfcomponent>
	<cffunction name="init">
		<cfset VARIABLES.persist = CreateObject("component", "Persist") />
		<cfreturn this />
	</cffunction>
	<cffunction name="setPersist">
		<cfargument name="persist" type="any" required="true" />
		<cfset VARIABLES.persist = ARGUMENTS.persist />
	</cffunction>
	<cffunction name="checkBase">
		<cfset VARIABLES.persist.load() />
		<cfset VARIABLES.persist.missingOnBase() />
	</cffunction>
</cfcomponent>`,
		"ServiceUnderTest.cfc": `<cfcomponent extends="BaseService">
	<cffunction name="initForTest">
		<cfargument name="persist" type="any" required="false" />
		<cfif StructKeyExists(ARGUMENTS, "persist")>
			<cfset VARIABLES.persist = ARGUMENTS.persist />
		</cfif>
		<cfreturn this />
	</cffunction>
</cfcomponent>`,
		"VatServiceUnderTest.cfc": `<cfcomponent extends="ServiceUnderTest">
	<cffunction name="scriptLedger">
		<cfset VARIABLES.persist.scriptDocumentTotals() />
	</cffunction>
</cfcomponent>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "VatServiceUnderTest.cfc"), map[string]string{
		"VARIABLES.persist.scriptDocumentTotals": "",
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "BaseService.cfc"), map[string]string{
		"VARIABLES.persist.load":          "",
		"VARIABLES.persist.missingOnBase": "method 'missingOnBase' not found in Persist",
	})
}

func TestBundledJavaStubsResolveAndFallback(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"javastubs/com/example/Custom.cfc": `component {
	string function hello() {}
}`,
		"Service.cfc": `component {
	function run() {
		var stamper = createObject("java", "com.lowagie.text.pdf.PdfStamper");
		var writer = stamper.getWriter();
		var hash = stamper.hashCode();
		var custom = createObject("java", "com.example.Custom");
		custom.hello();
		var list = createObject("java", "java.util.ArrayList");
		list.add("x");
	}
}`,
	})

	// 1. Default bundled resolver (no javaStubsPath configured) resolves
	// com.lowagie.text.pdf.PdfStamper directly and allows undeclared JVM methods.
	rDefault := &Resolver{
		Resolvers: []parser.Resolver{BundledJavaStubResolver()},
	}

	gotDefault := reasonsWithOptions(t, rDefault, dir, "Service.cfc", func(_ string, o *parser.ParseOptions) {
		o.Resolvers = rDefault.Resolvers
	})
	if p := rDefault.ComponentPath("com.lowagie.text.pdf.PdfStamper", dir); !frameworkapi.IsJavaStub(p) {
		t.Fatalf("expected bundled Java stub for PdfStamper, got %q", p)
	}

	expectReasons(t, gotDefault, map[string]string{
		"stamper.getWriter": "",
		"stamper.hashCode":  "",
		"list.add":          "",
	})

	// 2. Project with javaStubsPath resolves local stubs first and falls back
	// to bundled Java stubs when the prefix-stripped class is bundled.
	rPrefixed := &Resolver{
		Resolvers: []parser.Resolver{
			{
				Matcher: parser.JavaClass(),
				Resolve: "javastubs.$1",
				Prefix:  "createObject",
			},
			BundledJavaStubResolver(),
		},
	}

	gotPrefixed := reasonsWithOptions(t, rPrefixed, dir, "Service.cfc", func(_ string, o *parser.ParseOptions) {
		o.Resolvers = rPrefixed.Resolvers
	})
	if p := rPrefixed.ComponentPath("javastubs.java.util.ArrayList", dir); !frameworkapi.IsJavaStub(p) {
		t.Fatalf("expected javaStubsPath fallback to bundled ArrayList stub, got %q", p)
	}

	expectReasons(t, gotPrefixed, map[string]string{
		"stamper.getWriter": "",
		"stamper.hashCode":  "",
		"custom.hello":      "",
		"list.add":          "",
	})
}

func TestJavaFactoryAndOverloadReturns(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Service.cfc": `component {
 function run() {
 local.sys=createObject("java","java.lang.System");
 local.env=local.sys.getenv();
 local.env.keySet();
 local.sys.getenv().get("x");
 }
 }`})

	r := &Resolver{Resolvers: []parser.Resolver{BundledJavaStubResolver(), {Prefix: "getInstance", Match: `getInstance\("([^"]+)"\)`, Resolve: "$1"}}}

	got := reasonsWithOptions(t, r, dir, "Service.cfc", func(_ string, o *parser.ParseOptions) { o.Resolvers = r.Resolvers; o.FuncLookup = r.FuncLookup(dir) })
	for name, reason := range got {
		if reason != "" {
			t.Errorf("%s: %s", name, reason)
		}
	}

	lookup := r.FuncLookup(dir)
	for _, tc := range []struct{ comp, expr, want string }{
		{"java.lang.System", "getenv()", "java.util.Map"},
		{"java.lang.System", `getenv("x")`, "$builtin.native.string"},
		{"javax.crypto.Mac", `getInstance("HmacSHA256")`, "javax.crypto.Mac"},
		{"java.lang.Thread", "getThreadGroup()", "java.lang.ThreadGroup"},
	} {
		if got := lookup(tc.comp, parser.CallHop(tc.expr)); got != tc.want {
			t.Errorf("%s => %q want %q", tc.expr, got, tc.want)
		}
	}
}
