package server

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/fileuri"
	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func setupSettingsTestServer(t *testing.T, root string, frameworks []string) *Server {
	t.Helper()

	s := NewServer(nil, cflog.NewLogger(false))
	s.workspaceRoots = []string{root}
	s.Resolved = *config.Resolve(&config.JSON{
		Frameworks: frameworks,
	}, root)

	return s
}

func writeSettingsFixture(t *testing.T, root, rel, content string) string {
	t.Helper()

	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}

	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}

	return full
}

func settingsCompleteAt(t *testing.T, s *Server, docURI uri.URI, line, char uint32, triggerChar string) map[string]protocol.CompletionItem {
	t.Helper()

	ctx := protocol.CompletionContext{TriggerKind: protocol.CompletionTriggerKindInvoked}
	if triggerChar != "" {
		ctx.TriggerKind = protocol.CompletionTriggerKindTriggerCharacter
		ctx.TriggerCharacter = &triggerChar
	}

	raw, err := json.Marshal(protocol.CompletionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: line, Character: char},
		Context:      ctx,
	})
	if err != nil {
		t.Fatalf("marshal completion params: %v", err)
	}

	res, err := s.handleCompletion(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleCompletion: %v", err)
	}

	list, ok := res.(*protocol.CompletionList)
	if !ok {
		t.Fatalf("expected *protocol.CompletionList, got %T", res)
	}

	byLabel := make(map[string]protocol.CompletionItem, len(list.Items))
	for i := range list.Items {
		byLabel[list.Items[i].Label] = list.Items[i]
	}

	return byLabel
}

func settingsDefinitionAt(t *testing.T, s *Server, docURI uri.URI, line, char uint32) []protocol.Location {
	t.Helper()

	raw, err := json.Marshal(protocol.DefinitionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: line, Character: char},
	})
	if err != nil {
		t.Fatalf("marshal definition params: %v", err)
	}

	res, err := s.handleDefinition(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleDefinition: %v", err)
	}

	switch v := res.(type) {
	case nil:
		return nil
	case protocol.Location:
		return []protocol.Location{v}
	case []protocol.Location:
		return v
	default:
		t.Fatalf("unexpected definition result type %T", res)

		return nil
	}
}

func settingsHoverAt(t *testing.T, s *Server, docURI uri.URI, line, char uint32) string {
	t.Helper()

	raw, err := json.Marshal(protocol.HoverParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: line, Character: char},
	})
	if err != nil {
		t.Fatalf("marshal hover params: %v", err)
	}

	res, err := s.handleHover(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleHover: %v", err)
	}

	if res == nil {
		return ""
	}

	h, ok := res.(*protocol.Hover)
	if !ok || h.Contents == nil {
		t.Fatalf("unexpected hover result %#v", res)
	}

	mc, ok := h.Contents.(*protocol.MarkupContent)
	if !ok {
		t.Fatalf("unexpected hover contents %T", h.Contents)
	}

	return mc.Value
}

func createColdBoxSettingsWorkspace(t *testing.T) (root, coldBoxPath, modulePath string) {
	t.Helper()

	root = t.TempDir()

	coldBoxPath = writeSettingsFixture(t, root, "config/ColdBox.cfc", `component {
	function configure() {
		coldbox = {
			appName: "SampleApp",
			reinitPassword: ""
		};

		settings = {
			apiUrl: "https://api.example.com",
			db: {
				host: "db.internal",
				port: 5432
			},
			mailer: new models.Mailer()
		};

		moduleSettings = {
			cbauth: {
				userServiceClass: "models.UserService"
			}
		};
	}

	function development() {
		settings.apiUrl = "http://localhost:8080";
		structAppend(settings, {
			debugMode: true
		});
	}
}
`)

	modulePath = writeSettingsFixture(t, root, "modules/cbauth/ModuleConfig.cfc", `component {
	this.title = "cbauth";

	function configure() {
		variables.settings = {
			userServiceClass: "",
			sessionStorage: "cbstorages@cbstorages"
		};
	}
}
`)

	return root, coldBoxPath, modulePath
}

func coldBoxSettingsHandlerSrc() string {
	return strings.Join([]string{
		`component {`,
		`	property name="app" inject="coldbox:setting:appName";`,
		`	property name="auth" inject="coldbox:moduleSettings:cbauth";`,
		`	property name="svc" inject="coldbox:setting:userServiceClass@cbauth";`,
		`	property name="dsl" inject="coldbox:";`,
		`	function index() {`,
		`		var a = getSetting("");`,
		`		var b = controller.getSetting("ap");`,
		`		var c = getSetting("apiUrl");`,
		`		var d = getSetting("mailer");`,
		`		var m = getModuleSettings("");`,
		`		var u = getModuleSettings("cbauth").userServiceClass;`,
		`		var x = auth.sessionStorage;`,
		`		var y = getModuleSettings("cbauth").;`,
		`		var z = auth.;`,
		`	}`,
		`}`,
	}, "\n")
}

func TestColdBoxSettingsCompletion(t *testing.T) {
	root, _, _ := createColdBoxSettingsWorkspace(t)
	s := setupSettingsTestServer(t, root, []string{"coldbox"})

	handlerPath := filepath.Join(root, "handlers", "Main.cfc")
	handlerSrc := coldBoxSettingsHandlerSrc()
	docURI := fileuri.To(handlerPath)
	s.setDocument(docURI, handlerSrc)

	// 1. Completion inside getSetting("")
	items := settingsCompleteAt(t, s, docURI, 6, uint32(strings.Index(routeLineAt(handlerSrc, 6), `""`)+1), "")
	for _, want := range []string{"appName", "apiUrl", "db", "db.host", "db.port", "debugMode", "mailer"} {
		if _, ok := items[want]; !ok {
			t.Errorf("getSetting(\"\") missing %q (got keys: %v)", want, mapKeys(items))
		}
	}

	// 2. Filtered completion inside controller.getSetting("ap") with replacement edit
	colAp := uint32(strings.Index(routeLineAt(handlerSrc, 7), `"ap"`) + 3)

	apItems := settingsCompleteAt(t, s, docURI, 7, colAp, "")
	if _, ok := apItems["apiUrl"]; !ok {
		t.Fatalf("controller.getSetting(\"ap\") missing apiUrl: %v", mapKeys(apItems))
	}

	if _, ok := apItems["appName"]; !ok {
		t.Fatalf("controller.getSetting(\"ap\") missing appName: %v", mapKeys(apItems))
	}

	if _, ok := apItems["mailer"]; ok {
		t.Errorf("controller.getSetting(\"ap\") should filter out mailer")
	}

	if te, ok := apItems["apiUrl"].TextEdit.(*protocol.TextEdit); !ok || te.NewText != "apiUrl" || te.Range.Start.Character != colAp-2 {
		t.Errorf("unexpected TextEdit for apiUrl: %+v", apItems["apiUrl"].TextEdit)
	}

	// 3. Completion inside inject="coldbox:setting:appName" (prefix "app")
	line1 := routeLineAt(handlerSrc, 1)
	colInjectSetting := uint32(strings.Index(line1, "coldbox:setting:") + len("coldbox:setting:") + 3)

	injItems := settingsCompleteAt(t, s, docURI, 1, colInjectSetting, "")
	if item, ok := injItems["appName"]; !ok {
		t.Errorf("inject=\"coldbox:setting:app\" missing appName: %v", mapKeys(injItems))
	} else if te, ok := item.TextEdit.(*protocol.TextEdit); !ok || te.Range.Start.Character != colInjectSetting-3 {
		t.Errorf("inject setting TextEdit should start after coldbox:setting:, got %+v", item.TextEdit)
	}

	// 4. Completion inside inject="coldbox:" DSL
	line4 := routeLineAt(handlerSrc, 4)
	colDSL := uint32(strings.Index(line4, "coldbox:") + len("coldbox:"))

	dslItems := settingsCompleteAt(t, s, docURI, 4, colDSL, "")
	if _, ok := dslItems["coldbox:setting:"]; !ok {
		t.Errorf("inject=\"coldbox:\" missing coldbox:setting: (got %v)", mapKeys(dslItems))
	}

	// 5. Completion inside getModuleSettings("")
	line10 := routeLineAt(handlerSrc, 10)

	modItems := settingsCompleteAt(t, s, docURI, 10, uint32(strings.Index(line10, `""`)+1), "")
	if _, ok := modItems["cbauth"]; !ok {
		t.Errorf("getModuleSettings(\"\") missing cbauth: %v", mapKeys(modItems))
	}

	// 6. Dot completion after getModuleSettings("cbauth").
	line13 := routeLineAt(handlerSrc, 13)
	dotCol := uint32(strings.Index(line13, `").`) + 3)

	dotItems := settingsCompleteAt(t, s, docURI, 13, dotCol, ".")
	for _, want := range []string{"userServiceClass", "sessionStorage"} {
		if _, ok := dotItems[want]; !ok {
			t.Errorf("getModuleSettings(\"cbauth\"). missing %q: %v", want, mapKeys(dotItems))
		}
	}

	// 7. Dot completion after injected moduleSettings property `auth.`
	line14 := routeLineAt(handlerSrc, 14)
	authDotCol := uint32(strings.Index(line14, `auth.`) + len(`auth.`))

	authDotItems := settingsCompleteAt(t, s, docURI, 14, authDotCol, ".")
	if _, ok := authDotItems["sessionStorage"]; !ok {
		t.Errorf("auth. missing sessionStorage: %v", mapKeys(authDotItems))
	}
}

func TestColdBoxSettingsDefinitionAndHover(t *testing.T) {
	root, coldBoxPath, modulePath := createColdBoxSettingsWorkspace(t)
	s := setupSettingsTestServer(t, root, []string{"coldbox"})

	handlerPath := filepath.Join(root, "handlers", "Main.cfc")
	handlerSrc := coldBoxSettingsHandlerSrc()
	docURI := fileuri.To(handlerPath)
	s.setDocument(docURI, handlerSrc)

	wantURI := fileuri.To(coldBoxPath)
	wantModURI := fileuri.To(modulePath)

	// 1. Go-to-definition on getSetting("apiUrl") returns base + development override
	line8 := routeLineAt(handlerSrc, 8)

	locs := settingsDefinitionAt(t, s, docURI, 8, uint32(strings.Index(line8, "apiUrl")+2))
	if len(locs) != 2 {
		t.Fatalf("definition(apiUrl) = %d locations, want 2 (base + development override): %+v", len(locs), locs)
	}

	if locs[0].URI != wantURI || locs[0].Range.Start.Line != 8 {
		t.Errorf("base apiUrl loc = %+v, want %s line 8", locs[0], wantURI)
	}

	if locs[1].URI != wantURI || locs[1].Range.Start.Line != 24 {
		t.Errorf("override apiUrl loc = %+v, want %s line 24", locs[1], wantURI)
	}

	// 2. Hover on getSetting("apiUrl") shows literal value + override
	hoverAPI := settingsHoverAt(t, s, docURI, 8, uint32(strings.Index(line8, "apiUrl")+2))
	for _, substr := range []string{"ColdBox setting", "apiUrl", "https://api.example.com", "development", "http://localhost:8080"} {
		if !strings.Contains(hoverAPI, substr) {
			t.Errorf("hover(apiUrl) missing %q:\n%s", substr, hoverAPI)
		}
	}

	// 3. Hover on getSetting("mailer") notes component type
	line9 := routeLineAt(handlerSrc, 9)

	hoverMailer := settingsHoverAt(t, s, docURI, 9, uint32(strings.Index(line9, "mailer")+2))
	if !strings.Contains(hoverMailer, "models.Mailer") {
		t.Errorf("hover(mailer) missing component type models.Mailer:\n%s", hoverMailer)
	}

	// 4. Go-to-definition on inject="coldbox:setting:appName"
	line1 := routeLineAt(handlerSrc, 1)

	appLocs := settingsDefinitionAt(t, s, docURI, 1, uint32(strings.Index(line1, "appName")+2))
	if len(appLocs) != 1 || appLocs[0].URI != wantURI || appLocs[0].Range.Start.Line != 3 {
		t.Errorf("definition(inject appName) = %+v, want %s line 3", appLocs, wantURI)
	}

	// 5. Go-to-definition on inject="coldbox:moduleSettings:cbauth" -> ModuleConfig.cfc
	line2 := routeLineAt(handlerSrc, 2)

	modLocs := settingsDefinitionAt(t, s, docURI, 2, uint32(strings.Index(line2, "cbauth")+2))
	if len(modLocs) != 1 || modLocs[0].URI != wantModURI {
		t.Errorf("definition(inject moduleSettings:cbauth) = %+v, want %s", modLocs, wantModURI)
	}

	// 6. Go-to-definition on getModuleSettings("cbauth").userServiceClass -> both ModuleConfig + ColdBox override
	line11 := routeLineAt(handlerSrc, 11)

	modKeyLocs := settingsDefinitionAt(t, s, docURI, 11, uint32(strings.Index(line11, "userServiceClass")+3))
	if len(modKeyLocs) != 2 {
		t.Fatalf("definition(cbauth.userServiceClass) = %d locs, want 2: %+v", len(modKeyLocs), modKeyLocs)
	}

	// 7. Go-to-definition on inject="coldbox:setting:userServiceClass@cbauth"
	line3 := routeLineAt(handlerSrc, 3)

	injKeyLocs := settingsDefinitionAt(t, s, docURI, 3, uint32(strings.Index(line3, "userServiceClass")+2))
	if len(injKeyLocs) != 2 {
		t.Errorf("definition(userServiceClass@cbauth key) = %d locs, want 2", len(injKeyLocs))
	}

	injModLocs := settingsDefinitionAt(t, s, docURI, 3, uint32(strings.Index(line3, "@cbauth")+2))
	if len(injModLocs) != 1 || injModLocs[0].URI != wantModURI {
		t.Errorf("definition(userServiceClass@cbauth module) = %+v, want %s", injModLocs, wantModURI)
	}

	// 8. Hover on injected moduleSettings property member `auth.sessionStorage`
	line12 := routeLineAt(handlerSrc, 12)

	hoverAuthKey := settingsHoverAt(t, s, docURI, 12, uint32(strings.Index(line12, "sessionStorage")+2))
	if !strings.Contains(hoverAuthKey, "cbstorages@cbstorages") {
		t.Errorf("hover(auth.sessionStorage) missing literal value:\n%s", hoverAuthKey)
	}
}

func TestWheelsSettingsCompletionDefinitionHover(t *testing.T) {
	root := t.TempDir()

	basePath := writeSettingsFixture(t, root, "config/settings.cfm", `<cfscript>
	set(
		dataSourceName = "app_dsn",
		sendEmailOnError = false
	);
</cfscript>
`)
	prodPath := writeSettingsFixture(t, root, "config/production/settings.cfm", `<cfset set(sendEmailOnError = true)>
`)

	s := setupSettingsTestServer(t, root, []string{"wheels"})

	ctrlPath := filepath.Join(root, "controllers", "Users.cfc")
	ctrlSrc := strings.Join([]string{
		`component {`,
		`	function index() {`,
		`		var dsn = get("");`,
		`		var mail = get("sendEmailOnError");`,
		`		var other = cache.get("");`,
		`	}`,
		`}`,
	}, "\n")

	docURI := fileuri.To(ctrlPath)
	s.setDocument(docURI, ctrlSrc)

	// 1. Completion inside bare get("")
	line2 := routeLineAt(ctrlSrc, 2)

	items := settingsCompleteAt(t, s, docURI, 2, uint32(strings.Index(line2, `""`)+1), "")
	for _, want := range []string{"dataSourceName", "sendEmailOnError"} {
		if _, ok := items[want]; !ok {
			t.Errorf("Wheels get(\"\") missing %q: %v", want, mapKeys(items))
		}
	}

	// 2. Member call `cache.get("")` must NOT offer Wheels global settings
	line4 := routeLineAt(ctrlSrc, 4)

	memberItems := settingsCompleteAt(t, s, docURI, 4, uint32(strings.Index(line4, `""`)+1), "")
	if _, ok := memberItems["dataSourceName"]; ok {
		t.Errorf("cache.get(\"\") should not suggest Wheels settings")
	}

	// 3. Go-to-definition on get("sendEmailOnError") returns base + production override
	line3 := routeLineAt(ctrlSrc, 3)

	locs := settingsDefinitionAt(t, s, docURI, 3, uint32(strings.Index(line3, "sendEmailOnError")+2))
	if len(locs) != 2 {
		t.Fatalf("definition(sendEmailOnError) = %d locs, want 2: %+v", len(locs), locs)
	}

	if locs[0].URI != fileuri.To(basePath) || locs[1].URI != fileuri.To(prodPath) {
		t.Errorf("unexpected Wheels definition URIs: %+v", locs)
	}

	// 4. Hover shows base false + production true override
	hover := settingsHoverAt(t, s, docURI, 3, uint32(strings.Index(line3, "sendEmailOnError")+2))
	for _, substr := range []string{"Wheels setting", "sendEmailOnError", "false", "production", "true"} {
		if !strings.Contains(hover, substr) {
			t.Errorf("Wheels hover missing %q:\n%s", substr, hover)
		}
	}
}

func TestFrameworkSettingsPresetGatingAndLiveInvalidation(t *testing.T) {
	root, coldBoxPath, _ := createColdBoxSettingsWorkspace(t)

	// Without frameworks preset, getSetting("") must not return ColdBox settings.
	plainServer := setupSettingsTestServer(t, root, nil)
	docURI := fileuri.To(filepath.Join(root, "handlers", "Main.cfc"))
	src := "component {\n\tfunction index() {\n\t\tvar a = getSetting(\"\");\n\t}\n}\n"
	plainServer.setDocument(docURI, src)

	col := uint32(strings.Index(routeLineAt(src, 2), `""`) + 1)
	if items := settingsCompleteAt(t, plainServer, docURI, 2, col, ""); items["appName"].Label != "" {
		t.Errorf("plain CFML server should not offer ColdBox settings")
	}

	// With coldbox preset, editing ColdBox.cfc in memory immediately invalidates the cache.
	cbServer := setupSettingsTestServer(t, root, []string{"coldbox"})
	cbServer.setDocument(docURI, src)

	if items := settingsCompleteAt(t, cbServer, docURI, 2, col, ""); items["liveAdded"].Label != "" {
		t.Fatalf("unexpected liveAdded before edit")
	}

	cbURI := fileuri.To(coldBoxPath)
	cbServer.setDocument(cbURI, `component {
	function configure() {
		settings = { liveAdded: "yes" };
	}
}
`)

	if items := settingsCompleteAt(t, cbServer, docURI, 2, col, ""); items["liveAdded"].Label != "liveAdded" {
		t.Errorf("expected liveAdded after in-memory ColdBox.cfc edit, got %v", mapKeys(items))
	}
}

func mapKeys(m map[string]protocol.CompletionItem) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}
