package main

import (
	"strings"
	"testing"
)

// A file that was not parsed is a finding, so scan and check do not pass it.
func TestAFileThatIsNotParsedIsReported(t *testing.T) {
	errs := parseErrors("page.cfm", []byte(strings.Repeat("<!--- x\n", 2000)))

	if len(errs) != 1 || !strings.HasPrefix(errs[0].message, "not parsed") {
		t.Errorf("got %d errors, want one saying the file was not parsed: %v", len(errs), errs)
	}
}
