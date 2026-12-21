package resolve

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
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
// mixed into another kind, is still reported.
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
			return r.pluginMixinIn(filepath.Join(dir, "plugins"), class, name)
		}

		if parent := filepath.Dir(dir); parent == dir {
			return nil
		}
	}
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

	if m, ok := r.sourceMethods(cfc)[strings.ToLower(name)]; !ok || !m.public {
		return false
	}

	data, err := r.fs().ReadFile(cfc)
	if err != nil {
		return false
	}

	text := string(data)

	// The loader skips a ServiceProvider plugin's functions entirely: they go
	// through the container's register and boot, never into a component.
	header := wheelsComponentHeader(text)
	if impl, ok := wheelsMixinAttr(header, "implements"); ok && strings.Contains(strings.ToLower(impl), "wheels.serviceproviderinterface") {
		return false
	}

	target := "global"

	if attr, ok := wheelsMixinAttr(header, "mixin"); ok {
		target = attr
	}

	if manifest := r.pluginManifestMixins(folder); manifest != "" {
		target = manifest
	}

	if attr, ok := wheelsMixinAttr(wheelsFunctionHeader(text, name), "mixin"); ok {
		target = attr
	}

	for t := range strings.SplitSeq(target, ",") {
		t = strings.TrimSpace(t)
		if strings.EqualFold(t, "global") || strings.EqualFold(t, class) {
			return true
		}
	}

	return false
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

// wheelsComponentHeader is the text of the component's own opening tag or
// statement: from its keyword to the brace or the tag's close.
func wheelsComponentHeader(text string) string {
	start := lex.IndexFold(text, "component")
	if start < 0 {
		return ""
	}

	return wheelsHeaderFrom(text, start)
}

// wheelsFunctionHeader is the declaration of the function name, in script or
// tag form, or "" when the text declares none.
func wheelsFunctionHeader(text, name string) string {
	if at := lex.IndexFold(text, "function "+name+"("); at >= 0 {
		return wheelsHeaderFrom(text, at)
	}

	if at := lex.IndexFold(text, `name="`+name+`"`); at >= 0 {
		open := strings.LastIndex(text[:at], "<")
		if open >= 0 {
			return wheelsHeaderFrom(text, open)
		}
	}

	return ""
}

// wheelsHeaderFrom is the text from at to the first brace or tag close after it.
func wheelsHeaderFrom(text string, at int) string {
	end := strings.IndexAny(text[at:], "{>")
	if end < 0 {
		return text[at:]
	}

	return text[at : at+end]
}

// wheelsMixinAttr is the value of attribute attr in a declaration's header,
// quoted or bare, and whether it is there at all.
func wheelsMixinAttr(header, attr string) (string, bool) {
	for from := 0; ; {
		at := lex.IndexFoldFrom(header, attr, from)
		if at < 0 {
			return "", false
		}

		from = at + len(attr)

		if at > 0 && !strings.ContainsRune(" \t\r\n\"'", rune(header[at-1])) {
			continue
		}

		rest := strings.TrimLeft(header[from:], " \t\r\n")
		if !strings.HasPrefix(rest, "=") {
			continue
		}

		value := strings.TrimLeft(rest[1:], " \t\r\n")
		if value == "" {
			return "", false
		}

		if q := value[0]; q == '"' || q == '\'' {
			if end := strings.IndexByte(value[1:], q); end >= 0 {
				return value[1 : 1+end], true
			}

			return "", false
		}

		if end := strings.IndexAny(value, " \t\r\n"); end >= 0 {
			return value[:end], true
		}

		return value, true
	}
}
