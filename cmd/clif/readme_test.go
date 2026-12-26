package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The README and the command's own help name every tool clif mcp has.
func TestTheReadmeNamesEveryMCPTool(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}

	source, err := os.ReadFile("../../internal/codemap/mcp/tools.go")
	if err != nil {
		t.Fatal(err)
	}

	names := regexp.MustCompile(`(?m)^\s+Name:\s+"([a-z_]+)"`).FindAllSubmatch(source, -1)
	if len(names) < 20 {
		t.Fatalf("found %d tools; has their definition moved?", len(names))
	}

	for _, n := range names {
		name := string(n[1])
		if !strings.Contains(string(readme), "`"+name+"`") {
			t.Errorf("README.md does not name %s", name)
		}

		if !strings.Contains(mcpUsage, name) {
			t.Errorf("clif mcp --help does not name %s", name)
		}
	}
}
