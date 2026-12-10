package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// Methods that ColdBox modules add to objects at run time, where the
// workspace may not hold the module: a project installs its modules with
// CommandBox and rarely commits them. Each is a rule of the module's own,
// read from its source at the commit named, and each list is only what that
// source declares.

// moduleHelpers are the functions a module's `this.applicationHelper`
// template declares, which ColdBox mixes into every handler, interceptor,
// view and layout. helpers.go finds them when the module is on disk and a
// preset says where they go; these are for when neither holds.
var moduleHelpers = map[string]string{
	// coldbox-modules/cbi18n@79418694 helpers/Mixins.cfm; $r is
	// `variables.$r = variables.getResource`.
	"getfwlocale": "cbi18n", "setfwlocale": "cbi18n", "getresource": "cbi18n",
	"$r": "cbi18n", "i18n": "cbi18n", "resourceservice": "cbi18n",
	// coldbox-modules/cbfs@def71cdf helpers/Mixins.cfm.
	"cbfs": "cbfs",
	// ColdBox's own HTMLHelper module, system/modules/HTMLHelper.
	"addasset": "HTMLHelper",
	// coldbox-modules/cbvalidation@b700fab0 helpers/Mixins.cfm.
	"validate": "cbvalidation", "validateorfail": "cbvalidation", "getvalidationmanager": "cbvalidation",
	"validatemodel": "cbvalidation", "validatehasvalue": "cbvalidation", "validateisnullorempty": "cbvalidation",
	"assert": "cbvalidation",
	// coldbox-modules/cbsecurity@a890b0cb helpers/mixins.cfm.
	"jwtauth": "cbsecurity", "cbsecure": "cbsecurity",
	// coldbox-modules/cbauth@cb4dce99 helpers/Mixins.cfm.
	"auth": "cbauth",
	// coldbox-modules/cbmessagebox@4bbbf8c8 helpers/mixins.cfm.
	"cbmessagebox": "cbmessagebox",
}

// moduleHelper reports whether a bare call to funcName in pr is a module
// helper ColdBox mixes into it: a helper by name, in a component whose
// extends chain reaches ColdBox.
func (r *Resolver) moduleHelper(pr *parser.ParseResult, funcName, baseDir string) (module string, ok bool) {
	module, ok = moduleHelpers[strings.ToLower(funcName)]
	if !ok || !pr.URI.IsFile() {
		return "", false
	}

	return module, r.reachesColdBox(fileuri.Path(pr.URI), baseDir)
}

// reachesColdBox reports whether the component at path extends one of
// ColdBox's own, directly or through its bases.
func (r *Resolver) reachesColdBox(path, baseDir string) bool {
	return walkAncestors(path, 12, func(path string) (string, bool) {
		ext, ok := r.extendsOf(path, cfpath.ToURI(path))
		if !ok || ext == "" {
			return "", false
		}

		if len(ext) > len("coldbox.system.") && strings.EqualFold(ext[:len("coldbox.system.")], "coldbox.system.") {
			return "", true
		}

		next := r.ComponentPath(ext, filepath.Dir(path))
		if next == "" {
			next = r.ComponentPath(ext, baseDir)
		}

		return next, false
	})
}

// declaresMemento reports whether text's code assigns this.memento.
func declaresMemento(text string) bool {
	for _, code := range textCode(text) {
		for i := 0; i+3 < len(code); i++ {
			if isWord(code[i], "this") && code[i+1].Kind == parser.TokDot && isWord(code[i+2], "memento") && isAssignAt(code, i+3) {
				return true
			}
		}
	}

	return false
}

// mementoFunc is getMemento() on a component that declares `this.memento`,
// itself or through its extends chain: mementifier
// (coldbox-modules/mementifier@d7113dbb, interceptors/Mementifier.cfc)
// injects it into every ORM entity and WireBox object carrying one, unless
// the object has its own.
func (r *Resolver) mementoFunc(chain []string, funcName string) *parser.FunctionDef {
	if !strings.EqualFold(funcName, "getMemento") {
		return nil
	}

	for _, p := range chain {
		text, err := r.readText(p)
		if err != nil || !mentions(text, "this.memento") || !declaresMemento(text) {
			continue
		}

		return &parser.FunctionDef{Name: funcName, URI: cfpath.ToURI(p), ReturnType: "struct"}
	}

	return nil
}
