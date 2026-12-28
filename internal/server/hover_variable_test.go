package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/fileuri"
	"go.lsp.dev/protocol"
)

// shownHover is the text a hover answer shows, "" for none.
func shownHover(h any) string {
	hover, ok := h.(*protocol.Hover)
	if !ok || hover == nil {
		return ""
	}

	markup, ok := hover.Contents.(*protocol.MarkupContent)
	if !ok {
		return ""
	}

	return markup.Value
}

func TestHoverDescribesAName(t *testing.T) {
	root := t.TempDir()
	writeSettingsFixture(t, root, "models/Log.cfc", "component { function warn( required string msg ) {} }")
	writeSettingsFixture(t, root, "models/User.cfc", "component { function init( required numeric id ) {} }")
	writeSettingsFixture(t, root, "Base.cfc", "component {\n function init() {\n  variables.log = new models.Log();\n }\n}")

	s := newTestServer()
	s.WorkspaceFolders = []string{root}
	s.ComponentResolvers = []config.Resolver{{Match: `getService("$1")`, Resolve: "models.$1", Prefix: "getService"}}
	s.indexWorkspace()

	u := fileuri.To(filepath.Join(root, "Kid.cfc"))
	code := func(text string) string { return "```cfs\n" + text + "\n```" }

	for expr, want := range map[string]string{
		"x = ti¦tle":                         code("required string title"),
		"x = arguments.co¦unt":               code("numeric count=1"),
		"var to¦tal = 5":                     code("var total = 5"),
		"for ( var it¦em in [ 1 ] ) {}":      code("var item in [ 1 ]"),
		"x = variables.lo¦g":                 code("variables.log = new models.Log()") + "\n\nHolds `models.Log`  \nSet in `Base.cfc`, line 3",
		"x = si¦ze":                          code(`property name="size" type="numeric"`),
		"save( ti¦tle=\"a\" )":               code("required string title") + "\n\nArgument of `save()`",
		"save( \"a\", cou¦nt=2 )":            code("numeric count = 1") + "\n\nArgument of `save()`",
		"save( ti¦tle )":                     code("required string title"),
		"save( function() { ti¦tle = 1; } )": code("required string title"),
		"x = getService( \"Lo¦g\" )":         code("component models.Log") + "\n\n`models/Log.cfc`",
		"var m¦e = this":                     code("var me = this") + "\n\nHolds `Kid`",
		"if ( arguments.title == 1 ) { x = arguments.ti¦tle; }": code("required string title"),
		"save( { ti¦tle = 1 } )":                                "",
		"new models.User( i¦d=2 )":                              code("required numeric id") + "\n\nArgument of `init()`",
		"other( ti¦tle=1 )":                                     "",
		"save( \"a\", siz¦e=2 )":                                "",
		"x = \"ti¦tle\"":                                        "",
		"x = 1; // ti¦tle":                                      "",
		"x = { ti¦tle: 1 }":                                     "",
		"x = url.ti¦tle":                                        "",
		"x = url.sa¦ve":                                         "",
		"x = unkn¦own":                                          "",
		"x = new models.Lo¦g()":                                 code("component models.Log") + "\n\n`models/Log.cfc`",
		"x = new models.Us¦er( 1 )":                             code("any function init(required numeric id)") + "\n\n`models/User.cfc`",
		"x = createObject( \"models.Lo¦g\" )":                   code("component models.Log") + "\n\n`models/Log.cfc`",
		"x = new Le¦ft()":                                       "",
	} {
		at := openCursorDoc(t, s, u, strings.ReplaceAll("component extends=\"Base\" {\n property name=\"size\" type=\"numeric\";\n function save( required string title, numeric count=1 ) {\n  "+expr+";\n }\n}", "¦", "|"))

		h, err := s.handleHover(t.Context(), makeCall(t, "textDocument/hover", protocol.HoverParams{TextDocument: at.TextDocument, Position: at.Position}))
		if err != nil {
			t.Fatal(err)
		}

		if got := shownHover(h); got != want {
			t.Errorf("hover on %s = %q\nwant %q", expr, got, want)
		}
	}
}

func TestHeldNames(t *testing.T) {
	for component, want := range map[string]string{
		"models.Log":          "`models.Log`",
		"/app/models/Log.cfc": "`Log`",
		"$mock:models.Log":    "`models.Log`",
		"a.Event|b.Event":     "`a.Event` or `b.Event`",
	} {
		if got := heldNames(component); got != want {
			t.Errorf("heldNames(%s) = %s, want %s", component, got, want)
		}
	}
}
