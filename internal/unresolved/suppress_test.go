package unresolved

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// scanSuppressed scans one caller file beside a Service.cfc that declares
// run() only, and returns the names of the calls left unresolved.
func scanSuppressed(t *testing.T, name, source string, noSuppress bool) (names []string, suppressed int) {
	t.Helper()

	dir := t.TempDir()
	service := filepath.Join(dir, "Service.cfc")
	caller := filepath.Join(dir, name)

	if err := os.WriteFile(service, []byte(`component { function run() {} }`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(caller, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	rep := Scan(vfs.OS{}, []string{caller, service}, []string{caller}, &Options{WorkspaceFolders: []string{dir}, NoSuppress: noSuppress})
	if rep.Err != nil {
		t.Fatal(rep.Err)
	}

	for i := range rep.Calls {
		names = append(names, rep.Calls[i].Function)
	}

	slices.Sort(names)

	return names, rep.Suppressed
}

// An inline suppression naming UNRESOLVED drops the call it covers, with the
// lint engine's comment forms and scope: the next non-blank line, a whole
// multi-line tag, a script line comment, a same-line `// cflint ignore:`, and
// a code list that includes UNRESOLVED among other rules.
func TestInlineSuppressionDropsUnresolvedCall(t *testing.T) {
	tagged := `<cfcomponent>
<cffunction name="go" access="public" returntype="void" output="false">
	<cfset var svc = new Service() />
	<!--- @CFLintIgnore UNRESOLVED --->
	<cfset var result = svc.tagAbove(ArgumentCollection = arguments) />
	<cfset svc.tagKept() />
	<!--- @CFLintIgnore UNRESOLVED --->
	<cfset result = svc.multiFirst(
		a = 1,
		b = svc.multiInner()
	) />
	<!--- @CFLintIgnore IMPLICIT_SCOPE,UNRESOLVED --->
	<cfset svc.listed() />
	<!--- @CFLintIgnore IMPLICIT_SCOPE --->
	<cfset svc.otherRuleOnly() />
	<!--- @CFLintIgnore --->
	<cfset svc.bareIgnore() />
	<!--- CFLINT-DISABLE --->
	<cfset svc.disableAll() />
</cffunction>
</cfcomponent>
`

	script := `component {
	function go() {
		var svc = new Service();
		// @CFLintIgnore UNRESOLVED
		svc.scriptAbove();
		svc.sameLine(); // cflint ignore:UNRESOLVED
		svc.scriptKept();
		/* @CFLintIgnore UNRESOLVED */
		svc.blockAbove();
		// @CFLintIgnore VAR_TOO_SHORT
		svc.scriptOtherRule();
	}
}
`

	cases := []struct {
		name, file, source string
		want               []string
		suppressed         int
	}{
		// A bare @CFLintIgnore names no rule and suppresses nothing, in lint
		// too; CFLINT-DISABLE with no codes suppresses everything, as in lint.
		{"tag", "Tagged.cfc", tagged, []string{"bareIgnore", "otherRuleOnly", "tagKept"}, 5},
		{"script", "Scripted.cfc", script, []string{"scriptKept", "scriptOtherRule"}, 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, suppressed := scanSuppressed(t, tc.file, tc.source, false)
			if !slices.Equal(got, tc.want) {
				t.Errorf("unresolved = %v, want %v", got, tc.want)
			}

			if suppressed != tc.suppressed {
				t.Errorf("suppressed = %d, want %d", suppressed, tc.suppressed)
			}

			all, suppressed := scanSuppressed(t, tc.file, tc.source, true)
			if len(all) != len(tc.want)+tc.suppressed || suppressed != 0 {
				t.Errorf("NoSuppress: unresolved = %v (suppressed %d), want %d calls", all, suppressed, len(tc.want)+tc.suppressed)
			}
		})
	}
}
