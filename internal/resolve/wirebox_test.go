package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
)

// TestAWireBoxIDIsWhatItsModuleRegisters: ColdBox registers a module's models
// under its modelNamespace — the module's name unless ModuleConfig.cfc says
// otherwise — so `UserService@users` is the one in the users module, not the
// nearest file of that name. A binder's `map( id ).to( path )` is exact,
// `#moduleMapping#` being the module. A module's cfmapping is a mapping to it.
// And an id of a module the workspace does not have is the module not being
// installed, which is not a finding: cbstorages, cbmailservices and the rest
// were reported against the corpus.
func TestAWireBoxIDIsWhatItsModuleRegisters(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"modules/users/ModuleConfig.cfc": `component {
	this.cfmapping = "usersModule";
	function onLoad() {
		binder.map( "Mailer@users" )
			.to( "#moduleMapping#.models.mail.SmtpMailer" );
	}
}`,
		"modules/users/models/UserService.cfc":     `component { function list() {} }`,
		"modules/users/models/mail/SmtpMailer.cfc": `component { function send() {} }`,
		"modules/users/lib/Util.cfc":               `component { function help() {} }`,
		"modules/admin/ModuleConfig.cfc":           `component { this.modelNamespace = "cbadmin"; }`,
		"modules/admin/models/UserService.cfc":     `component { function adminOnly() {} }`,
		"config/WireBox.cfc":                       `component { function configure() { map( "Clock" ).to( "lib.SystemClock" ); } }`,
		"lib/SystemClock.cfc":                      `component { function now() {} }`,
		"handlers/Main.cfc": `component {
	property name="users" inject="UserService@users";
	property name="admin" inject="id:UserService@cbadmin";
	property name="mailer" inject="Mailer@users";
	property name="storage" inject="RequestStorage@cbstorages";
	property name="clock" inject="Clock";
	function index() {
		users.list();
		users.adminOnly();
		admin.adminOnly();
		mailer.send();
		storage.getSessionVar( "a" );
		clock.now();
		var u = new usersModule.lib.Util();
		u.help();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "handlers/Main.cfc"), map[string]string{
		"users.list":            "",
		"users.adminOnly":       "method 'adminOnly' not found in UserService@users",
		"admin.adminOnly":       "",
		"mailer.send":           "",
		"storage.getSessionVar": "",
		"clock.now":             "",
		"u.help":                "",
	})
}

func TestModuleModelDiscoveryEligibility(t *testing.T) {
	for _, tc := range []struct {
		name, settings, target string
		enabled                bool
	}{
		{"default", "", "models", true},
		{"disabled", `this.autoMapModels=false;`, "models", false},
		{"computed flag", `this.autoMapModels=runtime();`, "models", false},
		{"conditional flag", `if (runtime()) this.autoMapModels=true;`, "models", false},
		{"custom directory", `function configure(){conventions={modelsLocation:"domain"};}`, "domain", true},
		{"computed directory", `function configure(){conventions={modelsLocation:settings.path};}`, "models", false},
		{"empty namespace", `this.modelNamespace="";`, "models", false},
		{"child injector", `this.moduleInjector=true;`, "models", false},
		{"unused assignment", `function unused(){this.autoMapModels=false;this.modelNamespace="other";}`, "models", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"modules/users/ModuleConfig.cfc":   `component {` + tc.settings + `}`,
				"modules/users/models/Service.cfc": `component {function old(){}}`,
				"modules/users/domain/Service.cfc": `component {function custom(){}}`,
				"other/Service.cfc":                `component {function unrelated(){}}`,
			})

			r := &Resolver{}
			// Populate the same index a batch scan supplies before ID resolution.
			reasonsWith(t, r, dir, "modules/users/models/Service.cfc")
			got := r.ComponentPath("Service@users", dir)

			want := ""
			if tc.enabled {
				want = filepath.Join(dir, "modules", "users", tc.target, "Service.cfc")
			}

			if got != want {
				t.Fatalf("%q, want %q", got, want)
			}
		})
	}
}

func TestModuleDiscoveryDoesNotPickDuplicateBasenames(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"modules/users/ModuleConfig.cfc":     `component {}`,
		"modules/users/models/a/Service.cfc": `component {}`,
		"modules/users/models/b/Service.cfc": `component {}`,
	})

	r := &Resolver{}
	reasonsWith(t, r, dir, "modules/users/models/a/Service.cfc")

	if got := r.ComponentPath("Service@users", dir); got != "" {
		t.Fatal("unproven registration order", got)
	}
}

// TestACommandBoxIDIsOneOfItsServicesOrUtils: CommandBox's WireBox maps its
// services and util packages by file name, so a CommandBox module's
// `inject="FileSystem"` is commandbox.system.util.FileSystem, as
// cfwheels' CLI injects it, while a project's own file of the name wins.
func TestACommandBoxIDIsOneOfItsServicesOrUtils(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"commands/Build.cfc": `component {
	property name="fileSystemUtil" inject="FileSystem";
	property name="serverService" inject="ServerService";
	property name="mine" inject="MyOwn";
	function run() {
		fileSystemUtil.resolvePath( "x" );
		fileSystemUtil.notAMethod();
		serverService.resolveServerDetails( {} );
		mine.go();
	}
}`,
		"models/MyOwn.cfc": `component { function go() {} }`,
	})

	r := &Resolver{Stubs: frameworkapi.For([]string{"commandbox"})}
	expectReasons(t, reasonsWith(t, r, dir, "commands/Build.cfc"), map[string]string{
		"fileSystemUtil.resolvePath":         "",
		"fileSystemUtil.notAMethod":          "method 'notAMethod' not found in FileSystem",
		"serverService.resolveServerDetails": "",
		"mine.go":                            "",
	})
}

// TestAModuleCopyInTheCallersApplicationAnswers: a workspace of several
// applications holds a copy of a module in each (coldbox-samples has a
// cbstorages per sample app), so `Name@module` finds several files. The copy
// in the caller's application is the one WireBox maps for it; without that the
// id was ambiguous and reported as a component that does not exist.
func TestAModuleCopyInTheCallersApplicationAnswers(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"news/modules/cbstorages/ModuleConfig.cfc":         `component { this.cfmapping = "cbstorages"; }`,
		"news/modules/cbstorages/models/ClientStorage.cfc": `component { function deleteVar(name) {} }`,
		"blog/modules/cbstorages/ModuleConfig.cfc":         `component { this.cfmapping = "cbstorages"; }`,
		"blog/modules/cbstorages/models/ClientStorage.cfc": `component { function blogOnly() {} }`,
		"news/handlers/General.cfc": `component {
	property name="clientStorage" inject="ClientStorage@cbstorages";
	function clear() { clientStorage.deleteVar( "x" ); clientStorage.blogOnly(); }
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "news/handlers/General.cfc"), map[string]string{
		"clientStorage.deleteVar": "",
		"clientStorage.blogOnly":  "method 'blogOnly' not found in ClientStorage@cbstorages",
	})
}

// TestACommandBoxModuleConfigsBinderIsWireBoxs: CommandBox's ModuleService
// injects binder (shell.getWireBox().getBinder()) into every module's
// ModuleConfig.cfc, and the commandbox preset types it, so cfwheels' CLI
// mapping its services needs no CommandBox checkout: the stubs hold the
// WireBox CommandBox bundles.
func TestACommandBoxModuleConfigsBinderIsWireBoxs(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"ModuleConfig.cfc": `component {
	function onLoad() {
		binder.map( "TemplateService@cli" ).to( "#moduleMapping#.models.TemplateService" );
		binder.notAMethod();
	}
}`,
	})

	r := &Resolver{
		Stubs: frameworkapi.For([]string{"commandbox"}),
		Resolvers: []parser.Resolver{
			// config's variableResolver, as the commandbox preset builds it.
			{Match: `^(?:variables\.|arguments\.)?(?:binder)$`, Resolve: "commandbox.system.wirebox.system.ioc.config.Binder", Prefix: "binder|variables.binder|arguments.binder", Anchored: true, DynamicIfMissing: true, NameOnly: true},
		},
	}
	expectReasons(t, reasonsWith(t, r, dir, "ModuleConfig.cfc"), map[string]string{
		"binder.map":        "",
		"binder.map.to":     "",
		"binder.notAMethod": "method 'notAMethod' not found in commandbox.system.wirebox.system.ioc.config.Binder",
	})
}

func TestWireBoxStubModuleFallback(t *testing.T) {
	t.Run("resolves uninstalled module models from bundled stubs", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"models/ReportService.cfc": `component {
	property name="qb" inject="provider:QueryBuilder@qb";
	property name="mb" inject="MessageBox@cbmessagebox";
	function run() {
		qb.from( "users" );
		qb.definitelyMissing();
		mb.info( "done" );
		mb.definitelyMissing();
	}
}`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "models/ReportService.cfc"), map[string]string{
			"qb.from":              "",
			"mb.info":              "",
			"mb.definitelyMissing": "method 'definitelyMissing' not found in MessageBox@cbmessagebox",
		})

		if got := frameworkapi.ModuleModel("QueryBuilder", "qb"); !strings.HasSuffix(filepath.ToSlash(got), "qb/models/Query/QueryBuilder.cfc") {
			t.Fatalf("ModuleModel(QueryBuilder, qb) = %q, want QueryBuilder.cfc stub", got)
		}
	})

	t.Run("installed workspace module overrides bundled stub", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"modules/qb/ModuleConfig.cfc":        `component {}`,
			"modules/qb/models/QueryBuilder.cfc": `component { function customWorkspaceMethod() {} }`,
			"models/ReportService.cfc": `component {
	property name="qb" inject="provider:QueryBuilder@qb";
	function run() {
		qb.customWorkspaceMethod();
		qb.from( "users" );
	}
}`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "models/ReportService.cfc"), map[string]string{
			"qb.customWorkspaceMethod": "",
			"qb.from":                  "method 'from' not found in QueryBuilder@qb",
		})
	})
}
