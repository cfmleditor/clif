package resolve

import (
	"testing"

	"github.com/cfmleditor/clif/internal/config"
)

// A handler in a folder of folders below handlers/ is an EventHandler as one
// directly there is, and its view reads the prc it sets.
func TestAHandlerInAnyFolderIsAHandler(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"models/Thing.cfc": `component { function go(){} }`}
	depths := []string{"", "po/", "a/b/", "a/b/c/d/"}

	for _, at := range depths {
		files["handlers/"+at+"Orders.cfc"] = `component {
	function index( event, rc, prc ) {
		prc.thing = new models.Thing();
		event.setView( "` + at + `orders/index" );
		relocate( "main.index" );
		nowhere();
	}
}`
		files["views/"+at+"orders/index.cfm"] = `<cfoutput>#prc.thing.go()# #prc.thing.nope()#</cfoutput>`
	}

	writeFiles(t, dir, files)

	for _, at := range depths {
		r := &Resolver{ImplicitExtends: config.ImplicitExtends([]string{"coldbox"})}
		expectReasons(t, reasonsWith(t, r, dir, "handlers/"+at+"Orders.cfc"), map[string]string{"relocate": "", "nowhere": "not found in extends chain"})
		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "views/"+at+"orders/index.cfm"), map[string]string{
			"prc.thing.go": "", "prc.thing.nope": "method 'nope' not found in Thing",
		})
	}
}
