package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestRound4_ProjectConfigsNestedFolders(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	sub := filepath.Join(root, "sub")

	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}

	rootCfg := filepath.Join(root, ".clif.json")
	if err := os.WriteFile(rootCfg, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	subFile := filepath.Join(sub, "A.cfc")
	if err := os.WriteFile(subFile, []byte(`component {}`), 0o600); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(subFile)
	if err != nil {
		t.Fatal(err)
	}

	got := projectConfigs([]string{root, sub}, map[string]fileStamp{subFile: stampOf(info)})
	if _, ok := got[rootCfg]; !ok {
		t.Fatalf("expected nested workspace folders to discover parent root config %q, got %v", rootCfg, got)
	}
}

func TestRound4_ParseGraphFlagsRejectsBadNumbers(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"--workers", "0", "."},
		{"--workers", "-1", "."},
		{"--workers", "4foo", "."},
		{"--limit", "-5", "."},
		{"--limit", "10bar", "."},
	} {
		if _, err := parseGraphFlags(args); err == nil {
			t.Errorf("parseGraphFlags(%v) succeeded, want error", args)
		}
	}
}

func TestRound4_WriteRouteMarkdownOnlyUnresolvedDeclarative(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	decl := []declarativeRouteFinding{
		{Framework: "coldbox", Method: "GET", Pattern: "/ok", Target: "Main.ok()", Resolved: true, File: "Router.cfc", Line: 1},
		{Framework: "coldbox", Method: "GET", Pattern: "/bad", Handler: "Missing", Action: "index", Resolved: false, File: "Router.cfc", Line: 2},
	}

	if err := writeRouteMarkdown(&buf, nil, nil, decl, 0, true, 0); err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	if strings.Contains(out, "/ok") {
		t.Fatalf("expected resolved declarative route /ok to be omitted with onlyUnresolved=true:\n%s", out)
	}

	if !strings.Contains(out, "/bad") {
		t.Fatalf("expected unresolved declarative route /bad to be present:\n%s", out)
	}
}

func TestRound4_CheckRegularRejectsDirAndAcceptsFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	f := filepath.Join(dir, "A.cfc")

	if err := os.WriteFile(f, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := vfs.CheckRegular(f); err != nil {
		t.Fatalf("CheckRegular(file) = %v, want nil", err)
	}

	if err := vfs.CheckRegular(dir); err == nil {
		t.Fatal("CheckRegular(dir) = nil, want error")
	}
}
