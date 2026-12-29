package unresolved

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestScanConcurrentVerboseWriter(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	var files []string

	for i := range 8 {
		p := filepath.Join(dir, "f"+string(rune('a'+i))+".cfc")
		src := "component {\n\tfunction run() {\n\t\treturn helper();\n\t}\n\tfunction helper() { return 1; }\n}\n"

		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	var buf bytes.Buffer

	rep := Scan(vfs.OS{}, files, files, &Options{Verbose: &buf})
	if rep.Err != nil {
		t.Fatalf("unexpected scan error: %v", rep.Err)
	}

	if buf.Len() == 0 {
		t.Fatal("expected verbose output to be written")
	}
}

func TestScanNilOptionsDoesNotPanic(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	p := filepath.Join(dir, "A.cfc")

	if err := os.WriteFile(p, []byte("component { function f() {} }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rep := Scan(vfs.OS{}, []string{p}, nil, nil)
	if rep.Err != nil {
		t.Fatalf("unexpected scan error with nil options: %v", rep.Err)
	}
}
