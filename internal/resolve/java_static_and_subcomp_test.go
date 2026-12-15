package resolve

import "testing"

func TestJavaPrefixImportStaticCall(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Runner.cfc": `import java:java.util.UUID;
component {
	function run() {
		var id = UUID::randomUUID();
		MissingComp::nope();
		return id;
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Runner.cfc"), map[string]string{
		"randomUUID": "",
		"nope":       "component 'MissingComp' does not exist (calling 'nope')",
	})
}
