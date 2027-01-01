package resolve

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

type fw1Scope struct {
	managed, services, subsystems bool
}

// FW/1 constructs controllers/services outside its bean factory's search roots,
// then autowires their setters using that factory. Recognize the source-backed
// convention, not every folder named controllers or every Application setter.
func (r *Resolver) fw1SetterManaged(file string) bool {
	kind := filepath.Base(filepath.Dir(file))
	if !strings.EqualFold(kind, "controllers") && !strings.EqualFold(kind, "services") {
		return false
	}

	appDir := r.FindApplicationRoot(filepath.Dir(file))
	if appDir == "" {
		return false
	}

	r.mu.RLock()
	scope, found := r.fw1Scopes[appDir]
	r.mu.RUnlock()

	if !found {
		scope = r.readFW1Scope(appDir)
		r.mu.Lock()
		if r.fw1Scopes == nil {
			r.fw1Scopes = map[string]fw1Scope{}
		}

		r.fw1Scopes[appDir] = scope
		r.mu.Unlock()
	}

	if !scope.managed {
		return false
	}

	if strings.EqualFold(kind, "services") && !scope.services {
		return false
	}

	rel, err := filepath.Rel(appDir, file)
	if err != nil || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	if scope.subsystems {
		return len(parts) == 3
	}

	return len(parts) == 2
}

func (r *Resolver) readFW1Scope(appDir string) fw1Scope {
	file := filepath.Join(appDir, "Application.cfc")

	text, err := r.readText(file)
	if err != nil {
		return fw1Scope{}
	}

	pr := r.fw1Parse(file, text)

	base := r.ComponentPath(pr.Extends, appDir)
	if pr.Extends == "" || base == "" {
		return fw1Scope{}
	}

	text, err = r.readText(base)
	if err != nil {
		return fw1Scope{}
	}

	framework := r.fw1Parse(base, text)

	methods := map[string]bool{}
	for i := range framework.Funcs {
		methods[strings.ToLower(framework.Funcs[i].Name)] = true
	}
	// Require the framework's real implementation, including the injection
	// method, rather than trusting an extends basename or a preset stub.
	for _, name := range []string{"setbeanfactory", "getbeanfactory", "getcontroller", "autowire"} {
		if !methods[name] {
			return fw1Scope{}
		}
	}

	controllers, services := fw1Autowires(framework)
	if !controllers {
		return fw1Scope{}
	}

	factory := false

	for i := range pr.Funcs {
		if strings.EqualFold(pr.Funcs[i].Name, "setBeanFactory") {
			return fw1Scope{}
		}
	}

	calls := pr.AllCalls()
	for i := range calls {
		call := &calls[i]
		if strings.EqualFold(call.FuncName, "setBeanFactory") && (call.Variable == "" || strings.EqualFold(call.Variable, "this")) && (call.Caller == "" || strings.EqualFold(call.Caller, "setupApplication")) {
			factory = true
		}
		// A separate subsystem factory need not expose the workspace beans.
		if strings.EqualFold(call.FuncName, "setSubsystemBeanFactory") {
			return fw1Scope{}
		}
	}

	if !factory {
		return fw1Scope{}
	}

	settings := fw1Settings(pr.Content)
	if len(settings["usingsubsystems"]) == 0 && (len(settings["defaultsubsystem"]) > 0 || len(settings["sitewidelayoutsubsystem"]) > 0) {
		return fw1Scope{}
	}

	if values := settings["usingsubsystems"]; len(values) > 0 {
		for _, value := range values {
			if value != "true" && value != "false" || value != values[0] {
				return fw1Scope{}
			}
		}
	}
	// Only the conventional base, directly at this Application, is modeled.
	// Static defaults may be repeated inside setup methods. Runtime expressions
	// do not identify another on-disk scope; conflicting literal bases do.
	staticBase := len(settings["base"]) == 0
	for _, value := range settings["base"] {
		value = r.staticPath(value)
		if value == "" {
			continue
		}

		if !r.fw1BaseAtApplication(value, appDir) {
			return fw1Scope{}
		}

		staticBase = true
	}

	if !staticBase || len(settings["unsupported"]) > 0 {
		return fw1Scope{}
	}

	for _, key := range []string{"controllersfolder", "servicesfolder", "subsystemsfolder"} {
		for _, value := range settings[key] {
			if key == "subsystemsfolder" || value != strings.TrimSuffix(key, "folder") {
				return fw1Scope{}
			}
		}
	}
	// FW/1 3.5 introduced subsystemsFolder alongside legacy top-level subsystems.
	// Only the older getCachedComponent subsystem layout is modeled here.
	if !services && len(settings["usingsubsystems"]) > 0 && settings["usingsubsystems"][0] == "true" {
		return fw1Scope{}
	}

	return fw1Scope{managed: true, services: services, subsystems: len(settings["usingsubsystems"]) > 0 && settings["usingsubsystems"][0] == "true"}
}

func fw1Autowires(pr *parser.ParseResult) (controllers, services bool) {
	calls := pr.AllCalls()
	for i := range calls {
		call := &calls[i]
		if strings.EqualFold(call.FuncName, "autowire") && call.Variable == "" {
			switch strings.ToLower(call.Caller) {
			case "getcachedcomponent":
				controllers, services = true, true
			case "getcachedcontroller":
				controllers = true
			}
		}
	}

	return controllers, services
}

// Extract only direct framework settings, using scanner tokens so comments and
// quoted examples cannot manufacture a managed scope. Other config forms remain
// unsupported rather than guessing a subsystem layout.
func fw1Settings(content string) map[string][]string {
	out := map[string][]string{}

	walkActiveTokens(content, 7, func(a *activeTokens, tok *parser.Token) bool {
		if tok.Kind != parser.TokEquals {
			return false
		}

		if len(a.Previous) > 0 && strings.EqualFold(a.Previous[len(a.Previous)-1].Value, "framework") && a.Scanner.PeekSkipComments().Kind == parser.TokLBrace {
			out["unsupported"] = append(out["unsupported"], "struct config")
		}

		if key := fw1SettingName(a.Previous); key != "" {
			out[key] = append(out[key], fw1SettingValue(a.Scanner))

			return true
		}

		return false
	})

	return out
}

// FW1DefaultSubsystem is the subsystem the FW/1 application in dir takes an
// action to be in where it names none, or "" where dir holds no application
// that says: `variables.framework.defaultSubsystem = "core"`, or the same in a
// struct.
func (r *Resolver) FW1DefaultSubsystem(dir string) string {
	r.mu.RLock()
	name, found := r.fw1Defaults[dir]
	r.mu.RUnlock()

	if found {
		return name
	}

	if text, err := r.readText(filepath.Join(dir, "Application.cfc")); err == nil && lex.IndexFold(text, "defaultSubsystem") >= 0 {
		name = fw1DefaultSubsystem(text)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.fw1Defaults == nil {
		r.fw1Defaults = map[string]string{}
	}

	r.fw1Defaults[dir] = name

	return name
}

func fw1DefaultSubsystem(text string) string {
	name := ""

	walkActiveTokens(text, 1, func(a *activeTokens, tok *parser.Token) bool {
		if tok.Kind != parser.TokEquals && tok.Kind != parser.TokColon || len(a.Previous) == 0 ||
			!strings.EqualFold(strings.Trim(a.Previous[len(a.Previous)-1].Value, `"'`), "defaultSubsystem") {
			return false
		}

		value := a.Scanner.NextSkipComments()
		if written := strings.Trim(value.Value, `"'`); value.Kind == parser.TokString && name == "" && !strings.ContainsAny(written, "#./ ") {
			name = strings.Clone(written)
		}

		return true
	})

	return name
}

func fw1SettingName(tokens []parser.Token) string {
	n := len(tokens)
	if n < 3 || tokens[n-1].Kind != parser.TokIdent || tokens[n-2].Kind != parser.TokDot || !strings.EqualFold(tokens[n-3].Value, "framework") {
		return ""
	}

	if n >= 4 && tokens[n-4].Kind == parser.TokDot {
		if n < 5 || !strings.EqualFold(tokens[n-5].Value, "variables") || n >= 6 && tokens[n-6].Kind == parser.TokDot {
			return ""
		}
	}

	key := strings.ToLower(tokens[n-1].Value)
	switch key {
	case "base", "usingsubsystems", "defaultsubsystem", "sitewidelayoutsubsystem", "controllersfolder", "servicesfolder", "subsystemsfolder":
		return key
	default:
		return ""
	}
}

func fw1SettingValue(scanner *parser.Scanner) string {
	value := scanner.NextSkipComments()

	next := scanner.PeekSkipComments()
	ends := scanner.LineEndsStatement(value, next)

	switch next.Kind {
	case parser.TokSemicolon, parser.TokGT, parser.TokRBrace, parser.TokEOF:
		ends = true
	default:
	}

	if value.Kind != parser.TokString && value.Kind != parser.TokIdent || !ends {
		return "#unknown#"
	}

	if value.Kind == parser.TokString && len(value.Value) >= 2 {
		return value.Value[1 : len(value.Value)-1]
	}

	return strings.ToLower(value.Value)
}

func (r *Resolver) fw1BaseAtApplication(base, appDir string) bool {
	if !strings.HasPrefix(base, "/") {
		return cfpath.SamePath(filepath.Join(appDir, filepath.FromSlash(base)), appDir)
	}

	trimmed := strings.Trim(base, "/")

	segment, rest, _ := strings.Cut(trimmed, "/")
	for key, root := range r.EffectiveMappings(appDir) {
		if strings.EqualFold(strings.Trim(key, "/"), segment) && cfpath.SamePath(filepath.Join(root, filepath.FromSlash(rest)), appDir) {
			return true
		}
	}

	for _, root := range r.WorkspaceFolders {
		if cfpath.SamePath(filepath.Join(root, filepath.FromSlash(trimmed)), appDir) {
			return true
		}
	}

	return false
}

// fw1Parse is file, which holds text, parsed as readFW1Scope reads it: with no
// lookup, so it is the same for every view and kept on the owner. Each
// application root's view reads its own scope, and workers that miss one
// together each read it; they all parsed the same Application.cfc and the
// same framework, 18 of 21 parses on MasaCMS. A caller must not change it.
func (r *Resolver) fw1Parse(file, text string) *parser.ParseResult {
	o := r.owner()

	o.mu.Lock()

	entry := o.fw1Parses[file]
	if entry == nil || entry.text != text {
		if o.fw1Parses == nil {
			o.fw1Parses = map[string]*fw1ParseEntry{}
		}

		entry = &fw1ParseEntry{text: text}
		o.fw1Parses[file] = entry
	}
	o.mu.Unlock()

	entry.once.Do(func() {
		entry.pr = parser.ParseWithOptions(cfpath.ToURI(file), text, &parser.ParseOptions{ExtractCalls: true, ScanAllScopes: true})
	})

	return entry.pr
}

// fw1ParseEntry is one file's parse for the text it held when asked.
type fw1ParseEntry struct {
	once sync.Once
	text string
	pr   *parser.ParseResult
}
