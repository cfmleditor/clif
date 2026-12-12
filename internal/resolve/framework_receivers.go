package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// WireBox's Binder.map stores the same Mapping in the registry and the
// current array. Only its for-in variable gets this element type.
func (r *Resolver) binderMapping(pr *parser.ParseResult, collection string) string {
	if !strings.EqualFold(strings.ReplaceAll(collection, " ", ""), "variables.currentMapping") || !pr.URI.IsFile() {
		return ""
	}

	file := fileuri.Path(pr.URI)
	if !strings.HasSuffix(strings.ToLower(filepath.ToSlash(file)), "/system/ioc/config/binder.cfc") {
		return ""
	}

	methods := r.sourceMethods(file)
	body := methods["map"].body

	const pair = `variables.mappings[name]=new coldbox.system.ioc.config.Mapping(name);
 arrayAppend(variables.currentMapping,variables.mappings[name]);`
	if !strings.Contains(body, wheelsTokens(pair)) || !strings.Contains(methods["getmapping"].body, wheelsTokens("return variables.mappings[arguments.name];")) {
		return ""
	}

	// The directory scan temporarily saves and restores the array. A
	// replacement from another source invalidates the element contract.
	for _, write := range writesTo(pr.Assignments(), "currentMapping", writeRule{scopes: []string{"variables"}, compound: true}) {
		switch wheelsTokens(write.ValueText(pr.Content)) {
		case wheelsTokens("[]"), wheelsTokens("tmpCurrentMapping"), wheelsTokens("[variables.mappings[arguments.alias]]"):
		default:
			return ""
		}
	}

	appendMapping := wheelsTokens("arrayAppend(variables.currentMapping,variables.mappings[name])")
	appendOther := wheelsTokens("arrayAppend(variables.currentMapping,")
	memberAppend := wheelsTokens("variables.currentMapping.append(")

	for key := range methods {
		s := strings.ReplaceAll(methods[key].body, appendMapping, "")
		if strings.Contains(s, appendOther) || strings.Contains(s, memberAppend) {
			return ""
		}
	}

	return "coldbox.system.ioc.config.Mapping"
}

// LuCLI stores services selected by a literal switch in Module.getService.
// Follow a named constructor parameter back to the service selected there.
func (r *Resolver) lucliDependency(pr *parser.ParseResult, param string) string {
	file := fileuri.Path(pr.URI)

	dir := filepath.Dir(file)
	if !isIdent(param) || !strings.HasSuffix(strings.ToLower(filepath.ToSlash(dir)), "/lucli/services") {
		return ""
	}

	name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	module := filepath.Join(filepath.Dir(dir), "Module.cfc")

	body := r.sourceMethods(module)["getservice"].body
	if !strings.Contains(body, wheelsTokens("switch(name){")) || !strings.HasSuffix(body, wheelsTokens("return variables.services[name];")) {
		return ""
	}

	args := serviceConstructor(body, name)
	for _, piece := range producerSplit(args) {
		if len(piece) != 6 || !strings.EqualFold(piece[0].Value, param) || piece[1].Kind != parser.TokEquals || !strings.EqualFold(piece[2].Value, "getService") || piece[3].Kind != parser.TokLParen || piece[4].Kind != parser.TokString || piece[5].Kind != parser.TokRParen {
			continue
		}

		key := strings.Trim(piece[4].Value, "\"'")
		if !isIdent(key) || serviceConstructor(body, key) == nil {
			return ""
		}

		path := r.ComponentPath("services."+key, filepath.Dir(dir))
		if path != "" && samePath(filepath.Dir(path), dir) {
			return path
		}
	}

	return ""
}

func serviceConstructor(body, name string) []parser.Token {
	prefix := wheelsTokens(`case "` + name + `":variables.services.` + name + "=new services." + name)
	if strings.Count(body, prefix) != 1 || strings.Count(body, wheelsTokens("variables.services."+name+"=")) != 1 {
		return nil
	}

	_, rest, _ := strings.Cut(body, prefix)

	args, _, ok := strings.Cut(rest, wheelsTokens(";break;"))
	if !ok {
		return nil
	}

	tokens := allTokens(args)
	if len(tokens) < 2 || tokens[0].Kind != parser.TokLParen || producerGroupEnd(tokens, 0, parser.TokLParen, parser.TokRParen) != len(tokens)-1 {
		return nil
	}

	return tokens[1 : len(tokens)-1]
}

// CliBridge dispatches the context built by the public CLI view to command
// handlers via invoke. Only its migrator field has this contract.
func (r *Resolver) cliContextMember(pr *parser.ParseResult, variable, caller string) string {
	if !strings.EqualFold(variable, "arguments.context.migrator") || !pr.URI.IsFile() || !isIdent(caller) {
		return ""
	}

	file := fileuri.Path(pr.URI)

	dir := filepath.Dir(file)
	if !strings.HasSuffix(strings.ToLower(filepath.ToSlash(file)), "/wheels/public/clibridge.cfc") {
		return ""
	}

	arg := argumentOf(pr, caller, "context")
	if arg == nil || !strings.EqualFold(arg.Type, "struct") {
		return ""
	}

	methods := r.sourceMethods(file)
	if !strings.Contains(methods["init"].body, wheelsTokens(`"`+caller+`"="`+caller+`"`)) || !strings.Contains(methods["dispatch"].body, wheelsTokens("local.method=variables.commandMap[arguments.command];return invoke(this,local.method,{context=arguments.context,params=arguments.params});")) {
		return ""
	}

	src := r.sourceInfo(filepath.Join(dir, "views", "cli.cfm"))

	view := wheelsTokens(src.content)
	if !strings.Contains(view, wheelsTokens("local.bridge=$cliBridge();")) || strings.Count(view, wheelsTokens("migrator=")) != 2 || strings.Count(view, wheelsTokens("local.cliContext=")) != 1 || strings.Contains(view, wheelsTokens("local.cliContext.migrator=")) {
		return ""
	}

	if strings.Contains(methods[strings.ToLower(caller)].body, wheelsTokens("arguments.context.migrator=")) {
		return ""
	}

	if !strings.Contains(view, wheelsTokens("migrator=application.wheels.migrator;")) || !strings.Contains(view, wheelsTokens("local.cliContext={host=this,migrator=migrator,")) || !strings.Contains(view, wheelsTokens("local.bridge.dispatch(command=local.cliCommand,context=local.cliContext,")) {
		return ""
	}

	if !strings.Contains(r.sourceMethods(filepath.Join(filepath.Dir(dir), "Public.cfc"))["$clibridge"].body, wheelsTokens(`CreateObject("component","wheels.public.CliBridge").init()`)) {
		return ""
	}

	return "wheels.Migrator"
}
