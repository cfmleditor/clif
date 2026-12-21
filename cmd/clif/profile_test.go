package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestProfilesSurviveAFailingExitStatus: clif lint exits 1 when it finds
// something, and the profiles asked for must be written all the same.
func TestProfilesSurviveAFailingExitStatus(t *testing.T) {
	if file := os.Getenv("CLIF_TEST_PROFILE_LINT"); file != "" {
		os.Args = []string{"clif", "lint", file}

		os.Exit(runMain())
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "a.cfm")

	if err := os.WriteFile(file, []byte("<cfset x = 1>\n<cfabort>\n<cfdump var=\"#x#\">\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cpu, mem := filepath.Join(dir, "cpu.prof"), filepath.Join(dir, "mem.prof")

	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestProfilesSurviveAFailingExitStatus$")

	cmd.Env = append(os.Environ(), "CLIF_TEST_PROFILE_LINT="+file, "CLIF_CPUPROFILE="+cpu, "CLIF_MEMPROFILE="+mem)

	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != exitCFLintFindings {
		t.Fatalf("lint ended with %v, want exit status %d:\n%s", err, exitCFLintFindings, out)
	}

	for _, path := range []string{cpu, mem} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Errorf("%s was not written (%v)", filepath.Base(path), err)
		}
	}
}
