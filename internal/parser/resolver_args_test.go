package parser_test

import (
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

func TestResolverMatchWithArgs(t *testing.T) {
	resolvers := []parser.Resolver{
		{Match: "_sqlHelper.getRemoteService", Resolve: "acmeweb.packages.acme.customobjects.webservice", Prefix: "_sqlHelper.getRemoteService"},
		{Match: "document", Resolve: "acmereporting.packages.reporting.itext", Prefix: "document"},
	}

	tests := []struct {
		expr string
		want string
	}{
		{"_sqlHelper.getRemoteService(name=\"Foo\")", "acmeweb.packages.acme.customobjects.webservice"},
		{"_sqlHelper.getRemoteService()", "acmeweb.packages.acme.customobjects.webservice"},
		{"createDocument(writer=foo)", ""}, // should NOT match "document" resolver
		{"document", "acmereporting.packages.reporting.itext"},
		{"document()", "acmereporting.packages.reporting.itext"},
	}

	for _, tt := range tests {
		got := parser.ResolveFromCall(tt.expr, resolvers)
		if got != tt.want {
			t.Errorf("ResolveFromCall(%q) = %q, want %q", tt.expr, got, tt.want)
		}
	}
}
