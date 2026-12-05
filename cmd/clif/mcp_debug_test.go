//go:build !wasip1

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/cfdebug"
)

func TestDebugToolIsOptIn(t *testing.T) {
	if mcpServer(&mcpFlags{}, nil).Debug != nil {
		t.Error("debug offered without --allow-debug: it can stop requests and set variables in a live server")
	}

	if mcpServer(&mcpFlags{allowDebug: true}, nil).Debug == nil {
		t.Error("--allow-debug did not offer debug")
	}

	if mapOnly := mcpServer(&mcpFlags{mapOnly: true, db: "x", allowDebug: true}, nil); mapOnly.Debug != nil {
		t.Error("--map-only offered debug")
	}
}

func TestDebugToolNeedsAnAttachFirst(t *testing.T) {
	call, closeDebug := newMCPDebug(t.TempDir())
	defer closeDebug()

	for _, action := range []string{"status", "stack", "eval", "wait", "break", "detach"} {
		_, err := call(json.RawMessage(`{"action":"` + action + `"}`))
		if err == nil || !strings.Contains(err.Error(), "attach") {
			t.Errorf("%s before attach: %v", action, err)
		}
	}

	if _, err := call(json.RawMessage(`{not json`)); err == nil {
		t.Error("bad arguments should be an error")
	}
}

func TestDebugToolRefusesToAttachToNothing(t *testing.T) {
	call, closeDebug := newMCPDebug(t.TempDir())
	defer closeDebug()

	// Port 1 is not listening.
	_, err := call(json.RawMessage(`{"action":"attach","engine":"adobe","host":"127.0.0.1","port":1}`))
	if err == nil || !strings.Contains(err.Error(), "cannot attach") {
		t.Fatalf("err = %v", err)
	}
}

func TestDebugToolRejectsNonLoopbackHost(t *testing.T) {
	call, closeDebug := newMCPDebug(t.TempDir())
	defer closeDebug()

	for _, host := range []string{"10.0.0.1", "192.168.1.5", "example.com", "0.0.0.0", "::"} {
		_, err := call(json.RawMessage(`{"action":"attach","engine":"adobe","host":"` + host + `","port":5005}`))
		if err == nil || !strings.Contains(err.Error(), "non-loopback") {
			t.Errorf("host %q: got err = %v, want non-loopback error", host, err)
		}
	}

	for _, host := range []string{"localhost", "LOCALHOST", "127.0.0.1", "127.0.0.2", "::1", "[::1]"} {
		if !isLoopbackHost(host) {
			t.Errorf("isLoopbackHost(%q) = false, want true", host)
		}
	}
}

func TestEngineNameForTheTool(t *testing.T) {
	if engineName(cfdebug.EngineLucee) != "lucee" || engineName(cfdebug.EngineAdobe) != "adobe" || engineName(cfdebug.EngineUnknown) != "adobe" {
		t.Fatal("engineName")
	}
}
