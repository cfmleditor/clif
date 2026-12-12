package server

import (
	"os"
	"path/filepath"
	"testing"

	"go.lsp.dev/protocol"
)

func TestResolveRoute_DeclarativeColdBoxAndREST(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "handlers"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "api"), 0o750); err != nil {
		t.Fatal(err)
	}

	routerSrc := `component {
	function configure() {
		route( "/api/users/:id" ).to( "users.show" );
	}
}
`
	handlerSrc := `component {
	function show(event, rc, prc) {
		return rc.id;
	}
}
`
	restSrc := `component rest="true" restpath="/orders" {
	remote struct function getOrder(required numeric id) httpmethod="GET" restpath="/{id}" {
		return {};
	}
}
`

	if err := os.WriteFile(filepath.Join(dir, "config", "Router.cfc"), []byte(routerSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	handlerPath := filepath.Join(dir, "handlers", "users.cfc")
	if err := os.WriteFile(handlerPath, []byte(handlerSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	restPath := filepath.Join(dir, "api", "Orders.cfc")
	if err := os.WriteFile(restPath, []byte(restSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}

	// ColdBox declarative route resolves to handlers/users.cfc#show
	res, err := s.handleResolveRoute([]protocol.LSPAny{[]byte(`"/api/users/42"`)})
	if err != nil {
		t.Fatalf("handleResolveRoute ColdBox: %v", err)
	}

	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("unexpected ColdBox result type %T", res)
	}

	targets, ok := m["targets"].([]any)
	if !ok || len(targets) != 1 {
		t.Fatalf("expected 1 ColdBox target, got %+v", m["targets"])
	}

	first, ok := targets[0].(map[string]any)
	if !ok {
		t.Fatalf("unexpected target type %T", targets[0])
	}

	if first["path"] != handlerPath || first["method"] != "show" || first["framework"] != "coldbox" {
		t.Fatalf("unexpected ColdBox target: %+v", first)
	}

	// Native CFML REST route resolves to api/Orders.cfc#getOrder
	res, err = s.handleResolveRoute([]protocol.LSPAny{[]byte(`"GET /orders/99"`)})
	if err != nil {
		t.Fatalf("handleResolveRoute REST: %v", err)
	}

	m, ok = res.(map[string]any)
	if !ok {
		t.Fatalf("unexpected REST result type %T", res)
	}

	targets, ok = m["targets"].([]any)
	if !ok || len(targets) != 1 {
		t.Fatalf("expected 1 REST target, got %+v", m["targets"])
	}

	first, ok = targets[0].(map[string]any)
	if !ok {
		t.Fatalf("unexpected target type %T", targets[0])
	}

	if first["path"] != restPath || first["method"] != "getOrder" || first["framework"] != "rest" {
		t.Fatalf("unexpected REST target: %+v", first)
	}
}

func TestColdBoxHandlerBelongsToRouterWorkspace(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, root := range []string{a, b} {
		if err := os.Mkdir(filepath.Join(root, "handlers"), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(root, "handlers", "users.cfc"), []byte("component { function show() {} }"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(b, "Router.cfc"), []byte(`component { function configure(){ route("/users").to("users.show"); } }`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, roots := range [][]string{{a, b}, {b, a}} {
		s := newTestServer()
		s.WorkspaceFolders = roots
		result := s.resolveDeclarativeRoute("/users")

		targets, ok := result["targets"].([]any)
		if !ok || len(targets) != 1 {
			t.Fatalf("unexpected targets: %v", result)
		}

		first, ok := targets[0].(map[string]any)
		if !ok || first["path"] != filepath.Join(b, "handlers", "users.cfc") {
			t.Errorf("roots %v got %v, want handler under %s", roots, targets, b)
		}
	}
}

func TestColdBoxMissingHandlerKeepsRouter(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(a, "handlers"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(a, "handlers", "users.cfc"), []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	router := filepath.Join(b, "Router.cfc")
	if err := os.WriteFile(router, []byte(`component { function configure(){ route("/users").to("users.show"); } }`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, roots := range [][]string{{a, b}, {b, a}} {
		s := newTestServer()
		s.WorkspaceFolders = roots
		result := s.resolveDeclarativeRoute("/users")

		targets, ok := result["targets"].([]any)
		if !ok || len(targets) != 1 {
			t.Fatalf("unexpected targets: %v", result)
		}

		first, ok := targets[0].(map[string]any)
		if !ok || first["path"] != router {
			t.Errorf("roots %v got %v, want router %s", roots, targets, router)
		}
	}
}
