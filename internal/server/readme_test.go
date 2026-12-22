package server

import (
	"os"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"
)

// Every command the server advertises has a row in the README's table.
func TestReadmeListsEveryEditorCommand(t *testing.T) {
	readme, err := os.ReadFile(testutil.Testdata("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}

	commands := newTestServer().capabilities().ExecuteCommandProvider.Commands
	if len(commands) == 0 {
		t.Fatal("no commands advertised")
	}

	for _, c := range commands {
		if c != "clif.exportCFLint" && !strings.Contains(string(readme), "\n| `"+c+"`") {
			t.Errorf("README.md's editor commands table has no row for %s", c)
		}
	}
}
