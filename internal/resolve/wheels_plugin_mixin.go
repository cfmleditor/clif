package resolve

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// wheelsPluginLifecycle are the functions a plugin declares for Wheels itself,
// which the loader never mixes in (Plugins.cfc's $processMixins).
var wheelsPluginLifecycle = map[string]bool{
	"init": true, "onpluginload": true, "onpluginactivate": true, "register": true, "boot": true,
}

// wheelsMixinClass is the kind of Wheels component a file's is, as the loader
// names it by its folder: a controller, a model or a test. "" for any other
// file, which no plugin mixin reaches here.
func wheelsMixinClass(file string) string {
	segments := strings.Split(filepath.ToSlash(file), "/")
	for i := len(segments) - 2; i >= 0; i-- {
		switch strings.ToLower(segments[i]) {
		case "controllers":
			return "controller"
		case "models":
			return "model"
		case "tests":
			return "test"
		}
	}

	return ""
}

// wheelsPluginMixinFunc answers a bare call made in a controller, model or
// test for a public function a Wheels plugin mixes into components of that
// kind. A plugin is a folder under the application's plugins/, named for its
// CFC, and the loader copies each function whose mixin target reaches the kind
// into the component's variables: the function's own mixin attribute, else
// plugin.json's mixins, else the component's mixin attribute, else "global".
// Nothing else is looked at: a function the plugin does not declare, or one
// mixed into another kind, is still reported. Other frameworks have a plugins
// folder too, and none of them mixes it in, so the application has to be a
// Wheels one (usesWheelsPlugins).
func (r *Resolver) wheelsPluginMixinFunc(pr *parser.ParseResult, name string) *parser.FunctionDef {
	if pr == nil || !pr.URI.IsFile() || name == "" {
		return nil
	}

	file := fileuri.Path(pr.URI)

	class := wheelsMixinClass(file)
	if class == "" {
		return nil
	}

	// The plugins belong to the application: the nearest folder above the
	// file with a plugins/ folder in it.
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		if info, err := r.fs().Stat(filepath.Join(dir, "plugins")); err == nil && info.IsDir() {
			if !r.usesWheelsPlugins(file) {
				return nil
			}

			return r.pluginMixinIn(filepath.Join(dir, "plugins"), class, name)
		}

		if parent := filepath.Dir(dir); parent == dir {
			return nil
		}
	}
}

// usesWheelsPlugins reports whether file belongs to a Wheels application: the
// wheels preset is on, or the component is a Wheels model or controller by what
// it extends, for a project that does not name the preset.
func (r *Resolver) usesWheelsPlugins(file string) bool {
	return r.WheelsPlugins || r.isWheelsModel(file) ||
		r.extendsReaches(file, "wheels.Controller", "/wheels/controller.cfc")
}

// pluginMixinIn is wheelsPluginMixinFunc over one plugins/ folder.
func (r *Resolver) pluginMixinIn(pluginsDir, class, name string) *parser.FunctionDef {
	entries, err := r.fs().ReadDir(pluginsDir)
	if err != nil {
		return nil
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		folder := filepath.Join(pluginsDir, entry.Name())

		cfc := filepath.Join(folder, entry.Name()+".cfc")
		if _, err := r.fs().Stat(cfc); err != nil {
			continue
		}

		if r.pluginMixesIn(folder, cfc, class, name) {
			return r.funcInFile(cfc, name)
		}
	}

	return nil
}

// pluginMixesIn reports whether the plugin in folder, whose CFC is cfc, mixes
// its function name into components of the kind class.
func (r *Resolver) pluginMixesIn(folder, cfc, class, name string) bool {
	if wheelsPluginLifecycle[strings.ToLower(name)] {
		return false
	}

	source := r.sourceInfo(cfc)
	text := source.content

	start, open, ok := parser.ComponentDeclarationSpan(text)
	if !ok {
		return false
	}

	header := text[start:open]

	// The loader skips a ServiceProvider plugin's functions entirely: they go
	// through the container's register and boot, never into a component.
	if impl, ok := declaredAttribute(header, "implements"); ok && strings.Contains(strings.ToLower(impl), "wheels.serviceproviderinterface") {
		return false
	}

	method, ok := parser.FunctionSpanNamed(source.functionSpans(), name)
	if !ok || !isPluginMethod(method) {
		return false
	}

	target := "global"

	if attr, ok := declaredAttribute(header, "mixin"); ok {
		target = attr
	}

	if manifest := r.pluginManifestMixins(folder); manifest != "" {
		target = manifest
	}

	if attr, ok := declaredAttribute(functionAttributes(text, method), "mixin"); ok {
		target = attr
	}

	// "global" is the whole value or nothing, as the loader compares it: in a
	// list it is one more name, and no kind is called that.
	if strings.EqualFold(target, "global") {
		return true
	}

	for t := range strings.SplitSeq(target, ",") {
		if strings.EqualFold(strings.TrimSpace(t), class) {
			return true
		}
	}

	return false
}

// isPluginMethod reports whether the loader finds the function on the plugin's
// instance: a method, in script or tag form, that is public or remote.
func isPluginMethod(s *parser.FunctionSpan) bool {
	if s.Body < 0 || s.Kind != parser.FunctionDeclared && s.Kind != parser.FunctionTag {
		return false
	}

	return s.Access == "" || strings.EqualFold(s.Access, "public") || strings.EqualFold(s.Access, "remote")
}

// pluginManifestMixins is the mixins field of a plugin's plugin.json, "" for
// none or no such file.
func (r *Resolver) pluginManifestMixins(folder string) string {
	data, err := r.fs().ReadFile(filepath.Join(folder, "plugin.json"))
	if err != nil {
		return ""
	}

	var manifest struct {
		Mixins string `json:"mixins"`
	}

	if json.Unmarshal(data, &manifest) != nil {
		return ""
	}

	return strings.TrimSpace(manifest.Mixins)
}

// functionAttributes is the part of a function's declaration in text that holds
// its attributes: a <cffunction> tag, or what a script function writes between
// its parameter list and its body.
func functionAttributes(text string, s *parser.FunctionSpan) string {
	from := s.Start
	if s.Kind != parser.FunctionTag {
		from = s.ParamsEnd
	}

	if from < 0 || from > s.Body || s.Body > len(text) {
		return ""
	}

	return text[from:s.Body]
}

// declaredAttribute is the value of attribute attr in a declaration, tag or
// script, quoted or bare, and whether it is there at all. The declaration is
// read as tokens, so a comment or another attribute's value that spells attr is
// not one.
func declaredAttribute(declaration, attr string) (string, bool) {
	tokens := scriptTokens(declaration)

	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].Kind != parser.TokIdent || !strings.EqualFold(tokens[i].Value, attr) || tokens[i+1].Kind != parser.TokEquals {
			continue
		}

		value := tokens[i+2].Value
		if tokens[i+2].Kind == parser.TokString && len(value) >= 2 {
			value = value[1 : len(value)-1]
		}

		return strings.TrimSpace(value), true
	}

	return "", false
}
