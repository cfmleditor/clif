package server

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
)

// A codemap block holding only hideUtility was dropped by the editor's server,
// and kept by the command line.
func TestACodeMapBlockOfOnlyHideUtilityIsKept(t *testing.T) {
	srv := NewServer(&messageConn{}, cflog.NewLogger(false))
	srv.applyConfig(config.Resolve(&config.JSON{CodeMap: config.CodeMap{HideUtility: true}}, t.TempDir()))

	if !srv.CodeMap.HideUtility {
		t.Error("hideUtility was dropped")
	}
}

// The editor's tabSize is the indent when the config states none: the default
// of 4 used to stand for a stated width.
func TestTheEditorsTabSizeFillsInForIndentWidth(t *testing.T) {
	const src = "component {\n\tfunction f() {\n\t\tx = 1;\n\t}\n}\n"

	two, off := 2, 0

	for _, tc := range []struct {
		name  string
		width *int
		tab   uint32
		want  string
	}{
		{"unset, the editor's", nil, 3, "\n   function f"},
		{"unset, and no tabSize", nil, 0, "\n    function f"},
		{"set", &two, 3, "\n  function f"},
		{"a width that is ignored", &off, 3, "\n   function f"},
	} {
		cfg := config.Resolve(&config.JSON{Formatting: &config.Formatting{IndentWidth: tc.width}}, t.TempDir()).Formatting

		got, err := formatDocument(src, protocol.FormattingOptions{InsertSpaces: true, TabSize: tc.tab}, &cfg)
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: want %q in\n%s", tc.name, tc.want, got)
		}
	}
}
