package unresolved

import (
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestLocalFactoryConstructor(t *testing.T) {
	const (
		create = `var bf=new framework.ioc("/services,/hooks",{});`
		store  = `this.logService=logService;`
	)
	for _, tc := range []struct {
		name, init, body, extra string
		want                    bool
	}{
		{"qualified alias", store, create, "", true},
		{"scoped parameter", "this.logService=arguments.logService;", create, "", true},
		{"wrong folder", store, `var bf=new framework.ioc("/hooks",{});`, "", false},
		{"aliases disabled", store, `var bf=new framework.ioc("/services,/hooks",{omitDirectoryAliases:true});`, "", false},
		{"overridden", store, create + `bf.addBean("logService",other);`, "", false},
		{"unrelated scopes", store, create, `function elsewhere(){var bf=new framework.ioc("/other",{});bf.addBean("logService",other);}`, true},
		{"competing factories", store, create, `function elsewhere(){var bf=new framework.ioc("/other/services,/hooks",{});}`, false},
		{"collision", store, `var bf=new framework.ioc("/services,/hooks,/other/services",{});`, "", false},
		{"replaced", store + "this.logService=unknown;", create, "", false},
		{"changed parameter", "arguments.logService=other;" + store, create, "", false},
		{"dynamic config", store, `var bf=new framework.ioc("/services,/hooks",options);`, "", false},
		{"comment", store, "//" + create, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "hooks", "Logger.cfc")
			files := writeDIFixture(t, dir, map[string]string{
				"framework/ioc.cfc":      `component {function beanIsTransient(){} function findSetters(){} function isSingleton(){} function getBean(){}}`,
				"services/Log.cfc":       `component {function logMessage(){} }`,
				"other/services/Log.cfc": `component {function logMessage(){} }`,
				"Test.cfc":               "component {\nfunction run(){\n" + tc.body + "\n}\n" + tc.extra + "\n}",
				"hooks/Logger.cfc":       "component {\nfunction init(logService){\n" + tc.init + "\n}\nfunction run(){\nthis.logService.logMessage();\nthis.logService.typo();\n}\n}",
			})
			opt := Options{Confidence: true, InferArgs: true, WorkspaceFolders: []string{dir}}
			rep := Scan(vfs.OS{}, files, []string{page}, &opt)
			found := false

			for i := range rep.Calls {
				c := &rep.Calls[i]
				if inf := c.Inference; inf != nil && inf.Policy == "local-di-factory" {
					if c.Function != "logMessage" || inf.Target != filepath.Join(dir, "services", "Log.cfc") || len(c.MethodEvidence.PossibleTargets) != 2 {
						t.Fatal(c, inf)
					}

					found = true
				}
			}

			if rep.Err != nil || found != tc.want {
				t.Fatalf("%v %+v", rep.Err, rep.Calls)
			}
		})
	}
}
