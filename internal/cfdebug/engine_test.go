package cfdebug

import (
	"errors"
	"testing"
)

func TestEngineOf(t *testing.T) {
	for sig, want := range map[string]Engine{
		"Lcoldfusion/runtime/NeoPageContext;": EngineAdobe,
		"Llucee/runtime/PageContextImpl;":     EngineLucee,
		"Lortus/boxlang/runtime/BoxRuntime;":  EngineUnknown,
		"Ljava/lang/String;":                  EngineUnknown,
		"Lcfindex2ecfm123;":                   EngineUnknown,
	} {
		if got := engineOf(sig); got != want {
			t.Errorf("engineOf(%q) = %q, want %q", sig, got, want)
		}
	}
}

func TestCheckEngine(t *testing.T) {
	for _, c := range []struct {
		declared, found Engine
		refused         bool
	}{
		{EngineUnknown, EngineUnknown, false},
		{EngineAdobe, EngineUnknown, false},
		{EngineUnknown, EngineAdobe, false},
		{EngineAdobe, EngineAdobe, false},
		{EngineLucee, EngineUnknown, true}, // declared: refused without connecting
		{EngineUnknown, EngineLucee, true}, // detected
		{EngineAdobe, EngineLucee, true},   // declared Adobe, server is Lucee
	} {
		err := CheckEngine(c.declared, c.found)
		if (err != nil) != c.refused {
			t.Errorf("CheckEngine(%q, %q) = %v, refused want %v", c.declared, c.found, err, c.refused)
		}

		var ue *UnsupportedEngineError
		if err != nil && !errors.As(err, &ue) {
			t.Errorf("CheckEngine(%q, %q): %T is not an UnsupportedEngineError", c.declared, c.found, err)
		}
	}
}

func TestDeclaredEngine(t *testing.T) {
	if DeclaredEngine(" Lucee ") != EngineLucee || DeclaredEngine("") != EngineUnknown || DeclaredEngine("nonsense") != EngineUnknown {
		t.Fatal("DeclaredEngine")
	}
}

func TestIsWorker(t *testing.T) {
	for name, want := range map[string]bool{
		"http-nio-8500-exec-3":                         true,
		"ajp-nio-127.0.0.1-8124-exec-1":                true,
		"DefaultQuartzScheduler_Worker-2":              true,
		"pool-11-thread-1":                             true,
		"http-nio-8500-Poller":                         false,
		"http-nio-8500-Acceptor":                       false,
		"Signal Dispatcher":                            false,
		"Reference Handler":                            false,
		"DefaultQuartzScheduler_QuartzSchedulerThread": false,
	} {
		if got := isWorker(name); got != want {
			t.Errorf("isWorker(%q) = %v, want %v", name, got, want)
		}
	}
}
