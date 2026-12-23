package frameworkapi

// Source is where a preset's stubs were generated from: the repository and
// commit, the dot-path prefix its components are named by, and the directory
// in the repository that prefix stands for. `make framework-stubs` clones each
// at its commit and runs cmd/cfstubgen over it; the generated stubs are
// committed, so nothing needs the network to build.
type Source struct {
	Framework string // the preset the stubs serve
	Repo      string
	Commit    string
	Prefix    string // first segment of the dot-paths: coldbox, testbox, qb, ...
	Dir       string // the repository directory Prefix stands for, "" for its root

	// Extra are components a project extends by name, beyond the ones the
	// preset types: a spec's BaseSpec, a ColdBox test's BaseTestCase, a
	// Wheels model's Model.
	Extra []string
}

// idPackages are the packages a framework's own WireBox maps by file name, so
// a bare id a module injects — `inject="FileSystem"` in a CommandBox module —
// is the class of that name in one of them.
var idPackages = map[string][]string{
	// Masa registers its optional legacy JavaLoader as the javaLoader bean.
	"mura":       {"javaloader"},
	"commandbox": {"commandbox.system.services", "commandbox.system.util"},
}

// Sources lists the frameworks generated from CFML. Moving a commit means
// running `make framework-stubs` and reviewing the diff under stubs/.
var Sources = []Source{
	{"lucli", "https://github.com/cybersonic/LuCLI", "8c352078a54a7b67c4662e7f7376caa8268001b2", "modules", "src/main/resources/modules", []string{"modules.BaseModule"}},
	{"bxai", "https://github.com/ortus-boxlang/bx-ai", "e22823da90d18ebb4b7ad73ee65f33341e6fac71", "bxModules.bxai", "src/main/bx", []string{
		"bxModules.bxai.models.gateway.http.GatewayRequestProcessor",
		"bxModules.bxai.models.mcp.MCPRequestProcessor",
	}},
	{"docbox", "https://github.com/Ortus-Solutions/DocBox", "20133b8d0bb13f433a4946c94ad82d8ad440695d", "docbox", "", []string{"docbox.DocBox"}},
	{"javaloader", "https://github.com/markmandel/JavaLoader", "8c27e326d1b6b8bde807811e9f48c69c039ad151", "javaloader", "javaloader", []string{"javaloader.JavaLoader"}},
	{"coldbox", "https://github.com/ColdBox/coldbox-platform", "c318d8d9a48a3ab48241d031d6d8b643e6e88393", "coldbox", "", []string{
		"coldbox.system.Bootstrap",
		"coldbox.system.RestHandler",
		"coldbox.system.web.context.RequestContextDecorator",
		"coldbox.system.logging.AbstractAppender",
		"coldbox.system.testing.VirtualApp",
		"coldbox.system.testing.BaseTestCase",
		"coldbox.system.testing.BaseModelTest",
		"coldbox.system.testing.BaseInterceptorTest",
		// What `inject="wirebox:populator"`, `inject="cachebox:template"` and
		// `inject="XMLConverter@coldbox"` hand a property
		// (parser.InjectedFrameworkComponents).
		"coldbox.system.core.dynamic.ObjectPopulator",
		"coldbox.system.cache.providers.CacheBoxColdBoxProvider",
		"coldbox.system.core.conversion.XMLConverter",
	}},
	{"testbox", "https://github.com/Ortus-Solutions/TestBox", "af36cddb7b6882deab7bebb5af7f4b4d89ef66a4", "testbox", "", []string{
		"testbox.system.BaseSpec",
		"testbox.system.compat.framework.TestCase",
	}},
	{"commandbox", "https://github.com/Ortus-Solutions/commandbox", "28a136f9b477abfa50259bb0cab2af0097cc68e8", "commandbox", "src/cfml", []string{
		// Every class CommandBox's WireBox maps by file name
		// (system/config/WireBox.cfc: mapDirectory of each), so a module's
		// `inject="FileSystem"` or `inject="ServerService"` is one of them.
		"commandbox.system.services.*",
		"commandbox.system.util.*",
		// What ModuleService injects into every module's ModuleConfig.cfc as
		// binder: shell.getWireBox().getBinder().
		"commandbox.system.wirebox.system.ioc.config.Binder",
	}},
	{"cfmigrations", "https://github.com/coldbox-modules/qb", "8eaab747f0402e0a182c1d9775e82cc3615c21e1", "qb", "", nil},
	{"contentbox", "https://github.com/Ortus-Solutions/ContentBox", "312f1823ad4450cbe573f47f106a9b99f1934f2e", "contentbox", "modules/contentbox", nil},
	{"wheels", "https://github.com/cfwheels/cfwheels", "ef0436596635d3a717ff81bddb7af048af442f7b", "wheels", "vendor/wheels", []string{
		"wheels.Model",
		"wheels.Injector",
		"wheels.Test",
		"wheels.WheelsTest",
		"wheels.migrator.Migration",
		// Includes app/db/seeds.cfm and seeds/<env>.cfm (config's wheels
		// preset gives them this base).
		"wheels.Seeder",
	}},
	// cborm has no preset: a service written `extends="cborm.models.
	// VirtualEntityService"` names it, and Namespaced answers that path.
	{"cborm", "https://github.com/coldbox-modules/cborm", "3cd94ac1b256bbd02838fd67b453734c91013822", "cborm", "", []string{
		"cborm.models.BaseORMService",
		"cborm.models.VirtualEntityService",
		"cborm.models.ActiveEntity",
		"cborm.models.criterion.CriteriaBuilder",
		"cborm.models.criterion.DetachedCriteriaBuilder",
		// ContentBox's API handlers extend it; it extends ColdBox's RestHandler.
		"cborm.models.resources.BaseHandler",
		// Engine-specific factory branches implement this common public contract.
		"cborm.models.util.ORMUtilFactory",
		"cborm.models.util.support.IORMUtil",
	}},
	// cbmessagebox is a ColdBox module ContentBox depends on and does not ship in
	// its checkout (it installs into contentbox-deps). Its cbMessageBox() helper
	// reaches every handler and view; Helpers carries it.
	{"cbmessagebox", "https://github.com/coldbox-modules/cbmessagebox", "4bbbf8c84c53540332158b01fa39f0153faceee8", "cbmessagebox", "", []string{
		"cbmessagebox.models.MessageBox",
	}},
	// ContentBox file browser handlers store the selected cbfs disk in prc.activeDisk.
	{"cbfs", "https://github.com/coldbox-modules/cbfs", "ee5bd833df6177cfd75442c77e4e31f48a9bb137", "cbfs", "", []string{
		"cbfs.models.IDisk",
	}},
	// cbvalidation is another module ContentBox depends on and does not ship.
	// Its validate() helper reaches every handler; what it returns is the
	// result handlers then ask hasErrors() of.
	{"cbvalidation", "https://github.com/coldbox-modules/cbvalidation", "b700fab0245f3268fa978edc11abb561e4bbbcd1", "cbvalidation", "", []string{
		"cbvalidation.models.ValidationManager",
		"cbvalidation.models.result.ValidationResult",
	}},
	// cbsecurity: jwtAuth() and cbSecure() reach every ContentBox handler.
	{"cbsecurity", "https://github.com/coldbox-modules/cbsecurity", "a890b0cb52b48880bd1eb6afecc183a820e8c75e", "cbsecurity", "", []string{
		"cbsecurity.models.CBSecurity",
		"cbsecurity.models.validators.AuthValidator",
		"cbsecurity.models.jwt.JwtService",
		"cbsecurity.interfaces.jwt.IJwtStorage",
	}},
	// cbsecurity 3.9.0 depends on cbcsrf ^3.0.0. Its application
	// helper exports the functions used in ContentBox handlers and views.
	{"cbcsrf", "https://github.com/coldbox-modules/cbcsrf", "a59b647e5763879d9b94315b76dbb41ae7fdf4d4", "cbcsrf", "", nil},
	// Native MXUnit runner evidence only. Keep the TestBox compatibility namespace.
	{"mxunit", "https://github.com/mxunit/mxunit", "5abb373366d80c5d250683a4bcc3686a1d0b0704", "mxunit", "", []string{"mxunit.framework.TestSuiteRunner", "mxunit.framework.TestCase"}},
	{"fw1", "https://github.com/framework-one/fw1", "d7fb9add9b82be4d7c884ebb2d0f88ffb59ed8c9", "framework", "framework", nil},
	{"mura", "https://github.com/MasaCMS/MasaCMS", "696383140578f8dea3ece26f80cd7bfb370ddf0f", "mura", "core/mura", nil},
}

// Helper is a template a module mixes into every handler and view
// (this.applicationHelper), generated as a stub component of its functions so
// they resolve without the module checked out. Returns gives a function the
// component it returns, lowercased name to dot-path, when its source says it
// only by the body.
type Helper struct {
	Template string // relative to the repository root
	Returns  map[string]string
}

// Helpers lists the helper templates to stub, by the framework whose source
// holds them.
var Helpers = map[string][]Helper{
	"cbcsrf":       {{"helpers/Mixins.cfm", nil}},
	"cbmessagebox": {{"helpers/mixins.cfm", map[string]string{"cbmessagebox": "cbmessagebox.models.MessageBox"}}},
	// validate() is documented as the IValidationResult interface; what
	// ValidationManager hands back is a ValidationResult.
	"cbvalidation": {{"helpers/Mixins.cfm", map[string]string{
		"validate":             "cbvalidation.models.result.ValidationResult",
		"validatemodel":        "cbvalidation.models.result.ValidationResult",
		"getvalidationmanager": "cbvalidation.models.ValidationManager",
	}}},
	// Both are wirebox.getInstance( "<id>@cbSecurity" ).
	"cbsecurity": {{"helpers/mixins.cfm", map[string]string{
		"jwtauth":  "cbsecurity.models.jwt.JwtService",
		"cbsecure": "cbsecurity.models.CBSecurity",
	}}},
}

// implied are the frameworks whose stubs a preset brings with it: ContentBox
// depends on cbmessagebox and Wheels browser tests use Playwright Java.
var implied = map[string][]string{
	"wheels":     {"playwright"},
	"contentbox": {"cbmessagebox", "cbvalidation", "cbsecurity", "cbcsrf", "cbfs"},
}

// ModuleHelperSource is a ColdBox module helper template whose functions are
// mixed into every handler, interceptor, view, and layout via
// `this.applicationHelper`. `cmd/cfstubgen -module-helpers` reads each at its
// pinned commit and generates internal/resolve/module_helpers_gen.go. When
// Framework names a Sources entry, cfstubgen reuses that checkout and
// Repo/Commit are left empty.
type ModuleHelperSource struct {
	Module    string // ColdBox module name reported by the resolver
	Framework string // optional Sources.Framework whose checkout holds Template
	Repo      string // standalone repository URL when Framework is ""
	Commit    string // full 40-char commit SHA when Framework is ""
	Template  string // path to the helper template relative to the repository root
}

// ModuleHelperSources lists the ColdBox module helpers generated into
// internal/resolve/module_helpers_gen.go.
var ModuleHelperSources = []ModuleHelperSource{
	{
		Module:   "cbi18n",
		Repo:     "https://github.com/coldbox-modules/cbi18n",
		Commit:   "79418694ad0eb6b6ae3125fea06356419989f702",
		Template: "helpers/Mixins.cfm",
	},
	{
		Module:    "cbfs",
		Framework: "cbfs",
		Template:  "helpers/Mixins.cfm",
	},
	{
		Module:    "HTMLHelper",
		Framework: "coldbox",
		Template:  "system/modules/HTMLHelper/helpers/Mixins.cfm",
	},
	{
		Module:    "cbvalidation",
		Framework: "cbvalidation",
		Template:  "helpers/Mixins.cfm",
	},
	{
		Module:    "cbsecurity",
		Framework: "cbsecurity",
		Template:  "helpers/mixins.cfm",
	},
	{
		Module:   "cbauth",
		Repo:     "https://github.com/coldbox-modules/cbauth",
		Commit:   "cb4dce99e4346cc29164bbe1714e172fb8fbdc90",
		Template: "helpers/Mixins.cfm",
	},
	{
		Module:    "cbmessagebox",
		Framework: "cbmessagebox",
		Template:  "helpers/mixins.cfm",
	},
}
