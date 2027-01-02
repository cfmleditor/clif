package server

import (
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// A name with a letter outside a to z was read as the names either side of it,
// and a rename of one of those rewrote part of the longer name.
func TestRenameRefusesPartOfAnAccentedName(t *testing.T) {
	s, docURI := renameServer(t, "component {\n\tfunction f() {\n\t\tvar naïve = 1;\n\t\tvar ve = 2;\n\t\treturn naïve + ve;\n\t}\n"+
		"\tfunction g() {\n\t\tvar ok = 1; // naïve\n\t\treturn \"é#ok#é\" & ok;\n\t}\n}\n")

	for _, at := range [][2]uint32{{2, 7}, {2, 9}, {3, 7}, {4, 10}} {
		edit, err := renameTo(t, s, docURI, at[0], at[1], "foo")
		if err == nil || !strings.Contains(err.Error(), "longer name") {
			t.Errorf("rename at %v: %+v, %v, want it refused", at, edit, err)
		}
	}

	if got, err := prepareRename(t, s, docURI, 2, 7); err == nil {
		t.Errorf("prepareRename on part of a name answered %+v", got)
	}

	edit, err := renameTo(t, s, docURI, 7, 7, "foo")
	if err != nil || len(edit.Changes[docURI]) != 3 {
		t.Errorf("a name beside accented text: %+v, %v, want three edits", edit, err)
	}

	got, err := prepareRename(t, s, docURI, 7, 7)
	if ph, ok := got.(protocol.PrepareRenamePlaceholder); err != nil || !ok || ph.Placeholder != "ok" {
		t.Errorf("prepareRename: %+v, %v", got, err)
	}
}
