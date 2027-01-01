package parser

import (
	"testing"

	"go.lsp.dev/uri"
)

func TestTablesNamedSkipsDoubledQuoteSQLLiterals(t *testing.T) {
	// Single-quoted CFML string containing a CFML-escaped SQL literal ''users''.
	// Without skipping ''...'' literals, `users` inside the literal was treated
	// as an alias/column match.
	sql := `'SELECT * FROM users WHERE kind = ''users'' AND status = ''it''''s users'''`
	ranges, alias := tablesNamed(sql, "users")

	if alias {
		t.Fatalf("expected alias=false for doubled-quote SQL literal, got true (ranges=%v)", ranges)
	}

	if len(ranges) != 1 {
		t.Fatalf("expected 1 table range (FROM users), got %d: %v", len(ranges), ranges)
	}

	if got := sql[ranges[0][0]:ranges[0][1]]; got != "users" {
		t.Fatalf("matched range = %q, want %q", got, "users")
	}
}

func TestFuncDeclaresLocalExcludesArguments(t *testing.T) {
	src := `component {
	function f(struct bag = {}, array items = []) {
		var own = {};
		return own;
	}
}`
	pr := Parse(uri.URI("file:///app/A.cfc"), src)

	scope, ok := pr.InnermostScopeAt(3)
	if !ok {
		t.Fatal("expected enclosing scope at line 3")
	}

	if pr.FuncDeclaresLocal(scope.Start, scope.End, "bag") {
		t.Error("defaulted struct param bag should not be FuncDeclaresLocal")
	}

	if pr.FuncDeclaresLocal(scope.Start, scope.End, "items") {
		t.Error("defaulted array param items should not be FuncDeclaresLocal")
	}

	if !pr.FuncHasArgument(scope.Start, scope.End, "items") {
		t.Error("expected FuncHasArgument(items) == true")
	}

	if !pr.FuncDeclaresLocal(scope.Start, scope.End, "own") {
		t.Error("expected FuncDeclaresLocal(own) == true")
	}
}
