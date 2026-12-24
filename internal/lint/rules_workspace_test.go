package lint

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestPhase5UnusedPrivateMethod(t *testing.T) {
	t.Parallel()

	src := `component output="false" {
	public numeric function run() {
		return usedHelper(1);
	}

	private numeric function usedHelper(required numeric x) {
		return arguments.x + 1;
	}

	private void function deadHelper() {
	}
}
`

	got := runNativeRule(t, "Service.cfc", "UNUSED_PRIVATE_METHOD", src)
	if len(got) != 1 {
		t.Fatalf("UNUSED_PRIVATE_METHOD got %d findings, want 1: %+v", len(got), got)
	}
}

func TestPhase5WorkspaceExtendsAndImplementsRules(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}

		return p
	}

	write("BaseService.cfc", `component {
	public void function inheritedMethod() {}
}`)
	write("IInherited.cfc", `interface {
	public void function inheritedMethod();
}`)
	write("IRequired.cfc", `interface {
	public void function requiredMethod();
}`)
	servicePath := write("IService.cfc", `interface extends="IInherited, IRequired" {
}`)
	goodPath := write("GoodService.cfc", `component extends="BaseService" implements="IService" {
	public void function requiredMethod() {}
}`)
	badExtendsPath := write("BadExtends.cfc", `component extends="MissingBase" {
}`)
	badImplPath := write("BadImpl.cfc", `component implements="MissingInterface" {
}`)
	missingMethodPath := write("MissingMethod.cfc", `component implements="IService" {
	public void function inheritedMethod() {}
}`)
	write(".cflintrc", `{"inheritParent":false,"includes":[
		{"code":"INVALID_EXTENDS_TARGET"},
		{"code":"INVALID_IMPLEMENTS_TARGET"},
		{"code":"MISSING_INTERFACE_METHOD"}
	]}`)

	idx := index.New()
	r := &resolve.Resolver{
		FS:               vfs.OS{},
		Index:            idx,
		WorkspaceFolders: []string{dir},
	}

	runner := NewNativeRunner(DefaultRegistry, "", "phase5-test")
	runner.SetResolver(r)

	// 1. Valid extends + implements (with inheritedMethod satisfied by BaseService) -> 0 findings.
	run, err := runner.Lint(context.Background(), []string{goodPath, servicePath})
	if err != nil {
		t.Fatalf("Lint(good): %v", err)
	}

	if len(run.Issues) != 0 {
		t.Errorf("GoodService got %d issues, want 0: %+v", len(run.Issues), run.Issues)
	}

	// 2. Invalid extends -> INVALID_EXTENDS_TARGET.
	run, err = runner.Lint(context.Background(), []string{badExtendsPath})
	if err != nil {
		t.Fatalf("Lint(badExtends): %v", err)
	}

	if len(run.Issues) != 1 || run.Issues[0].ID != "INVALID_EXTENDS_TARGET" {
		t.Errorf("BadExtends got %+v, want 1 INVALID_EXTENDS_TARGET", run.Issues)
	}

	// 3. Invalid implements -> INVALID_IMPLEMENTS_TARGET.
	run, err = runner.Lint(context.Background(), []string{badImplPath})
	if err != nil {
		t.Fatalf("Lint(badImpl): %v", err)
	}

	if len(run.Issues) != 1 || run.Issues[0].ID != "INVALID_IMPLEMENTS_TARGET" {
		t.Errorf("BadImpl got %+v, want 1 INVALID_IMPLEMENTS_TARGET", run.Issues)
	}

	// 4. Missing interface method -> MISSING_INTERFACE_METHOD for requiredMethod.
	run, err = runner.Lint(context.Background(), []string{missingMethodPath})
	if err != nil {
		t.Fatalf("Lint(missingMethod): %v", err)
	}

	if len(run.Issues) != 1 || run.Issues[0].ID != "MISSING_INTERFACE_METHOD" || run.Issues[0].Locations[0].Variable != "requiredMethod" {
		t.Errorf("MissingMethod got %+v, want 1 MISSING_INTERFACE_METHOD(requiredMethod)", run.Issues)
	}
}

func TestRuleOverridesFromClifConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := `component output="false" {
	private void function deadHelper() {}
	public void function run() {
		writeDump("x");
	}
}
`
	p := filepath.Join(dir, "Svc.cfc")

	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	// .cflintrc only enables AVOID_USING_WRITEDUMP.
	rcPath := filepath.Join(dir, ".cflintrc")
	if err := os.WriteFile(rcPath, []byte(`{"inheritParent":false,"includes":[{"code":"AVOID_USING_WRITEDUMP"}]}`), 0o600); err != nil {
		t.Fatalf("write rc: %v", err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "override-test")
	// Disable AVOID_USING_WRITEDUMP and enable UNUSED_PRIVATE_METHOD at ERROR severity.
	runner.SetRuleOverrides(map[string]string{
		"AVOID_USING_WRITEDUMP": "off",
		"UNUSED_PRIVATE_METHOD": "error",
	})

	run, err := runner.Lint(context.Background(), []string{p})
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	if len(run.Issues) != 1 || run.Issues[0].ID != "UNUSED_PRIVATE_METHOD" || run.Issues[0].Severity != "ERROR" {
		t.Fatalf("got %+v, want 1 UNUSED_PRIVATE_METHOD(ERROR)", run.Issues)
	}
}

func TestImplicitStructCreation(t *testing.T) {
	t.Parallel()

	// 1. .cfm template assigning properties onto uninitialized `args` -> flagged once.
	cfmBad := "<cfset args.foo = 'a'>\n<cfset args.bar = 'b'>\n<cfset ok = {}>\n<cfset ok.baz = 'c'>\n<cfset session.auth.user = 'u'>\n"
	if got := runNativeRule(t, "action.cfm", "IMPLICIT_STRUCT_CREATION", cfmBad); len(got) != 1 {
		t.Errorf("IMPLICIT_STRUCT_CREATION on .cfm = %v, want 1 (args only)", got)
	}

	// 2. .cfc function: uninitialized `local.cfg.timeout = 30` flagged; initialized `var opts = {}` and param `data` not flagged.
	cfcSrc := `component output="false" {
	public void function run(required struct data) {
		arguments.data.id = 1;
		data.name = "ok";
		var opts = {};
		opts.flag = true;
		local.cfg.timeout = 30;
		local.cfg.retries = 3;
	}
}
`
	if got := runNativeRule(t, "Svc.cfc", "IMPLICIT_STRUCT_CREATION", cfcSrc); len(got) != 1 {
		t.Errorf("IMPLICIT_STRUCT_CREATION on .cfc = %v, want 1 (cfg only)", got)
	}
}

func TestConfigOverridesStandaloneWithoutCFLintRC(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// No .cflintrc file anywhere in dir — configure purely via ConfigOverrides (.clif.json).
	svcPath := filepath.Join(dir, "Svc.cfc")
	svcSrc := `<cfcomponent output="false">
	<cffunction name="run" access="public" returntype="void" output="false">
		<cfargument name="id" type="numeric" required="true" />
		<cfset var tablePrefix = "app_" />
		<cfquery name="local.q" datasource="dsn">
			SELECT * FROM #tablePrefix#users WHERE id = #arguments.id#
		</cfquery>
	</cffunction>
</cfcomponent>
`
	ignoredPath := filepath.Join(dir, "generated", "Auto.cfc")

	if err := os.MkdirAll(filepath.Dir(ignoredPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if err := os.WriteFile(svcPath, []byte(svcSrc), 0o600); err != nil {
		t.Fatalf("write Svc.cfc: %v", err)
	}

	if err := os.WriteFile(ignoredPath, []byte(svcSrc), 0o600); err != nil {
		t.Fatalf("write Auto.cfc: %v", err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "standalone-test")
	runner.SetConfigOverrides(ConfigOverrides{
		Includes: []string{"CFQUERYPARAM_REQ"},
		Rules: map[string]string{
			"CFQUERYPARAM_REQ": "error",
		},
		Parameters: map[string]any{
			"QueryParamChecker.allowVariableExpression": "tablePrefix",
		},
		ExcludeFiles: []string{"generated/"},
	})

	run, err := runner.Lint(context.Background(), []string{svcPath, ignoredPath})
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	// SQL_SELECT_STAR is excluded by Includes; tablePrefix is allowed by Parameters;
	// generated/Auto.cfc is skipped by ExcludeFiles; only arguments.id in Svc.cfc remains.
	if len(run.Issues) != 1 || run.Issues[0].ID != "CFQUERYPARAM_REQ" || run.Issues[0].Severity != "ERROR" {
		t.Fatalf("got %+v, want 1 CFQUERYPARAM_REQ(ERROR) for arguments.id in Svc.cfc", run.Issues)
	}

	// Invalid excludeFiles regex must return an error rather than silently ignoring it.
	badRunner := NewNativeRunner(DefaultRegistry, "", "bad-regex")
	badRunner.SetConfigOverrides(ConfigOverrides{ExcludeFiles: []string{"[unclosed"}})

	if _, err := badRunner.Lint(context.Background(), []string{svcPath}); err == nil {
		t.Error("expected error for invalid linting.excludeFiles regex, got nil")
	}
}
