package resolve

import (
	"strings"
	"testing"
)

func TestDeployConfigBinding(t *testing.T) {
	const (
		root = "cli/lucli/services/deploy/"
		cmd  = root + "commands/BuilderCommands.cfc"
	)

	for _, change := range []string{"unchanged", "field", "local", "loader"} {
		dir := t.TempDir()

		body := `component {
 function init(required any config){
 variables.config=arguments.config;
 return this;
 }
 function build(){
 var b=variables.config.builder();
 b.dockerfile();
 b.typo();
 }
 }`
		if change == "field" {
			body = strings.Replace(body, "arguments.config", "other()", 1)
		}

		files := map[string]string{
			cmd:                              body,
			root + "config/Config.cfc":       `component {public any function builder(){return new Builder(data);}}`,
			root + "config/Builder.cfc":      `component {function dockerfile(){return "Dockerfile";}}`,
			root + "config/ConfigLoader.cfc": `component {function load(){return new Config(raw);}}`,
			root + "cli/DeployMainCli.cfc": `component {
 function init(){variables.loader=new modules.wheels.services.deploy.config.ConfigLoader();}
 function build(){var cfg=variables.loader.load(path);var cmd=new modules.wheels.services.deploy.commands.BuilderCommands(cfg);}
 }`,
		}
		main := root + "cli/DeployMainCli.cfc"
		loader := root + "config/ConfigLoader.cfc"

		switch change {
		case "local":
			files[main] = strings.Replace(files[main], "var cmd=", "cfg=other();var cmd=", 1)
		case "loader":
			files[loader] = strings.Replace(files[loader], "return new", "if(flag)return other();return new", 1)
		}

		writeFiles(t, dir, files)

		got := reasonsIn(t, dir, cmd)
		if change == "unchanged" {
			expectReasons(t, got, map[string]string{"b.dockerfile": ""})
		} else if got["b.dockerfile"] == "" {
			t.Fatal(change, got)
		}

		if got["b.typo"] == "" {
			t.Fatal(change, got)
		}
	}
}
