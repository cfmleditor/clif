package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

func TestRound4_MidFileScriptInjectedDefinitionAndCompletion(t *testing.T) {
	dir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(dir, "models"), 0o750); err != nil {
		t.Fatal(err)
	}

	userPath := filepath.Join(dir, "models", "UserService.cfc")
	if err := os.WriteFile(userPath, []byte("component {\n\tfunction get() {}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pad := strings.Repeat("// padding line for mid-file window classification\n", 150)
	handlerPath := filepath.Join(dir, "Handler.cfc")
	handlerSrc := "component {\n" + pad + "\tfunction run() {\n\t\tvar s = getInstance(\"UserService\");\n\t}\n}\n"

	if err := os.WriteFile(handlerPath, []byte(handlerSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	docURI := cfpath.ToURI(handlerPath)
	openDoc(t, s, docURI, handlerSrc)

	lines := parser.NewLineTable(handlerSrc)
	pos := rangePositioner(handlerSrc, lines)(strings.Index(handlerSrc, "UserService") + 2)

	if got := s.injectedFileAt(handlerSrc, int(pos.Line), byteCol(handlerSrc, int(pos.Line), pos.Character), docURI); !cfpath.SamePath(got, userPath) {
		t.Fatalf("injectedFileAt mid-file script = %q, want %q", got, userPath)
	}

	items := s.namedItems(handlerSrc, docURI, pos, byteCol(handlerSrc, int(pos.Line), pos.Character))
	found := false

	for _, it := range items {
		if it.Label == "UserService" {
			found = true
		}
	}

	if !found {
		t.Fatalf("namedItems mid-file script did not offer UserService; got %d items", len(items))
	}
}

func TestRound4_ArgumentRenameRefusesBIFAndInheritedMethodCall(t *testing.T) {
	// Untyped argument calling a BIF (`len`).
	_, err := renameArgumentIn(t, map[string]string{
		"Svc.cfc": "component {\n\tfunction f( ¦len ) { return len( len ); }\n}\n",
	})
	if err == nil {
		t.Fatal("expected refusal when argument is called and matches BIF len")
	}

	// Untyped argument calling an inherited method (`helper` in Base.cfc).
	_, err = renameArgumentIn(t, map[string]string{
		"Base.cfc": "component {\n\tfunction helper() { return 1; }\n}\n",
		"Sub.cfc":  "component extends=\"Base\" {\n\tfunction f( ¦helper ) { return helper(); }\n}\n",
	})
	if err == nil {
		t.Fatal("expected refusal when argument is called and matches inherited method helper()")
	}
}

func TestRound4_ArgumentRenameOnInterfaceMethod(t *testing.T) {
	got, err := renameArgumentIn(t, map[string]string{
		"ISvc.cfc": "interface {\n\tpublic void function save( required numeric ¦x );\n}\n",
		"Svc.cfc":  "component implements=\"ISvc\" {\n\tpublic void function save( required numeric x ) { return x; }\n}\n",
	})
	if err != nil {
		t.Fatalf("expected interface method argument rename to succeed, got %v", err)
	}

	if !strings.Contains(got["ISvc.cfc"], "required numeric N") {
		t.Fatalf("interface param not renamed: %s", got["ISvc.cfc"])
	}

	if !strings.Contains(got["Svc.cfc"], "required numeric N") {
		t.Fatalf("implementing param not renamed: %s", got["Svc.cfc"])
	}
}

func TestRound4_NonArgumentCursorDoesNotHijackRename(t *testing.T) {
	dir := t.TempDir()
	userSrc := "component {\n\tfunction x() { return 1; }\n}\n"
	callerSrc := "component {\n\tfunction f( x ) {\n\t\tvar dump = arguments;\n\t\tvar s = { x: 1 };\n\t\tvar u = new User();\n\t\treturn u.x();\n\t}\n}\n"

	userPath := filepath.Join(dir, "User.cfc")
	callerPath := filepath.Join(dir, "Caller.cfc")

	if err := os.WriteFile(userPath, []byte(userSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(callerPath, []byte(callerSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	callerURI := cfpath.ToURI(callerPath)
	openDoc(t, s, callerURI, callerSrc)

	lines := parser.NewLineTable(callerSrc)
	posOf := rangePositioner(callerSrc, lines)

	// Cursor on struct key `{ x: 1 }` must not return an argument refusal error.
	keyPos := posOf(strings.Index(callerSrc, "{ x:") + 2)
	if got, err := prepareRename(t, s, callerURI, keyPos.Line, keyPos.Character); err != nil || got != nil {
		t.Fatalf("prepareRename on struct key = (%v, %v), want (nil, nil)", got, err)
	}

	// Cursor on `u.x()` must prepare cross-file method rename of User.x(), not refuse for f(x).
	callPos := posOf(strings.Index(callerSrc, "u.x()") + 2)

	got, err := prepareRename(t, s, callerURI, callPos.Line, callPos.Character)
	if err != nil || got == nil {
		t.Fatalf("prepareRename on u.x() = (%v, %v), want cross-file method rename target", got, err)
	}

	ph, ok := got.(protocol.PrepareRenamePlaceholder)
	if !ok || ph.Placeholder != "x" {
		t.Fatalf("placeholder = %#v, want PrepareRenamePlaceholder{Placeholder: \"x\"}", got)
	}
}

func TestRound4_OverrideFrameworkArgumentRefused(t *testing.T) {
	_, err := renameArgumentIn(t, map[string]string{
		"Base.cfc": "component {\n\tfunction run( ¦x ) { return x; }\n}\n",
		"Sub.cfc":  "component extends=\"Base\" {\n\tfunction run( x, event ) { return x; }\n}\n",
	})
	if err == nil {
		t.Fatal("expected refusal when override takes framework argument event")
	}
}

func TestRound4_FindInitArgNamedBounded(t *testing.T) {
	t.Parallel()

	// Unrelated statement after semicolon-less initArg call must not trigger refusal.
	noHit := "component {\n\tfunction configure() {\n\t\tbinder.map(\"Foo\").initArg(name=\"other\", value=1)\n\t\tvar x = 2\n\t}\n}\n"
	if at, ok := findInitArgNamed(noHit, "x"); ok {
		t.Fatalf("unexpected hit at %d for unrelated x after initArg", at)
	}

	// Commented initArg must not trigger refusal.
	commented := "component {\n\t// binder.map(\"Foo\").initArg(name=\"x\", value=1)\n}\n"
	if at, ok := findInitArgNamed(commented, "x"); ok {
		t.Fatalf("unexpected hit at %d for commented initArg", at)
	}

	// Real initArguments struct and initArg call must match.
	hit1 := "component {\n\tfunction f() { wirebox.getInstance(name=\"Foo\", initArguments={ x: 1 }); }\n}\n"
	if _, ok := findInitArgNamed(hit1, "x"); !ok {
		t.Fatal("expected hit for initArguments={ x: 1 }")
	}

	hit2 := "component {\n\tfunction f() { binder.map(\"Foo\").initArg(name=\"x\", value=1); }\n}\n"
	if _, ok := findInitArgNamed(hit2, "x"); !ok {
		t.Fatal("expected hit for initArg(name=\"x\")")
	}
}

var _ protocol.Position
