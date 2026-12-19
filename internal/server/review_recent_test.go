package server

import (
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/vfs"
)

type onlyFile struct {
	vfs.FS
	path, text string
}

func (f onlyFile) ReadFile(p string) ([]byte, error) {
	if p == f.path {
		return []byte(f.text), nil
	}

	return f.FS.ReadFile(p)
}

func TestReviewQueryColumnsReadThroughTheServersFS(t *testing.T) {
	s := newTestServer()
	u := uri.File("/nowhere/Dao.cfc")
	// The server asks for the URI's path, which is spelled differently on Windows.
	s.FS = onlyFile{FS: s.FS, path: fileuri.Path(u), text: `component {
	function all() { var q = queryNew("id,name"); return q; }
}`}

	if cols, ok := s.returnedQueryColumnsInFile(u, "all"); !ok || len(cols) != 2 {
		t.Errorf("columns %v, %v", cols, ok)
	}
}

// A template of markup alone takes a CFML comment, and a mention of
// @CFLintIgnore outside a comment is not a suppression to add to.
func TestReviewSuppressFixInMarkup(t *testing.T) {
	s := newTestServer()

	for name, tc := range map[string]struct {
		src  string
		line uint32
	}{
		"partial":    {"<div>\n\t<p>#url.id#</p>\n</div>\n", 1},
		"in a value": {"<cfset note = \"@CFLintIgnore FOO\">\n<cfset x = url.id>\n", 1},
	} {
		u := uri.File("/workspace/" + strings.ReplaceAll(name, " ", "_") + ".cfm")
		openDoc(t, s, u, tc.src)

		actions := quickFixesFor(t, s, u, []protocol.Diagnostic{{
			Range:  protocol.Range{Start: protocol.Position{Line: tc.line, Character: 1}, End: protocol.Position{Line: tc.line, Character: 4}},
			Code:   protocol.String("CFQUERYPARAM_REQ"),
			Source: protocol.NewOptional("lint"),
		}})
		if len(actions) != 1 {
			t.Fatalf("%s: actions %+v", name, actions)
		}

		if got := actions[0].Edit.Changes[u][0].NewText; !strings.Contains(got, "<!--- @CFLintIgnore CFQUERYPARAM_REQ --->") {
			t.Errorf("%s: inserts %q", name, got)
		}
	}
}

// A popped key is not kept alive by the queue's array.
func TestReviewDiagSenderClearsThePoppedSlot(t *testing.T) {
	q := &diagSender{latest: map[string]*protocol.PublishDiagnosticsParams{"a": {}, "b": {}}, order: []string{"a", "b"}}
	backing := q.order

	if _, ok := q.pop(); !ok || backing[0] != "" {
		t.Errorf("popped %v, slot %q", ok, backing[0])
	}
}
