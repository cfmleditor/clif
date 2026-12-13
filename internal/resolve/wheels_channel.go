package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// The global channel factory uses a configured default only for an empty
// adapter. A nonempty literal selects one of two lazily initialized slots.
// Verify the selection, construction and return together before using it.
func (r *Resolver) wheelsChannelReturn(def *parser.FunctionDef, body string, args [][]parser.Token, baseDir string) string {
	if len(args) != 1 || len(def.Arguments) != 1 || !strings.EqualFold(def.Arguments[0].Name, "adapter") {
		return ""
	}

	var component string

	switch strings.ToLower(beanArgument(args, "adapter", 0)) {
	case "memory":
		component = "wheels.Channel"
	case "database":
		component = "wheels.channel.DatabaseAdapter"
	default:
		return ""
	}

	if !strings.HasPrefix(body, wheelsChannelSelection) {
		return ""
	}

	path := r.ComponentPath(component, baseDir)
	if path == "" {
		return ""
	}

	initMethod := r.sourceMethods(path)["init"]
	if !initMethod.public || strings.Count(initMethod.body, wheelsTokens("return")) != 1 || !strings.HasSuffix(initMethod.body, wheelsTokens("return this;")) {
		return ""
	}

	return path
}

var wheelsChannelSelection = wheelsTokens(`
 if(!len(arguments.adapter)){
 if(structKeyExists(application,"wheels") && structKeyExists(application.wheels,"channelAdapter")){
 local.adapterType=application.wheels.channelAdapter;
 }else{local.adapterType="memory";}
 }else{local.adapterType=arguments.adapter;}`) +
	channelCacheBranch("database", "channelDatabaseEngine", "wheels.channel.DatabaseAdapter") +
	channelCacheBranch("memory", "channelEngine", "wheels.Channel")

func channelCacheBranch(adapter, slot, component string) string {
	guard := `if(!structKeyExists(application,"wheels") || !structKeyExists(application.wheels,"` + slot + `")){`

	return wheelsTokens(`if(local.adapterType=="` + adapter + `"){` + guard +
		`lock name="wheels` + slot + `" timeout="10"{` + guard +
		`application.wheels.` + slot + `=createObject("component","` + component + `").init();
 }}}
 return application.wheels.` + slot + `;
 }`)
}
