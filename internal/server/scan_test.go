package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/language"
	"go.lsp.dev/protocol"
)

type showMessageWaitConn struct {
	fakeConn

	done chan string
}

func (c *showMessageWaitConn) Notify(_ context.Context, method string, params any) error {
	if p, ok := params.(*protocol.ShowMessageParams); ok && method == protocol.MethodWindowShowMessage {
		select {
		case c.done <- p.Message:
		default:
		}
	}

	return nil
}

func TestExecuteCommandScanWorkspace(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "good.cfm"), []byte("<cfoutput>hello</cfoutput>"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "bad.cfm"), []byte("<cfoutput><cfif>unclosed"), 0o644)

	conn := &showMessageWaitConn{done: make(chan string, 1)}
	srv := newTestServer()
	srv.conn = conn
	srv.WorkspaceFolders = []string{dir}

	req := makeCall(t, protocol.MethodWorkspaceExecuteCommand, protocol.ExecuteCommandParams{
		Command: "clif.scanWorkspace",
	})

	if _, err := srv.handleExecuteCommand(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	msg := <-conn.done
	if !strings.Contains(msg, "Scan complete:") {
		t.Errorf("unexpected scan message: %q", msg)
	}
}

func TestCollectErrorDiagnostics(t *testing.T) {
	src := []byte("<cfoutput><cfif>unclosed")

	tree := language.Parse(language.CFML, src, nil)
	defer tree.Close()

	if !tree.RootNode().HasError() {
		t.Skip("test source does not produce parse errors")
	}

	diags := collectErrorDiagnostics(tree.RootNode(), src)
	if len(diags) == 0 {
		t.Fatal("expected at least one diagnostic")
	}

	for _, d := range diags {
		if d.Severity != protocol.DiagnosticSeverityError {
			t.Errorf("expected error severity, got %v", d.Severity)
		}

		if src, _ := d.Source.Get(); src != "cfmleditor" {
			t.Errorf("expected source 'cfmleditor', got %q", src)
		}
	}
}

func TestScanWorkspaceWritesParseErrorReport(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "good.cfm"), []byte("<cfoutput>hello</cfoutput>\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "bad.cfm"), []byte("<cfoutput>\n<cfif>unclosed\n</cfoutput>\n"), 0o644)

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.scanWorkspace(context.Background(), "")

	reportPath := filepath.Join(dir, defaultParseErrorReport)

	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("expected parse error report at %s: %v", reportPath, err)
	}

	text := string(data)
	for _, want := range []string{"# Parse Errors", "## `bad.cfm`", "bad.cfm:", "```cfml"} {
		if !strings.Contains(text, want) {
			t.Errorf("report missing %q:\n%s", want, text)
		}
	}

	if strings.Contains(text, "good.cfm") {
		t.Errorf("clean file good.cfm should not appear in report:\n%s", text)
	}
}

func TestScanWorkspaceWritesReportToEditorRootNotWorkspacePaths(t *testing.T) {
	repo := t.TempDir()
	outside := t.TempDir()

	if err := os.WriteFile(filepath.Join(outside, "bad.cfm"), []byte("<cfoutput><cfif>unclosed"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newTestServer()
	srv.workspaceRoots = []string{repo}
	srv.WorkspaceFolders = []string{outside}
	srv.scanWorkspace(context.Background(), "")

	if _, err := os.Stat(filepath.Join(outside, defaultParseErrorReport)); err == nil {
		t.Errorf("scanWorkspace wrote report into untrusted workspacePath %s", outside)
	}

	if _, err := os.Stat(filepath.Join(repo, defaultParseErrorReport)); err != nil {
		t.Errorf("expected scanWorkspace report in opened editor root %s: %v", repo, err)
	}
}

// TestCollectErrorDiagnosticsNamesAStrayControlCharacter: a NUL in a
// JavaScript string fails the <script> holding it, and the diagnostic sits at
// the tag. It stays there, and its message says where the NUL is.
func TestCollectErrorDiagnosticsNamesAStrayControlCharacter(t *testing.T) {
	src := []byte("<cfoutput>\n<div>\n<script>\n\tvar a = 1;\n\tvar s = \"x\x00y\";\n</script>\n</div>\n</cfoutput>\n")

	tree := language.Parse(language.CFML, src, nil)
	defer tree.Close()

	diags := collectErrorDiagnostics(tree.RootNode(), src)
	if len(diags) == 0 {
		t.Fatal("no diagnostic for a <script> holding a NUL; the grammar now parses it, so pick a sample that fails")
	}

	const hint = "; the file contains a NUL byte (U+0000) at line 5, column 12"

	for _, d := range diags {
		if msg, _ := d.Message.(protocol.String); !strings.HasSuffix(string(msg), hint) {
			t.Errorf("message %q does not end %q", msg, hint)
		}
	}

	if start := diags[0].Range.Start; start.Line != 2 || start.Character != 0 {
		t.Errorf("first diagnostic at %d:%d (0-based), want 2:0 (the <script> tag)", start.Line, start.Character)
	}

	plain := []byte("<cfoutput><cfif>unclosed")

	ptree := language.Parse(language.CFML, plain, nil)
	defer ptree.Close()

	for _, d := range collectErrorDiagnostics(ptree.RootNode(), plain) {
		if msg, _ := d.Message.(protocol.String); strings.Contains(string(msg), "the file contains") {
			t.Errorf("a file with no control characters got message %q", msg)
		}
	}
}
