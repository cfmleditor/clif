package resolve

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// WireBox registers a model under an id, and most ids are not the path to
// the component: `UserService@users` is the UserService in the users
// module's models, `RequestStorage@cbstorages` one in a module the
// workspace may not have installed, and `binder.map( "Mailer" ).to(
// "#moduleMapping#.models.MailService" )` an id that names no file at all.
// This file is what the workspace's ModuleConfig.cfc and config/WireBox.cfc
// say about ids, read the way ColdBox reads them:
//
//   - A module registers its models under `this.modelNamespace`, which
//     defaults to the module's name — its directory's.
//   - `this.cfmapping` is a mapping to the module's directory, so a dot-path
//     starting with it is inside the module.
//   - `map( id ).to( path )` is an id's component, `#moduleMapping#` being
//     the module's own directory.

// wireboxWorkspace is that knowledge, for one set of configuration files.
type wireboxWorkspace struct {
	key         [][]string
	namespaces  map[string][]string // lowercased namespace -> module directories
	written     map[string]string   // lowercased namespace -> as it is written
	manualRoots map[string]string   // evidence only, never used by wireboxID
	modelRoots  map[string][]string // eligible auto-mapped roots in those modules
	cfmappings  map[string]string   // lowercased cfmapping -> module directory
	ids         map[string]idTarget // lowercased id -> what it is mapped to
	modules     map[string][]string // lowercased folder name or alias -> module directories
	entryPoints map[string][]string // lowercased `a/b` that a module's URLs start with -> module directories
}

// idTarget is a `map( id ).to( path )`: path is a dot-path, read from dir.
type idTarget struct {
	path, dir string
	id        string // as it is written
}

// wirebox reads every ModuleConfig.cfc and config/WireBox.cfc the index
// holds, remembered until that set of files changes, as applicationHelpers
// is.
func (r *Resolver) wirebox() *wireboxWorkspace {
	if r.Index == nil {
		return nil
	}

	modules := r.Index.FindFilesByBasename("ModuleConfig")

	var binders []string

	for _, p := range r.Index.FindFilesByBasename("WireBox") {
		if strings.EqualFold(filepath.Base(filepath.Dir(p)), "config") {
			binders = append(binders, p)
		}
	}

	key := [][]string{modules, binders}

	r.mu.RLock()
	cached := r.wb
	r.mu.RUnlock()

	if cached != nil && slices.EqualFunc(cached.key, key, slices.Equal) {
		return cached
	}

	wb := &wireboxWorkspace{
		key:         key,
		namespaces:  map[string][]string{},
		written:     map[string]string{},
		manualRoots: map[string]string{},
		modelRoots:  map[string][]string{},
		cfmappings:  map[string]string{},
		ids:         map[string]idTarget{},
		modules:     map[string][]string{},
		entryPoints: map[string][]string{},
	}

	for _, m := range modules {
		src, err := vfs.ReadString(r.fs(), m)
		if err != nil {
			continue
		}

		dir := filepath.Dir(m)
		constructor := parser.ApplicationConstructor(src)
		properties, propertiesKnown := moduleAssignments(constructor, true)

		ns := filepath.Base(dir)
		if value := diString(properties["modelnamespace"]); propertiesKnown && value != "" {
			ns = strings.Clone(strings.TrimSpace(value))
		}

		// An event names a module by its folder or by one of its aliases.
		names := []string{filepath.Base(dir)}
		for _, alias := range diStrings(properties["aliases"]) {
			names = append(names, strings.Split(alias, ",")...)
		}

		for _, name := range names {
			if name = strings.Clone(strings.ToLower(strings.TrimSpace(name))); name != "" && !slices.Contains(wb.modules[name], dir) {
				wb.modules[name] = append(wb.modules[name], dir)
			}
		}

		// `shop:home.index` is the event it starts at, and no path.
		if entry := strings.Clone(strings.ToLower(strings.Trim(strings.TrimSpace(diString(properties["entrypoint"])), "/"))); entry != "" && !strings.Contains(entry, ":") {
			wb.entryPoints[entry] = append(wb.entryPoints[entry], dir)
		}

		nsKey := strings.Clone(strings.ToLower(ns))
		wb.written[nsKey] = ns

		wb.namespaces[nsKey] = append(wb.namespaces[nsKey], dir)
		if root := moduleModelRoot(src, dir); root != "" {
			wb.modelRoots[nsKey] = append(wb.modelRoots[nsKey], strings.Clone(root))
		} else if propertiesKnown && diString(properties["modelnamespace"]) != "" {
			if root := readModuleModelRoot(src, dir, false); root != "" {
				wb.manualRoots[dir] = strings.Clone(root)
			}
		}

		disabled, disabledSet := properties["disabled"]

		registered := propertiesKnown && (!disabledSet || len(disabled) == 1 && strings.EqualFold(disabled[0].Value, "false"))
		if registered {
			mapping := diString(properties["cfmapping"])
			if value, exists := properties["classmapping"]; exists {
				if class := diString(value); class != "" {
					mapping = class
				} else if len(value) != 1 || value[0].Kind != parser.TokString {
					mapping = ""
				}
			}

			if mapping != "" {
				wb.cfmappings[strings.Clone(strings.ToLower(strings.Trim(strings.TrimSpace(mapping), "/")))] = dir
			}
		}

		wb.addMaps(r.binderParse(m, src), dir)
	}

	for _, b := range binders {
		if text, err := r.readText(b); err == nil {
			// config/WireBox.cfc is the application's: its paths are read
			// from the application's root, the directory above config/.
			wb.addMaps(r.binderParse(b, text), filepath.Dir(filepath.Dir(b)))
		}
	}

	r.mu.Lock()
	r.wb = wb
	r.mu.Unlock()

	return wb
}

// binderParse is the parse of file, which holds src, that its binder maps
// are read from: its plain parse, or none when src cannot hold one.
func (r *Resolver) binderParse(file, src string) *parser.ParseResult {
	// `map( "id" ).to( "path" )`: a file without both words holds none.
	if !mentions(src, "map") || !mentions(src, "to") {
		return nil
	}

	return r.plainParseOf(file, src)
}

// addMaps records every `map( id ).to( path )` the parse pr recorded.
func (wb *wireboxWorkspace) addMaps(pr *parser.ParseResult, dir string) {
	for _, m := range binderMaps(pr) {
		id := strings.Clone(strings.ToLower(m[0]))
		if _, ok := wb.ids[id]; !ok {
			wb.ids[id] = idTarget{path: strings.Clone(m[1]), dir: dir, id: strings.Clone(m[0])}
		}
	}
}

// binderMaps are the `map( "id" ).to( "path" )` calls the parse pr
// recorded, each id and path trimmed: each call given one literal, the id
// holding no expression. A to() is the map()'s when the parse chains it on a
// map() hop, and the map() is the last one to close before it.
func binderMaps(pr *parser.ParseResult) [][2]string {
	var out [][2]string

	mapCalls := parsedCalls(pr, "map")
	if len(mapCalls) == 0 {
		return out
	}

	for _, to := range parsedCalls(pr, "to") {
		chain := to.site.Chain
		if len(chain) == 0 || !strings.EqualFold(parser.CallHopName(chain[len(chain)-1]), "map") {
			continue
		}

		var hop *parsedCall

		for i := range mapCalls {
			if mapCalls[i].end() <= to.name().Offset && (hop == nil || mapCalls[i].end() > hop.end()) {
				hop = &mapCalls[i]
			}
		}

		if hop == nil {
			continue
		}

		id, ok := soleString(hop.args())
		if !ok || strings.TrimSpace(id) == "" || strings.Contains(id, "#") {
			continue
		}

		if path, ok := soleString(to.args()); ok && strings.TrimSpace(path) != "" {
			out = append(out, [2]string{strings.TrimSpace(id), strings.TrimSpace(path)})
		}
	}

	return out
}

// wireboxID is ComponentPath's answer for a WireBox id: a mapped one's
// target, and `Name@namespace` the Name in that module's models. It reports
// whether component was an id it answers for; a plain dot-path is not, and
// is left to the lookups after it.
func (r *Resolver) wireboxID(component, baseDir string, visiting map[string]bool) (string, bool) {
	wb := r.wirebox()

	// Ids are looked up only for a component with no dot: a mapped target may
	// still alias another bare id (`map("A").to("B")`, `map("B").to("A")`), so
	// track visited ids to break cycles without overflowing the stack.
	if wb != nil && !strings.Contains(component, ".") {
		id := strings.ToLower(component)
		if visiting[id] {
			return "", true
		}

		if t, ok := wb.ids[id]; ok && !strings.EqualFold(t.path, component) {
			if visiting == nil {
				visiting = map[string]bool{}
			}

			visiting[id] = true
			defer delete(visiting, id)

			return r.idTargetPath(t, wb, visiting), true
		}
	}

	name, ns, qualified := strings.Cut(component, "@")
	if !qualified {
		return "", false
	}

	if wb != nil {
		if _, installed := wb.namespaces[strings.ToLower(ns)]; installed {
			return r.inModuleModels(name, wb.modelRoots[strings.ToLower(ns)], baseDir), true
		}
	}

	// When the module is not installed in the workspace, fall back to bundled
	// framework stubs for well-known module namespaces (e.g. QueryBuilder@qb,
	// JWTService@cbsecurity, MessageBox@cbmessagebox).
	if p := frameworkapi.ModuleModel(name, ns); p != "" {
		return p, true
	}

	// A namespace is part of the registration identity. Stripping it can
	// borrow an unrelated application's component of the same basename.
	return "", true
}

// MappedID reports whether a binder maps id to a path of its own: the id stays
// when the component it is mapped to is renamed.
func (r *Resolver) MappedID(id string) bool {
	wb := r.wirebox()
	if wb == nil {
		return false
	}

	_, mapped := wb.ids[strings.ToLower(id)]

	return mapped
}

// WireBoxIDs is each id WireBox has for a component of the workspace, as it is
// written, and the component: those a binder maps, the models of each module,
// `UserService@users`, and the application's own by their file's name.
func (r *Resolver) WireBoxIDs() map[string]string {
	wb := r.wirebox()
	if wb == nil {
		return nil
	}

	out := make(map[string]string, len(wb.ids))
	byLower := make(map[string]string, len(wb.ids))

	set := func(id, target string) {
		lower := strings.ToLower(id)
		if prev, exists := byLower[lower]; exists && prev != id {
			delete(out, prev)
		}

		byLower[lower] = id
		out[id] = target
	}

	var moduleDirs []string

	for _, dirs := range wb.namespaces {
		moduleDirs = append(moduleDirs, dirs...)
	}

	for _, u := range r.Index.ComponentFiles() {
		file := fileuri.Path(u)
		base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))

		// Each module that holds it, a module in another being in both.
		for ns, roots := range wb.modelRoots {
			if confine.Within(file, roots) {
				set(base+"@"+wb.written[ns], file)
			}
		}

		dir := strings.ToLower(filepath.ToSlash(filepath.Dir(file))) + "/"
		if (strings.Contains(dir, "/models/") || strings.Contains(dir, "/model/")) && !confine.Within(file, moduleDirs) {
			set(base, file)
		}
	}

	for _, t := range wb.ids {
		set(t.id, r.idTargetPath(t, wb, map[string]bool{}))
	}

	return out
}

// idTargetPath is the file a `map( id ).to( path )` names.
func (r *Resolver) idTargetPath(t idTarget, wb *wireboxWorkspace, visiting map[string]bool) string {
	path := t.path

	for _, token := range []string{"#moduleMapping#.", "#moduleMapping#/"} {
		if len(path) > len(token) && strings.EqualFold(path[:len(token)], token) {
			return r.componentPath(path[len(token):], t.dir, visiting)
		}
	}

	if first, rest, ok := strings.Cut(path, "."); ok {
		if dir, mapped := wb.cfmappings[strings.ToLower(first)]; mapped {
			if p := r.componentPath(rest, dir, visiting); p != "" {
				return p
			}
		}
	}

	return r.componentPath(path, t.dir, visiting)
}

// inModuleModels is the component called name among the models of any of
// the module directories: ColdBox maps a module's models directory, every
// component in it under its file name. A workspace holding several
// applications holds a copy of a module in each (coldbox-samples has a
// cbstorages per sample app), and the copy that answers is the one in the
// caller's application (sameApplication); two or more there, or none and
// several elsewhere, is ambiguous.
func (r *Resolver) inModuleModels(name string, dirs []string, baseDir string) string {
	if len(dirs) == 0 || name == "" || strings.ContainsAny(name, "./\\") {
		return ""
	}

	var hits []string

	for _, c := range r.Index.FindFilesByBasename(name) {
		for _, d := range dirs {
			if underAny([]string{d}, c) {
				hits = append(hits, c)
			}
		}
	}

	if len(hits) == 0 {
		return ""
	}

	slices.Sort(hits)

	hits = slices.Compact(hits)
	if len(hits) > 1 && baseDir != "" {
		hits = slices.DeleteFunc(hits, func(hit string) bool { return !sameApplication(hit, baseDir) })
	}

	if len(hits) != 1 {
		return ""
	}

	return hits[0]
}

// sameApplication reports whether the module file hit belongs to the
// application baseDir is in: the directory holding hit's nearest `modules`
// folder is an ancestor of baseDir (or baseDir itself).
func sameApplication(hit, baseDir string) bool {
	dir := filepath.Dir(hit)
	for {
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}

		if strings.EqualFold(filepath.Base(dir), "modules") {
			return underAny([]string{parent}, baseDir)
		}

		dir = parent
	}
}

// moduleModelRoot follows the two ColdBox configuration stages: public
// properties are captured before configure(), and variables.conventions after.
// Unknown control flow and child injector ownership are withheld.
func moduleModelRoot(content, dir string) string {
	key := textKey{text: parser.FingerprintOf(content), extra: dir}

	moduleRootMu.Lock()
	root, ok := moduleRoots[key]
	moduleRootMu.Unlock()

	if ok {
		return root
	}

	root = readModuleModelRoot(content, dir, true)

	moduleRootMu.Lock()
	if len(moduleRoots) >= maxModuleMemo {
		clear(moduleRoots)
	}

	moduleRoots[key] = root
	moduleRootMu.Unlock()

	return root
}

// textKey is a memo key: a file's text, by its fingerprint so an entry holds
// none of it, and what else the answer depends on.
type textKey struct {
	text  parser.TextFingerprint
	extra string
}

// maxModuleMemo bounds the module memos, a count of files, cleared when
// reached.
const maxModuleMemo = 1024

// moduleRoots and moduleWrites keep moduleModelRoot's and moduleAssignments'
// answers by text: each is a function of it, and the WireBox facts a view
// builds read every ModuleConfig again for each view, three or four times a
// file.
var (
	moduleRootMu  sync.Mutex
	moduleRoots   = map[textKey]string{}
	moduleWriteMu sync.Mutex
	moduleWrites  = map[textKey]moduleWriteAnswer{}
)

type moduleWriteAnswer struct {
	writes map[string][]parser.Token
	ok     bool
}

func readModuleModelRoot(content, dir string, auto bool) string {
	constructor, methods := parser.ApplicationSections(content)

	flags, ok := moduleAssignments(constructor, true)
	if !ok {
		return ""
	}

	if !auto && len(flags["automapmodels"]) == 0 {
		return ""
	}

	for key, required := range map[string]bool{"automapmodels": auto, "activate": true, "disabled": false, "moduleinjector": false} {
		if value, exists := flags[key]; exists {
			if len(value) != 1 || !strings.EqualFold(value[0].Value, "true") && !strings.EqualFold(value[0].Value, "false") || strings.EqualFold(value[0].Value, "true") != required {
				return ""
			}
		}
	}

	if value, exists := flags["modelnamespace"]; exists && diString(value) == "" {
		return ""
	}

	cfg, ok := moduleAssignments(constructor, false)
	if !ok {
		return ""
	}

	if configure, exists := methods["configure"]; exists {
		if configure == "" {
			return ""
		}

		writes, valid := moduleAssignments(configure, false)
		if !valid {
			return ""
		}

		maps.Copy(cfg, writes)
	}
	// Environment methods execute after configure when selected at runtime. An
	// unknown environment must not turn a potentially changed root into a default.
	for name, method := range methods {
		if name == "configure" || name == "onload" || name == "onunload" {
			continue
		}

		for _, token := range allTokens(method) {
			if strings.EqualFold(token.Value, "conventions") {
				return ""
			}
		}
	}

	folder := "models"
	if value, exists := cfg["conventions.modelslocation"]; exists {
		folder = diString(value)
	}

	if folder == "" || strings.ContainsAny(folder, "#\\") {
		return ""
	}

	root := filepath.Join(dir, filepath.FromSlash(folder))
	if !underAny([]string{dir}, root) || root == dir {
		return ""
	}

	return root
}

// moduleAssignments reads literal dot/bracket writes in source order. A whole
// conventions struct replaces earlier fields, including the default location.
func moduleAssignments(source string, public bool) (map[string][]parser.Token, bool) {
	key := textKey{text: parser.FingerprintOf(source)}
	if public {
		key.extra = "public"
	}

	moduleWriteMu.Lock()
	held, ok := moduleWrites[key]
	moduleWriteMu.Unlock()

	if !ok {
		held.writes, held.ok = readModuleAssignments(source, public)
		// The tokens are cut from the source; copied, an entry holds none of it.
		for k, toks := range held.writes {
			kept := make([]parser.Token, len(toks))
			for i, t := range toks {
				t.Value = strings.Clone(t.Value)
				kept[i] = t
			}

			held.writes[k] = kept
		}

		moduleWriteMu.Lock()
		if len(moduleWrites) >= maxModuleMemo {
			clear(moduleWrites)
		}

		moduleWrites[key] = held
		moduleWriteMu.Unlock()
	}

	// A caller merges into the map it is given; the tokens are only read.
	return maps.Clone(held.writes), held.ok
}

func readModuleAssignments(source string, public bool) (map[string][]parser.Token, bool) {
	result := map[string][]parser.Token{}
	sc := parser.NewSourceScanner(source)

	var prefix []parser.Token

	guarded := false

	for {
		token := sc.NextSkipComments()
		if token.Kind == parser.TokEOF {
			if !public && moduleConventionsReference(prefix) {
				return nil, false
			}

			break
		}

		if token.Kind == parser.TokIdent && slices.Contains([]string{"if", "else", "switch", "for", "while", "try", "catch"}, strings.ToLower(token.Value)) {
			guarded = true
		}

		if token.Kind != parser.TokEquals {
			prefix = append(prefix, token)

			continue
		}

		target, from := diConfigAssignmentTarget(prefix)
		if !public && (moduleConventionsReference(prefix[:max(0, from)]) || from > 0 && strings.EqualFold(prefix[from-1].Value, "var") && moduleConventionsReference(prefix[from:])) {
			return nil, false
		}

		lhs := prefix
		target = strings.ToLower(target)

		value := diReadValue(sc)
		if !public && moduleConventionsReference(value) {
			return nil, false
		}

		prefix = nil

		var key string

		switch {
		case public && strings.HasPrefix(target, "this."):
			key = strings.TrimPrefix(target, "this.")
			if !slices.Contains([]string{"automapmodels", "modelnamespace", "moduleinjector", "activate", "disabled", "cfmapping", "classmapping", "aliases", "entrypoint"}, key) {
				continue
			}

			// Another name for the module, or its URL, changes nothing the
			// rest say.
			if (key == "aliases" || key == "entrypoint") && guarded {
				continue
			}
		case !public:
			key = strings.TrimPrefix(target, "variables.")
			if key != "conventions" && key != "conventions.modelslocation" {
				if moduleConventionsReference(lhs) {
					return nil, false
				}

				continue
			}
		default:
			continue
		}

		if guarded {
			return nil, false
		}

		if key == "conventions" {
			fields, ok := diStruct(value)
			if !ok {
				return nil, false
			}

			result["conventions.modelslocation"] = []parser.Token{{Kind: parser.TokString, Value: `"models"`}}
			if location, exists := fields["modelslocation"]; exists {
				result["conventions.modelslocation"] = location
			}
		} else {
			result[key] = value
		}
	}

	return result, true
}

// Only bare/variables conventions are the configuration value. A public or
// other object's member of the same name is unrelated.
func moduleConventionsReference(tokens []parser.Token) bool {
	for i, token := range tokens {
		if token.Kind != parser.TokIdent || !strings.EqualFold(token.Value, "conventions") {
			continue
		}

		if i > 0 && tokens[i-1].Kind == parser.TokDot && (i < 2 || !strings.EqualFold(tokens[i-2].Value, "variables")) {
			continue
		}

		return true
	}

	return false
}

// inModuleMapping resolves a dot-path whose first segment is a module's
// cfmapping, inside the module.
func (r *Resolver) inModuleMapping(component string) string {
	first, rest, ok := strings.Cut(component, ".")
	if !ok || rest == "" {
		return ""
	}

	wb := r.wirebox()
	if wb == nil {
		return ""
	}

	dir, mapped := wb.cfmappings[strings.ToLower(first)]
	if !mapped {
		return ""
	}

	return r.ComponentPath(rest, dir)
}

// uninstalledModule reports whether component is an id of a module the
// workspace does not hold — `RequestStorage@cbstorages` with no cbstorages
// module in sight — which is the module not being installed, not a
// component that is missing.
func (r *Resolver) uninstalledModule(component string) bool {
	// A component named by its file may lie in a folder with an @ in its name.
	_, ns, ok := strings.Cut(component, "@")
	if !ok || ns == "" || abspath.Rooted(component) {
		return false
	}

	wb := r.wirebox()

	return wb == nil || len(wb.namespaces[strings.ToLower(ns)]) == 0
}

// UnregisteredModel suggests source for an unbound WireBox ID only inside
// the declaring module. A matching file cannot establish registration when
// the module explicitly disables automatic model mapping.
func (r *Resolver) UnregisteredModel(id, file string) string {
	name, ns, ok := strings.Cut(strings.ToLower(id), "@")
	if !ok || name == "" || ns == "" || strings.ContainsAny(ns, "@#/\\") {
		return ""
	}

	wb := r.wirebox()
	if wb == nil || len(wb.namespaces[ns]) != 1 {
		return ""
	}

	if _, mapped := wb.ids[strings.ToLower(id)]; mapped {
		return ""
	}

	dir := wb.namespaces[ns][0]

	root := wb.manualRoots[dir]
	if root == "" || !underAny([]string{dir}, file) {
		return ""
	}

	path := r.inModuleModels(name, []string{root}, "")
	if path == "" {
		return ""
	}
	// A nested module owns its own callers and models.
	for _, dirs := range wb.namespaces {
		for _, other := range dirs {
			if other != dir && underAny([]string{dir}, other) && (underAny([]string{other}, file) || underAny([]string{other}, path)) {
				return ""
			}
		}
	}

	return path
}
