package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// renamedPage is the text of a page beside a folder inc that holds side.cfm,
// once that file is renamed as given.
func renamedPage(t *testing.T, page, to string) string {
	t.Helper()

	s, doc, _ := calledWorkspace(t, [][2]string{{"page.cfm", page}, {"inc/side.cfm", "<p></p>"}, {"Application.cfc", `component { this.customTagPaths = expandPath( "./inc" ); }`}})
	at := func(name string) string { return strings.Replace(string(doc), "page.cfm", name, 1) }

	result, err := s.handleWillRenameFiles(context.Background(), mustMarshal(protocol.RenameFilesParams{Files: []protocol.FileRename{{OldURI: at("inc/side.cfm"), NewURI: at(to)}}}))
	if err != nil {
		t.Fatal(err)
	}

	if w, ok := result.(*protocol.WorkspaceEdit); ok && w != nil {
		for _, e := range slices.Backward(w.Changes[doc]) {
			page = page[:e.Range.Start.Character] + e.NewText + page[e.Range.End.Character:]
		}
	}

	return page
}

// These kept the old path, and the page then failed.
func TestRenamingATemplateUpdatesWhatRunsIt(t *testing.T) {
	for _, c := range []struct {
		page    string
		changes bool
	}{
		{`<cfmodule template="inc/side.cfm" a="1">`, true},
		{`<cferror type="request" template="inc/side.cfm">`, true},
		{`<cfscript>include template="inc/side.cfm" runonce=true;</cfscript>`, true},
		{`<cfscript>module template="inc/side.cfm" a=1;</cfscript>`, true},
		{`<cfscript>cfmodule( template="inc/side.cfm", a=1 );</cfscript>`, true},
		{`<cfinclude template="./inc/side.cfm">`, true},
		// A custom tag's own attribute, a path that goes on, and a link, which
		// a browser reads from the page's address.
		{`<cf_x template="inc/side.cfm">`, false},
		{`<cfscript>include "inc/side.cfm" & x;</cfscript>`, false},
		{`<a href="inc/side.cfm">`, false},
	} {
		for _, to := range []string{"inc/menu.cfm", "top/side.cfm"} {
			want := c.page
			if c.changes {
				want = strings.Replace(c.page, "inc/side.cfm", to, 1)
			}

			if got := renamedPage(t, c.page, to); got != want {
				t.Errorf("to %s\n got %s\nwant %s", to, got, want)
			}
		}
	}

	if got := renamedPage(t, `<cfinclude template="inc\side.cfm">`, "inc/menu.cfm"); got != `<cfinclude template="inc/menu.cfm">` {
		t.Errorf("got %s", got)
	}
}

// Renaming a custom tag's file left its calls naming nothing.
func TestRenamingACustomTagsFileRenamesItsCalls(t *testing.T) {
	const page = `<cfimport taglib="inc" prefix="ui"><cf_side a="side"><b>side</b></cf_side><ui:Side/><cfmodule name="side"><cfscript>cf_side( side=1 );</cfscript><cf_sideways>`

	want := `<cfimport taglib="inc" prefix="ui"><cf_menu a="side"><b>side</b></cf_menu><ui:menu/><cfmodule name="menu"><cfscript>cf_menu( side=1 );</cfscript><cf_sideways>`
	if got := renamedPage(t, page, "inc/menu.cfm"); got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}

	// A tag cannot be called by this name.
	if got := renamedPage(t, page, "inc/side-menu.cfm"); got != page {
		t.Errorf("got %s", got)
	}
}

func TestATemplatePathIsOpenedHoweverItIsWritten(t *testing.T) {
	for _, page := range []string{
		`<cfinclude template = "inc/si|de.cfm">`,
		`<cflocation url="inc/si|de.cfm?a=1##top" addtoken="false">`,
		`<a href="inc/si|de.cfm?id=#x#">`,
		`<cfset x = expandPath( "inc/si|de.cfm" )>`,
		`<cfscript>location( url = "inc/si|de.cfm" );</cfscript>`,
		`<cfscript>location( "inc/si|de.cfm" );</cfscript>`,
		`<cfscript>include( "inc/si|de.cfm" );</cfscript>`,
	} {
		s, _, at := calledWorkspace(t, [][2]string{{"page.cfm", strings.Replace(page, "|", "", 1)}, {"inc/side.cfm", "<p></p>"}})

		got, err := s.handleDefinition(context.Background(), at(page))
		if err != nil {
			t.Fatal(err)
		}

		if loc, ok := got.(protocol.Location); !ok || !strings.HasSuffix(string(loc.URI), "inc/side.cfm") {
			t.Errorf("%s: %v", page, got)
		}
	}
}

// Masa's modules call its admin's tags from folders of another application,
// where no template is found for them. Renaming only the calls that are found
// would break the rest; a name nothing shows to be the tag's is left.
func TestRenamingACustomTagRenamesCallsNotFound(t *testing.T) {
	for _, admin := range []string{"<cf_side>", "<b></b>"} {
		s, doc, _ := calledWorkspace(t, [][2]string{
			{"admin/index.cfm", admin},
			{"admin/Application.cfc", `component { this.customTagPaths = expandPath( "./tags" ); }`},
			{"admin/tags/side.cfm", "<p></p>"},
			{"modules/Application.cfc", "component { }"},
			{"modules/text.cfm", "<cf_side></cf_side><cf_other>"},
		})
		at := func(name string) string { return strings.Replace(string(doc), "admin/index.cfm", name, 1) }

		result, err := s.handleWillRenameFiles(context.Background(), mustMarshal(protocol.RenameFilesParams{Files: []protocol.FileRename{{OldURI: at("admin/tags/side.cfm"), NewURI: at("admin/tags/menu.cfm")}}}))
		if err != nil {
			t.Fatal(err)
		}

		found := 0

		if w, ok := result.(*protocol.WorkspaceEdit); ok && w != nil {
			for _, edits := range w.Changes {
				found += len(edits)
			}
		}

		if want := 3 * strings.Count(admin, "side"); found != want {
			t.Errorf("%s: %d edits, not %d", admin, found, want)
		}
	}
}
