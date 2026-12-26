package server

import (
	"strings"
	"testing"

	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/route"
	"github.com/cfmleditor/clif/internal/testutil"
)

// routeServer is a server with a routing convention configured, which is what
// makes any of the route work happen at all.
func routeServer(t *testing.T) *Server {
	t.Helper()

	srv := newTestServer()
	srv.WorkspaceFolders = []string{testutil.Testdata()}
	srv.Features = config.ResolveFeatures(nil)
	srv.Routes = route.Config{
		Attributes:  []string{"data-view", "data-read"},
		QueryParams: []string{"do"},
		Functions:   []string{"redirect"},
		// Enabled() needs a source *and* somewhere to resolve to. Without a
		// controller or view template it returns false and every route path
		// below short-circuits — which is a test that passes whatever the code
		// does, the failure mode these tests exist to catch.
		Controllers: []route.ControllerRule{{Component: "models.${1}", Method: "${2}"}},
	}

	if !srv.Routes.Enabled() {
		t.Fatal("route config is not enabled; these tests would pass vacuously")
	}

	return srv
}

// A route lookup at the cursor must cost the same however long the document is.
//
// It did not: the scan covered the whole file and then kept only references on
// the cursor's line, so every other line was work thrown away and the file size
// decided how much. On a 64,000-line component that was three seconds for every
// go-to-definition, and the answer was usually nothing — which is why no test
// that checked the answer ever noticed.
//
// The same cursor, in the same first few lines, with a growing tail after it.
func TestRouteLookupDoesNotScaleWithDocumentSize(t *testing.T) {
	srv := routeServer(t)

	// The head is comfortably longer than the window on both sides of the
	// cursor, so both documents present a full window and the only difference
	// between them is content the window should never reach. A short head would
	// compare a small window against a full one and fail for that reason
	// instead, which is what the first version of this test did.
	pad := strings.Repeat("<cfset pad = \"a & b? c\">\n", 4*routeWindow)
	cursorLine := 4 * routeWindow
	head := pad + `<a data-view="admin.report.view">report</a>` + "\n" + pad
	tail := strings.Repeat("<cfset y = \"a & b? c\">\n", 20000)

	cost := func(content string) float64 {
		r := testing.Benchmark(func(b *testing.B) {
			for b.Loop() {
				srv.routeAtPosition(content, cursorLine, 16)
			}
		})

		return float64(r.NsPerOp())
	}

	srv.routeAtPosition(head, 1, 16) // warm the memoised resolver

	// The window is a fixed number of lines, so the tail should not be read at
	// all: reading it is the whole document rather than the cursor's
	// neighbourhood. Doubling allows for finding where the window ends.
	testutil.AssertCostRatio(t, "a long tail after the cursor", 2, func() (small, large float64) {
		return cost(head), cost(head + tail)
	})
}

// Document links need every reference in the file, so they cannot use the
// cursor window — they must not repeat the scan instead.
//
// An editor asks for links again on a document it has not changed: on open, on
// focus, after anything that refreshes them. Without the memo that was a full
// scan every time.
func TestDocumentLinkScanIsReusedForUnchangedContent(t *testing.T) {
	srv := routeServer(t)
	content := `<a data-view="admin.report.view">x</a>` + "\n" + strings.Repeat("<cfset z = 1>\n", 500)

	first := srv.routeLinks("", content)
	key := srv.routeScanKey

	if key == "" {
		t.Fatal("expected the scan to be memoised after the first call")
	}

	srv.routeLinks("", content)

	if srv.routeScanKey != key {
		t.Error("unchanged content rescanned; the memo is keyed on something that is not the content")
	}

	// Changed content must not serve the old answer.
	srv.routeLinks("", content+`<a data-read="admin.thing.read">y</a>`)

	if srv.routeScanKey == key {
		t.Error("changed content served the previous scan")
	}

	_ = first
}

// The switch has to stop the work, not merely the answer.
func TestRoutesFeatureSwitchStopsTheScan(t *testing.T) {
	off := false
	srv := routeServer(t)
	srv.Features = config.ResolveFeatures(&config.Features{Routes: &off})

	if r := srv.routeResolver(); r != nil {
		t.Fatal("with features.routes off, expected no route resolver")
	}

	content := `<a data-view="admin.report.view">x</a>`
	if links := srv.routeLinks("", content); links != nil {
		t.Errorf("expected no route links with the feature off, got %d", len(links))
	}

	if _, ok := srv.routeAtPosition(content, 0, 16); ok {
		t.Error("expected no route at position with the feature off")
	}

	docURI := uri.File(testutil.Testdata() + "/FeatureOff.cfm")
	srv.setDocument(docURI, content)

	if got := definitionAt(t, srv, docURI, 0, 16); got != nil {
		t.Errorf("expected no definition through routes with the feature off, got %v", got)
	}
}

func TestRouteLineAtDoesNotAllocate(t *testing.T) {
	doc := strings.Repeat("var x = 1;\n", 2000) + "targetLine();\n" + strings.Repeat("var y = 2;\n", 2000)

	if got := routeLineAt(doc, 2000); got != "targetLine();" {
		t.Fatalf("routeLineAt(2000) = %q, want %q", got, "targetLine();")
	}

	if got := routeLineAt(doc, -1); got != "" {
		t.Fatalf("routeLineAt(-1) = %q, want empty", got)
	}

	if got := routeLineAt(doc, 99999); got != "" {
		t.Fatalf("routeLineAt(99999) = %q, want empty", got)
	}

	allocs := testing.AllocsPerRun(50, func() {
		_ = routeLineAt(doc, 2000)
	})
	if allocs > 0 {
		t.Fatalf("routeLineAt allocated %.1f times per call; want 0", allocs)
	}
}

func TestComponentInsertPositionDoesNotAllocate(t *testing.T) {
	doc := "<cfcomponent>\n" + strings.Repeat("\t<cffunction name=\"f\"></cffunction>\n", 500) + "</CFComponent>\n"

	pos, isTag, ok := componentInsertPosition(doc)
	if !ok || !isTag || pos.Line != 501 || pos.Character != 0 {
		t.Fatalf("componentInsertPosition = (%+v, isTag=%v, ok=%v), want line 501 col 0 tag", pos, isTag, ok)
	}

	allocs := testing.AllocsPerRun(50, func() {
		_, _, _ = componentInsertPosition(doc)
	})
	if allocs > 0 {
		t.Fatalf("componentInsertPosition allocated %.1f times per call; want 0", allocs)
	}
}
