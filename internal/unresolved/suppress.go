package unresolved

import (
	"sync"

	"github.com/cfmleditor/clif/internal/lint"
)

// SuppressCode is the rule code an inline suppression names to silence an
// unresolved call: `<!--- @CFLintIgnore UNRESOLVED --->` or
// `// @CFLintIgnore UNRESOLVED` on the line above the call, or
// `// cflint ignore:UNRESOLVED` on the call's own line. The comments are the
// lint engine's (lint.ParseFileSuppressions), with its scope rules: an annotation
// covers the next non-blank line and, for a tag spread over several lines, the
// whole tag.
const SuppressCode = "UNRESOLVED"

// suppressions holds the inline suppressions of each file a scan checked,
// parsed from the content scanFile read, so the file is not read again (and a
// file whose check panicked, with no entry here, keeps its finding).
type suppressions struct {
	mu     sync.Mutex
	byFile map[string]*lint.LineSuppressions
}

func newSuppressions() *suppressions {
	return &suppressions{byFile: map[string]*lint.LineSuppressions{}}
}

// add records file's suppressions. A nil set records nothing.
func (s *suppressions) add(file, content string) {
	if s == nil {
		return
	}

	parsed := lint.ParseFileSuppressions(file, content)

	s.mu.Lock()
	s.byFile[file] = parsed
	s.mu.Unlock()
}

// drop removes the calls an inline suppression in their file covers, and
// returns the rest and how many it removed.
func (s *suppressions) drop(calls []Call) ([]Call, int) {
	kept := calls[:0]

	for i := range calls {
		c := &calls[i]

		// Call.Line is 0-based; suppressions are keyed by 1-based line.
		if s.byFile[c.File].IsSuppressed(int(c.Line)+1, SuppressCode) {
			continue
		}

		kept = append(kept, *c)
	}

	return kept, len(calls) - len(kept)
}
