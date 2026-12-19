package server

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/fileuri"
	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
)

func requestFrameworkSymbols(t *testing.T, frameworks []string, relPath, src string) []protocol.DocumentSymbol {
	t.Helper()

	root := t.TempDir()
	s := NewServer(nil, cflog.NewLogger(false))
	s.workspaceRoots = []string{root}
	s.Resolved = *config.Resolve(&config.JSON{
		Frameworks: frameworks,
	}, root)

	docURI := fileuri.To(filepath.Join(root, filepath.FromSlash(relPath)))
	s.setDocument(docURI, src)

	raw, err := json.Marshal(protocol.DocumentSymbolParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
	})
	if err != nil {
		t.Fatalf("marshal DocumentSymbolParams: %v", err)
	}

	res, err := s.handleDocumentSymbol(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleDocumentSymbol: %v", err)
	}

	syms, ok := res.([]protocol.DocumentSymbol)
	if !ok {
		t.Fatalf("expected []protocol.DocumentSymbol, got %T", res)
	}

	for i := range syms {
		assertOutlineInvariants(t, &syms[i])
	}

	return syms
}

func findSymbolChild(t *testing.T, children []protocol.DocumentSymbol, name string) *protocol.DocumentSymbol {
	t.Helper()

	for i := range children {
		if children[i].Name == name {
			return &children[i]
		}
	}

	names := make([]string, 0, len(children))
	for i := range children {
		names = append(names, children[i].Name)
	}

	t.Fatalf("child symbol %q not found in %v", name, names)

	return nil
}

func TestFrameworkDocumentSymbolsColdBoxRouter(t *testing.T) {
	src := `component {
	function configure() {
		route("/health").to("main.health").as("health");
		get("/users", "users.index");
		post("/users").to("users.create").as("users.create");
		resources("photos");

		group({ pattern: "/api/v1" }, function() {
			get("/orders", "api.orders.index");
			route("/orders/:id").to("api.orders.show").as("api.orders.show");
		});
	}
}
`

	// Plain CFML (no preset): configure() has no child symbols.
	plain := requestFrameworkSymbols(t, nil, "config/Router.cfc", src)
	if len(plain) != 1 || len(plain[0].Children) != 1 || len(plain[0].Children[0].Children) != 0 {
		t.Fatalf("plain Router.cfc should have no framework children, got %+v", plain)
	}

	// With coldbox preset: routes nested under configure(), group nested with its routes.
	syms := requestFrameworkSymbols(t, []string{"coldbox"}, "config/Router.cfc", src)
	configure := findSymbolChild(t, syms[0].Children, "configure")

	health := findSymbolChild(t, configure.Children, "/health (health)")
	if health.Kind != protocol.SymbolKindInterface {
		t.Errorf("health kind = %v, want Interface", health.Kind)
	}

	getUsers := findSymbolChild(t, configure.Children, "GET /users")
	if getUsers.Kind != protocol.SymbolKindInterface {
		t.Errorf("GET /users kind = %v, want Interface", getUsers.Kind)
	}

	postUsers := findSymbolChild(t, configure.Children, "POST /users (users.create)")
	if postUsers.Kind != protocol.SymbolKindInterface {
		t.Errorf("POST /users kind = %v, want Interface", postUsers.Kind)
	}

	photos := findSymbolChild(t, configure.Children, "resources /photos")
	if photos.Kind != protocol.SymbolKindInterface {
		t.Errorf("resources /photos kind = %v, want Interface", photos.Kind)
	}

	apiGroup := findSymbolChild(t, configure.Children, "/api/v1")
	if apiGroup.Kind != protocol.SymbolKindNamespace {
		t.Errorf("/api/v1 kind = %v, want Namespace", apiGroup.Kind)
	}

	findSymbolChild(t, apiGroup.Children, "GET /orders")
	findSymbolChild(t, apiGroup.Children, "/orders/:id (api.orders.show)")
}

func TestFrameworkDocumentSymbolsColdBoxConfigAndModuleConfig(t *testing.T) {
	coldBoxSrc := `component {
	function configure() {
		coldbox = {
			appName: "DemoApp"
		};

		settings = {
			apiUrl: "https://api.example.com",
			db: {
				host: "localhost",
				port: 5432
			}
		};

		interceptors = [
			{ class: "interceptors.Auth" },
			{ name: "AuditLogger", class: "interceptors.Audit" }
		];
	}

	function development() {
		settings.debugMode = true;
	}
}
`
	syms := requestFrameworkSymbols(t, []string{"coldbox"}, "config/ColdBox.cfc", coldBoxSrc)
	configure := findSymbolChild(t, syms[0].Children, "configure")

	appName := findSymbolChild(t, configure.Children, "appName")
	if appName.Kind != protocol.SymbolKindKey {
		t.Errorf("appName kind = %v, want Key", appName.Kind)
	}

	db := findSymbolChild(t, configure.Children, "db")
	if db.Kind != protocol.SymbolKindKey {
		t.Errorf("db kind = %v, want Key", db.Kind)
	}

	findSymbolChild(t, db.Children, "host")
	findSymbolChild(t, db.Children, "port")

	authInt := findSymbolChild(t, configure.Children, "interceptors.Auth")
	if authInt.Kind != protocol.SymbolKindEvent {
		t.Errorf("interceptors.Auth kind = %v, want Event", authInt.Kind)
	}

	auditInt := findSymbolChild(t, configure.Children, "AuditLogger")
	if auditInt.Kind != protocol.SymbolKindEvent {
		t.Errorf("AuditLogger kind = %v, want Event", auditInt.Kind)
	}

	dev := findSymbolChild(t, syms[0].Children, "development")

	debugMode := findSymbolChild(t, dev.Children, "debugMode")
	if debugMode.Kind != protocol.SymbolKindKey {
		t.Errorf("debugMode kind = %v, want Key", debugMode.Kind)
	}

	// ModuleConfig.cfc with settings + binder.map()
	modSrc := `component {
	function configure() {
		settings = {
			timeout: 30
		};
		binder.map("AuthService@auth").to("modules.auth.models.AuthService");
	}
}
`
	modSyms := requestFrameworkSymbols(t, []string{"coldbox"}, "modules/auth/ModuleConfig.cfc", modSrc)
	modConfigure := findSymbolChild(t, modSyms[0].Children, "configure")

	timeout := findSymbolChild(t, modConfigure.Children, "timeout")
	if timeout.Kind != protocol.SymbolKindKey {
		t.Errorf("timeout kind = %v, want Key", timeout.Kind)
	}

	mapping := findSymbolChild(t, modConfigure.Children, "AuthService@auth")
	if mapping.Kind != protocol.SymbolKindStruct {
		t.Errorf("AuthService@auth kind = %v, want Struct", mapping.Kind)
	}
}

func TestFrameworkDocumentSymbolsWireBoxAndFW1DI(t *testing.T) {
	wireBoxSrc := `component extends="coldbox.system.ioc.config.Binder" {
	function configure() {
		map("UserService").to("models.UserService");
		mapPath("models.SecurityService");
		mapDirectory("models.services");
	}
}
`
	wbSyms := requestFrameworkSymbols(t, []string{"coldbox"}, "config/WireBox.cfc", wireBoxSrc)
	wbConfigure := findSymbolChild(t, wbSyms[0].Children, "configure")

	userSvc := findSymbolChild(t, wbConfigure.Children, "UserService")
	if userSvc.Kind != protocol.SymbolKindStruct {
		t.Errorf("UserService kind = %v, want Struct", userSvc.Kind)
	}

	findSymbolChild(t, wbConfigure.Children, "models.SecurityService")
	findSymbolChild(t, wbConfigure.Children, "models.services")

	fw1Src := `component extends="framework.one" {
	function setupApplication() {
		var bf = getBeanFactory();
		bf.declare("userService").instanceOf("model.services.UserService");
		bf.declareBean("mailer", "model.services.Mailer");
	}
}
`
	fw1Syms := requestFrameworkSymbols(t, []string{"fw1"}, "Application.cfc", fw1Src)
	setupApp := findSymbolChild(t, fw1Syms[0].Children, "setupApplication")

	fw1User := findSymbolChild(t, setupApp.Children, "userService")
	if fw1User.Kind != protocol.SymbolKindStruct {
		t.Errorf("userService kind = %v, want Struct", fw1User.Kind)
	}

	findSymbolChild(t, setupApp.Children, "mailer")
}

func TestFrameworkDocumentSymbolsWheelsModelAndController(t *testing.T) {
	modelSrc := `component extends="Model" {
	function config() {
		table("users");
		hasMany("orders");
		belongsTo("organization");
		validatesPresenceOf("email,name");
		beforeSave("hashPassword");
		property(name="fullName", sql="firstName + ' ' + lastName");
	}
}
`
	modelSyms := requestFrameworkSymbols(t, []string{"wheels"}, "models/User.cfc", modelSrc)
	cfg := findSymbolChild(t, modelSyms[0].Children, "config")

	assoc := findSymbolChild(t, cfg.Children, "hasMany orders")
	if assoc.Kind != protocol.SymbolKindField {
		t.Errorf("hasMany kind = %v, want Field", assoc.Kind)
	}

	val := findSymbolChild(t, cfg.Children, "validatesPresenceOf email,name")
	if val.Kind != protocol.SymbolKindConstant {
		t.Errorf("validatesPresenceOf kind = %v, want Constant", val.Kind)
	}

	cb := findSymbolChild(t, cfg.Children, "beforeSave hashPassword")
	if cb.Kind != protocol.SymbolKindEvent {
		t.Errorf("beforeSave kind = %v, want Event", cb.Kind)
	}

	prop := findSymbolChild(t, cfg.Children, "property fullName")
	if prop.Kind != protocol.SymbolKindProperty {
		t.Errorf("property kind = %v, want Property", prop.Kind)
	}

	ctrlSrc := `component extends="Controller" {
	function config() {
		filters(through="authenticate", only="edit,update");
		provides("html,json");
		verifies(only="create,update", post=true);
	}
}
`
	ctrlSyms := requestFrameworkSymbols(t, []string{"wheels"}, "controllers/Users.cfc", ctrlSrc)
	ctrlCfg := findSymbolChild(t, ctrlSyms[0].Children, "config")

	flt := findSymbolChild(t, ctrlCfg.Children, "filters authenticate")
	if flt.Kind != protocol.SymbolKindEvent {
		t.Errorf("filters kind = %v, want Event", flt.Kind)
	}

	prov := findSymbolChild(t, ctrlCfg.Children, "provides html,json")
	if prov.Kind != protocol.SymbolKindEnumMember {
		t.Errorf("provides kind = %v, want EnumMember", prov.Kind)
	}

	ver := findSymbolChild(t, ctrlCfg.Children, "verifies create,update")
	if ver.Kind != protocol.SymbolKindConstant {
		t.Errorf("verifies kind = %v, want Constant", ver.Kind)
	}
}

func TestFrameworkDocumentSymbolsTestBoxSpecs(t *testing.T) {
	specSrc := `component extends="testbox.system.BaseSpec" {
	function run() {
		describe("UserService", function() {
			beforeEach(function() {
				setupFixture();
			});

			describe("create()", function() {
				it("persists a valid user", function() {
					expect(true).toBeTrue();
				});

				it(title="rejects duplicate email", body=() => {
					expect(false).toBeFalse();
				});
			});
		});
	}
}
`
	// Plain CFML (no testbox preset): run() has no spec children.
	plain := requestFrameworkSymbols(t, nil, "tests/specs/UserServiceSpec.cfc", specSrc)
	if len(plain[0].Children[0].Children) != 0 {
		t.Fatalf("plain spec without testbox preset should have no children, got %+v", plain[0].Children[0].Children)
	}

	// With testbox preset: nested describe -> beforeEach + describe -> it specs under run().
	syms := requestFrameworkSymbols(t, []string{"testbox"}, "tests/specs/UserServiceSpec.cfc", specSrc)
	runFn := findSymbolChild(t, syms[0].Children, "run")

	suite := findSymbolChild(t, runFn.Children, "UserService")
	if suite.Kind != protocol.SymbolKindNamespace {
		t.Errorf("suite kind = %v, want Namespace", suite.Kind)
	}

	hook := findSymbolChild(t, suite.Children, "beforeEach")
	if hook.Kind != protocol.SymbolKindEvent {
		t.Errorf("beforeEach kind = %v, want Event", hook.Kind)
	}

	subSuite := findSymbolChild(t, suite.Children, "create()")
	if subSuite.Kind != protocol.SymbolKindNamespace {
		t.Errorf("subSuite kind = %v, want Namespace", subSuite.Kind)
	}

	it1 := findSymbolChild(t, subSuite.Children, "persists a valid user")
	if it1.Kind != protocol.SymbolKindFunction {
		t.Errorf("it1 kind = %v, want Function", it1.Kind)
	}

	it2 := findSymbolChild(t, subSuite.Children, "rejects duplicate email")
	if it2.Kind != protocol.SymbolKindFunction {
		t.Errorf("it2 kind = %v, want Function", it2.Kind)
	}
}
