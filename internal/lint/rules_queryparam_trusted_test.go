package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// trustedQueryExprs lints repo.cfc in a workspace holding lib/SqlHelper.cfc
// and lib/Other.cfc, with QueryParamChecker.trustedFunctions set to trusted,
// and returns the flagged expressions. withResolver attaches the workspace
// resolver, as every lint entrypoint does.
func trustedQueryExprs(t *testing.T, trusted, body string, withResolver bool) []string {
	t.Helper()

	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()

		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("lib/SqlHelper.cfc", "component {\n\tfunction clause(f, v) { return f & \" = 1\"; }\n\tfunction limit(n) { return \"\"; }\n}\n")
	write("lib/Other.cfc", "component {\n\tfunction clause(f, v) { return v; }\n}\n")
	write(".cflintrc", `{"inheritParent": false, "includes": [{"code": "CFQUERYPARAM_REQ"}],
		"parameters": {"QueryParamChecker.trustedFunctions": `+trusted+`}}`)

	file := filepath.Join(dir, "repo.cfc")
	write("repo.cfc", strings.Join([]string{
		`<cfcomponent>`,
		`<cffunction name="init">`,
		`  <cfset variables.helper = createObject("component", "lib.SqlHelper")>`,
		`  <cfset variables.other = createObject("component", "lib.Other")>`,
		`</cffunction>`,
		`<cffunction name="find">`,
		`  <cfargument name="x">`,
		`  <cfquery name="q">`,
		`    SELECT 1 FROM t WHERE 1 = 1`,
		body,
		`  </cfquery>`,
		`</cffunction>`,
		`</cfcomponent>`,
	}, "\n"))

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	if withResolver {
		runner.SetResolver(&resolve.Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: []string{dir}})
	}

	run, err := runner.Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for i := range run.Issues {
		_, after, _ := strings.Cut(run.Issues[i].Message, "variable '")
		out = append(out, strings.TrimSuffix(after, "'."))
	}

	return out
}

const trustedBody = `    AND #helper.clause("a", "#arguments.x#")#
    AND #variables.helper.clause("b", arguments.x)#
    #helper.limit(10)#
    AND #other.clause("c", arguments.x)#
    AND #helper.clause("d", arguments.x) & arguments.x#
    AND #dateFormat(now(), "yyyy-mm-dd")#`

func TestCFQueryParamTrustedMethodByResolvedComponent(t *testing.T) {
	t.Parallel()

	got := trustedQueryExprs(t, `"lib.SqlHelper.clause, dateFormat"`, trustedBody, true)
	want := []string{
		`helper.limit(10)`,
		`other.clause("c", arguments.x)`,
		`helper.clause("d", arguments.x) & arguments.x`,
	}

	if !slices.Equal(got, want) {
		t.Errorf("flagged:\n got %q\nwant %q", got, want)
	}
}

func TestCFQueryParamTrustedWildcardAndArray(t *testing.T) {
	t.Parallel()

	got := trustedQueryExprs(t, `["lib.SqlHelper.*"]`, trustedBody, true)
	want := []string{
		`other.clause("c", arguments.x)`,
		`helper.clause("d", arguments.x) & arguments.x`,
		`dateFormat(now(), "yyyy-mm-dd")`,
	}

	if !slices.Equal(got, want) {
		t.Errorf("flagged:\n got %q\nwant %q", got, want)
	}
}

// Without a resolver nothing says what helper holds, so a qualified entry
// trusts nothing; an unqualified one still applies.
func TestCFQueryParamTrustedNeedsResolverForMethods(t *testing.T) {
	t.Parallel()

	got := trustedQueryExprs(t, `"lib.SqlHelper.*, dateFormat"`, trustedBody, false)
	if len(got) != 5 || slices.Contains(got, `dateFormat(now(), "yyyy-mm-dd")`) {
		t.Errorf("flagged %q, want every helper call and not dateFormat", got)
	}
}

// A variable assigned a trusted call is as safe as the call.
func TestCFQueryParamVariableAssignedTrustedCall(t *testing.T) {
	t.Parallel()

	body := strings.Join([]string{
		`    <cfset var op = helper.clause("x", 1)>`,
		`    <cfset var bad = other.clause("x", arguments.x)>`,
		`    AND a #op# b AND c = #bad#`,
	}, "\n")

	got := trustedQueryExprs(t, `"lib.SqlHelper.clause"`, body, true)
	if !slices.Equal(got, []string{"bad"}) {
		t.Errorf("flagged %q, want [bad]", got)
	}
}
