package cfdap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func TestLuceeAddrHandlesIPv6(t *testing.T) {
	cases := map[string]string{
		"":            "localhost:10000",
		"cf.test:400": "cf.test:400",
		":4000":       "localhost:4000",
		"cf.test:":    "cf.test:10000",
		"[::1]:10000": "[::1]:10000",
		"[::1]:4000":  "[::1]:4000",
		"::1":         "[::1]:10000",
		"[::1]":       "[::1]:10000",
	}

	for in, want := range cases {
		if got := LuceeAddr(in); got != want {
			t.Errorf("LuceeAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRewriteAttachFallsBackToDefaultPathMapsOnEmptyArray(t *testing.T) {
	prev := DefaultPathMaps
	DefaultPathMaps = []cfdebug.PathMap{{Remote: "/app", Local: "/work/app"}}

	defer func() { DefaultPathMaps = prev }()

	raw := []byte(`{"seq":1,"type":"request","command":"attach","arguments":{"pathMappings":[]}}`)
	out := rewriteAttach(raw)

	var m struct {
		Arguments struct {
			PathTransforms []struct {
				IDEPrefix    string `json:"idePrefix"`
				ServerPrefix string `json:"serverPrefix"`
			} `json:"pathTransforms"`
		} `json:"arguments"`
	}

	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if len(m.Arguments.PathTransforms) != 1 || m.Arguments.PathTransforms[0].ServerPrefix != "/app" {
		t.Fatalf("pathTransforms = %+v, want [/app -> /work/app]", m.Arguments.PathTransforms)
	}
}

func TestHideSecretsRedactsCaseAndNewlines(t *testing.T) {
	in := "{\"Secret\":\n  \"topsecret\", \"password\": \"pw\", \"Authorization\": \"Bearer xyz\"}"
	got := hideSecrets(in)

	for _, leaked := range []string{"topsecret", "pw", "Bearer xyz"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("hideSecrets leaked %q in %q", leaked, got)
		}
	}
}

func TestToRemoteHandlesWindowsAndUnicode(t *testing.T) {
	s := &Server{
		maps: []cfdebug.PathMap{
			{Remote: `C:\wwwroot\`, Local: `C:\work\app\`},
			{Remote: "/app", Local: "/İ"},
		},
	}

	if got := s.toRemote(`c:\work\app\index.cfm`); got != "C:/wwwroot/index.cfm" {
		t.Fatalf("toRemote(windows) = %q, want C:/wwwroot/index.cfm", got)
	}

	if got := s.toRemote("/İ/index.cfm"); got != "/app/index.cfm" {
		t.Fatalf("toRemote(unicode) = %q, want /app/index.cfm", got)
	}
}

func TestRewriteAttachHandlesNullArguments(t *testing.T) {
	prev := DefaultPathMaps
	DefaultPathMaps = []cfdebug.PathMap{{Remote: "/app", Local: "/work"}}

	t.Cleanup(func() { DefaultPathMaps = prev })

	out := rewriteAttach([]byte(`{"seq":1,"type":"request","command":"attach","arguments":null}`))
	if !strings.Contains(string(out), `"pathTransforms"`) {
		t.Fatalf("rewriteAttach(null arguments) = %s, want pathTransforms", out)
	}
}

func TestChildPathQuotesNonIdentifierKeys(t *testing.T) {
	if got := childPath("FORM", "first-name"); got != `FORM["first-name"]` {
		t.Fatalf("childPath(first-name) = %q", got)
	}

	if got := childPath("VARIABLES", "a.b"); got != `VARIABLES["a.b"]` {
		t.Fatalf("childPath(a.b) = %q", got)
	}

	if got := childPath("VARIABLES", "user"); got != "VARIABLES.user" {
		t.Fatalf("childPath(user) = %q", got)
	}
}

func TestFrameNameHandlesWindowsRemotePaths(t *testing.T) {
	loc := cfdebug.Location{Source: `C:\inetpub\wwwroot\index.cfm`, CFML: true}
	if got := frameName(loc); got != "index.cfm" {
		t.Fatalf("frameName(windows) = %q, want index.cfm", got)
	}
}
