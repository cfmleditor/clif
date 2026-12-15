package resolve

import (
	"testing"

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
