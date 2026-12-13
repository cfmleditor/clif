//go:build ignore

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNegativeTestSection(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "DemoSpec.cfc")
	src := `d.missing();
 fail("expected an exception for missing method");
 } catch(any e) {
 }`
	if err := os.WriteFile(file, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	fs := []finding{{File: file, Function: "missing", Reason: "unresolved"}}
	got := negativeTestSection(root, fs)
	if !strings.Contains(got, "DemoSpec.cfc:1") || fs[0].Reason != "unresolved" {
		t.Fatal(got)
	}
	for _, s := range []string{strings.Replace(src, "missing method", "invalid input", 1), strings.Replace(src, "catch", "other", 1), "d.missing();"} {
		if expectedMissingCall(strings.Split(s, "\n"), 0, "missing") {
			t.Fatal(s)
		}
	}
	if negativeTestSection("", fs) != "" || negativeTestSection(t.TempDir(), fs) != "" {
		t.Fatal("unrelated root")
	}
}

func TestPatternsAcrossScans(t *testing.T) {
	old := relRoot
	defer func() { relRoot = old }()

	b := make(batches)
	b.add("old", []finding{{Function: "unknown"}})

	if b.markdown() != "" {
		t.Fatal("legacy reports have no method evidence")
	}

	var fs []finding

	data := []byte(`[
	{"file":"/one/a.cfc","category":"variable","variable":"Svc","methodEvidence":{"function":"first","relationship":"receiver","nameStatus":"unique"}},
	{"file":"/one/a.cfc","category":"variable","variable":"svc","methodEvidence":{"function":"second","relationship":"receiver","nameStatus":"unique"}},
	{"file":"/one/a.cfc","category":"method","methodEvidence":{"function":"missing","relationship":"binding","nameStatus":"none"}}
	]`)
	if err := json.Unmarshal(data, &fs); err != nil {
		t.Fatal(err)
	}

	relRoot = "/one"

	b.add("one", fs)

	relRoot = "/two"
	fs[0].File = "/two/a.cfc"
	b.add("two", fs[:1])

	want := "| receiver / unique | 3 | 2 × one/a.cfc · svc<br>1 × two/a.cfc · svc |\n| binding / none | 1 | 1 × one/a.cfc · missing() |"
	if got := b.markdown(); !strings.Contains(got, want) {
		t.Fatal(got)
	}
}
