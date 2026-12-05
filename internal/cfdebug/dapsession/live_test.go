package dapsession

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

// These tests run the DAP client against a real Lucee with the Extension
// Debugger, so what a fake adapter cannot show (its framing, where it wants the
// secret, what its variables look like) is checked. They skip unless told where
// it is:
//
//	CLIF_TEST_LUCEE_DAP     the debugger's address, e.g. 127.0.0.1:10000
//	CLIF_TEST_LUCEE_SECRET  its LUCEE_DAP_SECRET
//	CLIF_TEST_LUCEE_URL     a URL under which Lucee serves testdata/livedebug,
//	                        e.g. http://localhost:8888/livedebug
//	CLIF_TEST_LUCEE_REMOTE  where Lucee sees that directory, e.g. /var/www/livedebug
//
// See "Running Lucee for the live tests" in .ai/docs/guide/debugger.md.
func TestLiveLuceeBreakpointInspectSetContinue(t *testing.T) {
	addr, secret := os.Getenv("CLIF_TEST_LUCEE_DAP"), os.Getenv("CLIF_TEST_LUCEE_SECRET")
	url, remote := strings.TrimRight(os.Getenv("CLIF_TEST_LUCEE_URL"), "/"), strings.TrimRight(os.Getenv("CLIF_TEST_LUCEE_REMOTE"), "/")

	if addr == "" || secret == "" || url == "" || remote == "" {
		t.Skip("set CLIF_TEST_LUCEE_DAP, _SECRET, _URL and _REMOTE to run against a live Lucee")
	}

	local, err := filepath.Abs(filepath.Join("..", "..", "..", "testdata", "livedebug"))
	if err != nil {
		t.Fatal(err)
	}

	col := &collector{}

	s, err := Attach(context.Background(), &Options{
		Addr: addr, Secret: secret, OnEvent: col.on, Engine: cfdebug.EngineLucee,
		PathMaps: []cfdebug.PathMap{{Remote: remote, Local: local}},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Detach)

	bp, err := s.SetBreakpoint(filepath.Join(local, "index.cfm"), 5, "")
	if err != nil {
		t.Fatal(err)
	}

	page := make(chan string, 1)

	go func() {
		client := http.Client{Timeout: 60 * time.Second}

		resp, err := client.Get(url + "/index.cfm?id=5") //nolint:noctx // a test's own request to the server under test
		if err != nil {
			page <- "ERROR " + err.Error()

			return
		}

		defer func() { _ = resp.Body.Close() }()

		b, _ := io.ReadAll(resp.Body)
		page <- strings.TrimSpace(string(b))
	}()

	st := col.wait(t, cfdebug.EventStopped).Stop
	if st.Reason != "breakpoint" || st.Location.Line != 5 || !strings.HasSuffix(st.Location.Source, "index.cfm") {
		t.Fatalf("stop = %+v", st)
	}

	// The prompt can show the source: the path Lucee reports maps back.
	if got := s.LocalPath(st.Location.Source); got != filepath.Join(local, "index.cfm") {
		t.Errorf("local path = %q", got)
	}

	v, err := s.Evaluate(st.Thread, 0, "url.id")
	if err != nil || v.Value != `"5"` {
		t.Fatalf("url.id = %+v, %v", v, err)
	}

	// Lucee evaluates a set value as CFML, so a bare word needs quoting.
	if err := s.SetValue(st.Thread, 0, "greeting", "changed"); err != nil {
		t.Fatal(err)
	}

	if v, err = s.Evaluate(st.Thread, 0, "greeting"); err != nil || v.Value != `"changed"` {
		t.Fatalf("greeting = %+v, %v", v, err)
	}

	s.DeleteBreakpoint(bp.ID)

	if err := s.Continue(st.Thread); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-page:
		if got != "changed 5 6" {
			t.Fatalf("page = %q", got)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the request never finished")
	}
}
