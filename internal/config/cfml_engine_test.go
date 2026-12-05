package config

import "testing"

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
