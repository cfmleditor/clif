package config

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestNormalizeCFMLEngine(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "Adobe": EngineAdobe, "ColdFusion": EngineAdobe, "acf": EngineAdobe,
		"lucee": EngineLucee, "Railo": EngineLucee,
	} {
		if got, ok := NormalizeCFMLEngine(in); !ok || got != want {
			t.Errorf("NormalizeCFMLEngine(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}

	for _, n := range []string{"php", "boxlang"} {
		if _, ok := NormalizeCFMLEngine(n); ok {
			t.Errorf("%q should not normalize", n)
		}
	}

	if _, ok := NormalizeCFMLEngine("php"); ok {
		t.Error("an unknown engine should not normalize")
	}
}

func TestCFMLEngineResolvesAndMerges(t *testing.T) {
	if r := Resolve(&JSON{CFMLEngine: " Lucee"}, t.TempDir()); r.CFMLEngine != EngineLucee {
		t.Errorf("resolved engine = %q", r.CFMLEngine)
	}

	if r := Resolve(&JSON{CFMLEngine: "php"}, t.TempDir()); r.CFMLEngine != "" {
		t.Errorf("an unknown engine resolves to %q, want unset", r.CFMLEngine)
	}

	if m := Merge(&JSON{CFMLEngine: "adobe"}, &JSON{}); m.CFMLEngine != "adobe" {
		t.Errorf("a child that names no engine keeps the parent's: %q", m.CFMLEngine)
	}

	if m := Merge(&JSON{CFMLEngine: "adobe"}, &JSON{CFMLEngine: "lucee"}); m.CFMLEngine != "lucee" {
		t.Errorf("a child's engine wins: %q", m.CFMLEngine)
	}
}

func TestDebuggerPathMapsResolve(t *testing.T) {
	dir := t.TempDir()

	r := Resolve(&JSON{Debugger: &DebuggerConfig{
		RemoteRoot:   "/app",
		PathMappings: []DebuggerPathMapping{{RemoteRoot: "/opt/shared", LocalRoot: "../shared"}, {RemoteRoot: "", LocalRoot: "x"}},
	}}, dir)

	// The explicit root is listed before the project's, so the more specific
	// one wins; a relative local root is relative to the config; one with no
	// remote is dropped.
	want := []PathMap{
		{Remote: "/opt/shared", Local: filepath.Join(filepath.Dir(dir), "shared")},
		{Remote: "/app", Local: dir},
	}

	if !slices.Equal(r.DebuggerPathMaps, want) {
		t.Fatalf("maps = %+v, want %+v", r.DebuggerPathMaps, want)
	}

	if got := Resolve(&JSON{}, dir).DebuggerPathMaps; got != nil {
		t.Errorf("no debugger block should map nothing: %+v", got)
	}

	merged := Merge(&JSON{Debugger: &DebuggerConfig{RemoteRoot: "/a"}}, &JSON{Debugger: &DebuggerConfig{RemoteRoot: "/b"}})
	if merged.Debugger.RemoteRoot != "/b" {
		t.Errorf("an overriding debugger block should win: %+v", merged.Debugger)
	}
}
