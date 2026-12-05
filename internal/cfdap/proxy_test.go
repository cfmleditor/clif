package cfdap

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func listen() (net.Listener, error) {
	var lc net.ListenConfig

	return lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
}

func TestLuceeAddr(t *testing.T) {
	for in, want := range map[string]string{
		"": "localhost:10000", "cf.test:9": "cf.test:9", ":4000": "localhost:4000",
		"cf.test": "cf.test:10000", "cf.test:": "cf.test:10000",
	} {
		if got := LuceeAddr(in); got != want {
			t.Errorf("LuceeAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRewriteAttach(t *testing.T) {
	in := `{"seq":2,"type":"request","command":"attach","arguments":{"type":"cfml","request":"attach","host":"cf.test","port":10000,` +
		`"secret":"s","pathMappings":[{"remoteRoot":"/app","localRoot":"/home/me/proj"}],"javaFrames":true,"cfmlEngine":"lucee","logLevel":"debug"}}`

	var m struct {
		Arguments map[string]any `json:"arguments"`
	}

	if err := json.Unmarshal(rewriteAttach([]byte(in)), &m); err != nil {
		t.Fatal(err)
	}

	a := m.Arguments
	if a["hostName"] != "cf.test" || a["secret"] != "s" || a["logLevel"] != "debug" || a["port"] != float64(10000) {
		t.Fatalf("kept or renamed wrongly: %v", a)
	}

	for _, k := range clifOnlyKeys {
		if _, has := a[k]; has {
			t.Errorf("%q should not reach Lucee: %v", k, a)
		}
	}

	pt, isList := a["pathTransforms"].([]any)
	if !isList || len(pt) != 1 {
		t.Fatalf("pathTransforms = %v", a["pathTransforms"])
	}

	first, _ := pt[0].(map[string]any)
	if first["idePrefix"] != "/home/me/proj" || first["serverPrefix"] != "/app" {
		t.Fatalf("transform = %v", first)
	}
}

func TestRewriteAttachLeavesTheRestAlone(t *testing.T) {
	for _, in := range []string{
		`{"seq":1,"type":"request","command":"setBreakpoints","arguments":{"host":"x"}}`,
		`{"seq":1,"type":"event","event":"output","body":{"host":"x"}}`,
		`not json`,
	} {
		if got := string(rewriteAttach([]byte(in))); got != in {
			t.Errorf("rewriteAttach(%s) = %s", in, got)
		}
	}

	// A configuration already in Lucee's terms is not overridden.
	in := `{"type":"request","command":"attach","arguments":{"hostName":"a","host":"b","pathTransforms":[]}}`

	var m struct {
		Arguments map[string]any `json:"arguments"`
	}

	if err := json.Unmarshal(rewriteAttach([]byte(in)), &m); err != nil || m.Arguments["hostName"] != "a" {
		t.Fatalf("%v %v", err, m.Arguments)
	}
}

// fakeLucee accepts one connection and returns what it read and a way to speak.
func fakeLucee(t *testing.T) (addr string, got chan []byte, conn chan net.Conn) {
	t.Helper()

	ln, err := listen()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	got, conn = make(chan []byte, 8), make(chan net.Conn, 1)

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}

		conn <- c

		br := bufio.NewReader(c)

		for {
			b, err := readMessage(br)
			if err != nil {
				return
			}

			got <- b
		}
	}()

	return ln.Addr().String(), got, conn
}

func TestProxyBridgesAndRewrites(t *testing.T) {
	addr, got, conn := fakeLucee(t)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)

	go func() { done <- Proxy(inR, outW, addr) }()

	send := func(s string) {
		if err := writeFrame(inW, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	recv := func() string {
		select {
		case b := <-got:
			return string(b)
		case <-time.After(5 * time.Second):
			t.Fatal("the server heard nothing")
		}

		return ""
	}

	send(`{"seq":1,"type":"request","command":"initialize"}`)

	if recv() != `{"seq":1,"type":"request","command":"initialize"}` {
		t.Fatal("initialize should pass through byte for byte")
	}

	send(`{"seq":2,"type":"request","command":"attach","arguments":{"host":"h","port":10000}}`)

	if s := recv(); !json.Valid([]byte(s)) || !strings.Contains(s, `"hostName":"h"`) {
		t.Fatalf("attach = %s", s)
	}

	// The server's reply reaches the client untouched.
	c := <-conn
	if err := writeFrame(c, []byte(`{"seq":1,"type":"response","request_seq":1,"success":true,"command":"initialize"}`)); err != nil {
		t.Fatal(err)
	}

	b, err := readMessage(bufio.NewReader(outR))
	if err != nil || !strings.Contains(string(b), `"request_seq":1`) {
		t.Fatalf("reply = %s, %v", b, err)
	}

	// The server going away tells the client, and ends the proxy.
	go func() { _ = c.Close() }()

	b, err = readMessage(bufio.NewReader(outR))
	if err != nil || !strings.Contains(string(b), `"terminated"`) {
		t.Fatalf("terminated event = %s, %v", b, err)
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestProxyExplainsAFailedConnection(t *testing.T) {
	ln, err := listen()
	if err != nil {
		t.Fatal(err)
	}

	addr := ln.Addr().String()
	_ = ln.Close() // nothing listens there now

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)

	go func() { done <- Proxy(inR, outW, addr) }()

	if err := writeFrame(inW, []byte(`{"seq":1,"type":"request","command":"initialize"}`)); err != nil {
		t.Fatal(err)
	}

	b, err := readMessage(bufio.NewReader(outR))
	if err != nil || !strings.Contains(string(b), `"success":false`) || !strings.Contains(string(b), "Lucee's debugger") {
		t.Fatalf("response = %s, %v", b, err)
	}

	if err := <-done; err == nil {
		t.Fatal("a failed connection is an error")
	}
}

func TestRewriteAttachFallsBackToTheProjectsMappings(t *testing.T) {
	DefaultPathMaps = []cfdebug.PathMap{{Remote: "/app", Local: "/home/me/proj"}}

	t.Cleanup(func() { DefaultPathMaps = nil })

	in := `{"seq":2,"type":"request","command":"attach","arguments":{"host":"cf.test"}}`

	var m struct {
		Arguments map[string]any `json:"arguments"`
	}

	if err := json.Unmarshal(rewriteAttach([]byte(in)), &m); err != nil {
		t.Fatal(err)
	}

	pt, _ := m.Arguments["pathTransforms"].([]any)
	if len(pt) != 1 {
		t.Fatalf("pathTransforms = %v", m.Arguments["pathTransforms"])
	}

	// The editor's own mappings still win.
	withOwn := `{"seq":2,"type":"request","command":"attach","arguments":{"pathMappings":[{"remoteRoot":"/x","localRoot":"/y"}]}}`
	if err := json.Unmarshal(rewriteAttach([]byte(withOwn)), &m); err != nil {
		t.Fatal(err)
	}

	first, _ := m.Arguments["pathTransforms"].([]any)[0].(map[string]any)
	if first["serverPrefix"] != "/x" {
		t.Fatalf("the project's mapping replaced the editor's: %v", first)
	}
}
