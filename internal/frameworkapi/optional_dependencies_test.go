package frameworkapi

import "testing"

func TestDocumentationAndLegacyLoaderStubs(t *testing.T) {
	for _, name := range []string{"docbox.DocBox", "javaloader.JavaLoader"} {
		if Namespaced(name) == "" {
			t.Errorf("missing %s", name)
		}
	}

	if Namespaced("JavaLoader") != "" || Namespaced("DocBox") != "" {
		t.Error("bare names must not become global")
	}
}

func TestBoxLangProcessorNamespace(t *testing.T) {
	for _, path := range []string{"bxModules.bxai.models.gateway.http.GatewayRequestProcessor", "bxModules.bxai.models.mcp.MCPRequestProcessor"} {
		if Namespaced(path) == "" {
			t.Errorf("missing %s", path)
		}
	}

	for _, path := range []string{"MCPRequestProcessor", "bxModules.other.models.mcp.MCPRequestProcessor", "bxModules.bxai.models.mcp.Missing"} {
		if Namespaced(path) != "" {
			t.Errorf("unexpected binding for %s", path)
		}
	}
}
