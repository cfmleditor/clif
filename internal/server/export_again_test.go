package server

import (
	"os"
	"path/filepath"
	"testing"

	"go.lsp.dev/protocol"
)

// TestAnExportCanRunAgainOnceItSaysItIsDone asks for the next report as soon as
// the message about the last one arrives: it was refused now and then, as still
// running.
func TestAnExportCanRunAgainOnceItSaysItIsDone(t *testing.T) {
	root := t.TempDir()

	for name, text := range map[string]string{
		".clif.json": `{"workspaceName":"again"}`,
		"User.cfc":   "component {\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	client := startWorkflowWithCapabilities(t, root, map[string]any{}, protocol.MethodWindowShowMessage)

	for range 50 {
		var ignored any

		client.call(protocol.MethodWorkspaceExecuteCommand, map[string]any{"command": "clif.exportLint"}, &ignored)
		client.waitForEvent(protocol.MethodWindowShowMessage, lintExported)
	}
}
