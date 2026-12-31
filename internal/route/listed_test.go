package route

import "testing"

// Each of these is a controller somebody is still typing.
func TestListedNamesReadsAnUnfinishedController(t *testing.T) {
	for _, src := range []string{
		`component { this.prehandler_only = "a, save ,b"; this.allowedMethods = { x : { save : 1 }, "save" : f( "}" ) , save = "save" }; }`,
		`component { function config() { filters( through = "save", only = [ "save" ] ); verifies( "save" ); caches( time = "save" ); } }`,
	} {
		for framework, cfg := range map[string]*Config{
			"coldbox": {PerApplication: true},
			"wheels":  {PerApplication: true, ControllerActions: true},
		} {
			for end := range len(src) + 1 {
				for _, at := range cfg.ListedNames(src[:end], "save") {
					if got := src[:end][at[0]:at[1]]; got != "save" {
						t.Fatalf("%s: %q at %v of %q", framework, got, at, src[:end])
					}
				}
			}
		}
	}
}
