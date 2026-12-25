package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
)

// A .cflintrc whose one include was misspelled left lint with no rules, and
// passed, without a word.
func TestRCProblems(t *testing.T) {
	for _, tc := range []struct{ rc, engine, want string }{
		{`{"includes": [{"code": "AVOID_USING_CFDUMP"}, {"code": "avoid_using_cfdump_tag"}]}`, "", "not a rule: AVOID_USING_CFDUMP"},
		// CFLint may have a rule clif does not.
		{`{"includes": [{"code": "AVOID_USING_CFDUMP"}]}`, config.LintEngineHybrid, ""},
		{`{"include": [{"code": "AVOID_USING_CFDUMP_TAG"}]}`, "", `the list is "includes"`},
		{`{"excludes": [{"name": "AVOID_USING_CFDUMP_TAG"}]}`, "", `1 of the rules it lists have no "code"`},
		{`{"rule": [], "output": [], "excludes": [{"code": "NOT_ONE_OF_OURS"}], "includes": [{"code": "AVOID_USING_CFDUMP_TAG", "messageText": "x"}]}`, "", ""},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(tc.rc), 0o600); err != nil {
			t.Fatal(err)
		}

		// Two files under one .cflintrc report it once.
		got := RCProblems([]string{filepath.Join(dir, "a.cfm"), filepath.Join(dir, "sub", "b.cfm")}, tc.engine)

		if tc.want == "" && len(got) > 0 || tc.want != "" && (len(got) != 1 || !strings.HasSuffix(got[0], tc.want)) {
			t.Errorf("%s: %q, want %q", tc.rc, got, tc.want)
		}
	}
}
