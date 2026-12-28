package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

type frameworkSettingKind uint8

const (
	settingKindColdBoxApp frameworkSettingKind = iota + 1
	settingKindColdBoxConfig
	settingKindColdBoxModule
	settingKindWheels
)

const (
	maxSettingNestDepth   = 8
	maxSettingPreviewLen  = 80
	maxModuleWalkDepth    = 4
	maxSettingConfigFiles = 256
)

type frameworkSettingDecl struct {
	Key       string
	Module    string
	Kind      frameworkSettingKind
	Value     string
	IsLiteral bool
	Component string
	Env       string
	File      string
	Line      int
	Col       int
	EndCol    int
}

type frameworkModuleDecl struct {
	Name       string
	Title      string
	File       string
	Line       int
	Col        int
	EndCol     int
	FromConfig bool // true when declared by ModuleConfig.cfc itself
}

type frameworkSettingsIndex struct {
	appSettings    map[string][]frameworkSettingDecl
	appOrder       []string
	modules        map[string]frameworkModuleDecl
	moduleOrder    []string
	moduleSettings map[string]map[string][]frameworkSettingDecl
	wheelsSettings map[string][]frameworkSettingDecl
	wheelsOrder    []string
	watchedFiles   map[string]bool
}

func newFrameworkSettingsIndex() *frameworkSettingsIndex {
	return &frameworkSettingsIndex{
		appSettings:    map[string][]frameworkSettingDecl{},
		modules:        map[string]frameworkModuleDecl{},
		moduleSettings: map[string]map[string][]frameworkSettingDecl{},
		wheelsSettings: map[string][]frameworkSettingDecl{},
		watchedFiles:   map[string]bool{},
	}
}

func (idx *frameworkSettingsIndex) addAppSetting(d *frameworkSettingDecl) {
	if d.Key == "" {
		return
	}

	low := strings.ToLower(d.Key)
	if _, ok := idx.appSettings[low]; !ok {
		idx.appOrder = append(idx.appOrder, low)
	}

	idx.appSettings[low] = append(idx.appSettings[low], *d)
}

func (idx *frameworkSettingsIndex) addModule(m *frameworkModuleDecl) {
	if m.Name == "" {
		return
	}

	low := strings.ToLower(m.Name)
	if _, ok := idx.modules[low]; !ok {
		idx.moduleOrder = append(idx.moduleOrder, low)
		idx.modules[low] = *m

		return
	}

	cur := idx.modules[low]
	if (m.FromConfig && !cur.FromConfig) || (cur.File == "" && m.File != "") {
		if m.Title == "" {
			m.Title = cur.Title
		}

		idx.modules[low] = *m
	} else if cur.Title == "" && m.Title != "" {
		cur.Title = m.Title
		idx.modules[low] = cur
	}
}

func (idx *frameworkSettingsIndex) addModuleSetting(d *frameworkSettingDecl) {
	if d.Module == "" || d.Key == "" {
		return
	}

	lowMod := strings.ToLower(d.Module)
	if _, ok := idx.modules[lowMod]; !ok {
		idx.addModule(&frameworkModuleDecl{
			Name:   d.Module,
			File:   d.File,
			Line:   d.Line,
			Col:    d.Col,
			EndCol: d.EndCol,
		})
	}

	if idx.moduleSettings[lowMod] == nil {
		idx.moduleSettings[lowMod] = map[string][]frameworkSettingDecl{}
	}

	lowKey := strings.ToLower(d.Key)
	idx.moduleSettings[lowMod][lowKey] = append(idx.moduleSettings[lowMod][lowKey], *d)
}

func (idx *frameworkSettingsIndex) addWheelsSetting(d *frameworkSettingDecl) {
	if d.Key == "" {
		return
	}

	low := strings.ToLower(d.Key)
	if _, ok := idx.wheelsSettings[low]; !ok {
		idx.wheelsOrder = append(idx.wheelsOrder, low)
	}

	idx.wheelsSettings[low] = append(idx.wheelsSettings[low], *d)
}

func (idx *frameworkSettingsIndex) finalize() {
	slices.Sort(idx.appOrder)
	slices.Sort(idx.moduleOrder)
	slices.Sort(idx.wheelsOrder)

	// Keep base declarations (Env == "") ahead of environment overrides.
	sortDecls := func(decls []frameworkSettingDecl) {
		slices.SortStableFunc(decls, func(a, b frameworkSettingDecl) int {
			if (a.Env == "") != (b.Env == "") {
				if a.Env == "" {
					return -1
				}

				return 1
			}

			return 0
		})
	}

	for _, decls := range idx.appSettings {
		sortDecls(decls)
	}

	for _, modMap := range idx.moduleSettings {
		for _, decls := range modMap {
			sortDecls(decls)
		}
	}

	for _, decls := range idx.wheelsSettings {
		sortDecls(decls)
	}
}

func (idx *frameworkSettingsIndex) moduleKeysSorted(module string) []string {
	m := idx.moduleSettings[strings.ToLower(module)]
	if len(m) == 0 {
		return nil
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return keys
}

func (s *Server) hasFramework(name string) bool {
	for _, fw := range s.effectiveFrameworks() {
		if strings.EqualFold(fw, name) {
			return true
		}
	}

	return false
}

func isFrameworkSettingsFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))

	if strings.EqualFold(filepath.Base(filepath.Dir(path)), "modules") && strings.HasSuffix(base, ".cfc") &&
		strings.EqualFold(filepath.Base(filepath.Dir(filepath.Dir(path))), "config") {
		return true
	}

	return base == "coldbox.cfc" || base == "moduleconfig.cfc" || base == "settings.cfm"
}

func (s *Server) invalidateFrameworkSettings() {
	s.settingsMu.Lock()
	s.cachedSettings = nil
	s.settingsEpoch++
	s.settingsMu.Unlock()
}

// frameworkSettings are the settings of the application file is in.
func (s *Server) frameworkSettings(file string) *frameworkSettingsIndex {
	hasColdBox := s.hasFramework("coldbox")
	hasWheels := s.hasFramework("wheels")

	if !hasColdBox && !hasWheels {
		return nil
	}

	app := s.settingsApplication(file)

	s.settingsMu.Lock()
	idx, epoch := s.cachedSettings[app], s.settingsEpoch
	s.settingsMu.Unlock()

	if idx != nil {
		return idx
	}

	roots := []string{app}
	if app == "" {
		roots = s.searchRoots()
	}

	idx = s.buildFrameworkSettingsIndex(roots, hasColdBox, hasWheels)

	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()

	// A file that changed while it was being read is read again next time.
	if s.settingsEpoch == epoch {
		if s.cachedSettings == nil {
			s.cachedSettings = map[string]*frameworkSettingsIndex{}
		}

		s.cachedSettings[app] = idx
	}

	return idx
}

// settingsApplication is the application below a workspace root that file is
// in: the nearest folder above it with a config folder that holds settings. ""
// for the workspace's own.
func (s *Server) settingsApplication(file string) string {
	roots := s.searchRoots()

	for dir := filepath.Dir(file); ; {
		parent := filepath.Dir(dir)
		if parent == dir || slices.Contains(roots, dir) || !confine.Within(dir, roots) {
			return ""
		}

		if s.holdsSettings(filepath.Join(dir, "config")) || s.holdsSettings(filepath.Join(dir, "app", "config")) {
			// `app/config` is that of the folder app is in.
			if strings.EqualFold(filepath.Base(dir), "app") {
				dir = parent
			}

			if slices.Contains(roots, dir) {
				return ""
			}

			return dir
		}

		dir = parent
	}
}

func (s *Server) holdsSettings(dir string) bool {
	entries, err := s.FS.ReadDir(dir)

	return err == nil && slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return !e.IsDir() && isFrameworkSettingsFile(e.Name())
	})
}

func (s *Server) readSettingsSource(path string) (string, bool) {
	u := fileuri.To(path)

	s.mu.RLock()
	doc, open := s.documents[u]
	s.mu.RUnlock()

	if open {
		return doc, true
	}

	text, err := vfs.ReadString(s.FS, path)
	if err != nil {
		return "", false
	}

	return text, true
}

func (s *Server) buildFrameworkSettingsIndex(roots []string, hasColdBox, hasWheels bool) *frameworkSettingsIndex {
	idx := newFrameworkSettingsIndex()
	scanned := 0

	for _, root := range roots {
		if hasColdBox {
			s.scanColdBoxRoot(idx, root, &scanned)
		}

		if hasWheels {
			s.scanWheelsRoot(idx, root, &scanned)
		}
	}

	idx.finalize()

	return idx
}

func (s *Server) scanColdBoxRoot(idx *frameworkSettingsIndex, root string, scanned *int) {
	for _, rel := range []string{"config", filepath.Join("app", "config")} {
		dir := filepath.Join(root, rel)

		entries, err := s.FS.ReadDir(dir)
		if err != nil {
			continue
		}

		s.scanModuleOverrides(idx, filepath.Join(dir, "modules"), scanned)

		for _, ent := range entries {
			if ent.IsDir() || !strings.EqualFold(ent.Name(), "ColdBox.cfc") {
				continue
			}

			if *scanned >= maxSettingConfigFiles {
				return
			}

			path := filepath.Clean(filepath.Join(dir, ent.Name()))
			if idx.watchedFiles[path] {
				continue
			}

			idx.watchedFiles[path] = true
			*scanned++

			if src, ok := s.readSettingsSource(path); ok {
				scanColdBoxConfigFile(idx, path, src, "")
			}
		}
	}

	for _, modRoot := range []string{"modules", "modules_app"} {
		base := filepath.Join(root, modRoot)
		s.scanColdBoxModulesDir(idx, base, 0, scanned)
	}
}

// scanModuleOverrides reads config/modules, where an application keeps a
// component for each module whose settings it changes: `return { … }` in its
// configure().
func (s *Server) scanModuleOverrides(idx *frameworkSettingsIndex, dir string, scanned *int) {
	entries, err := s.FS.ReadDir(dir)
	if err != nil {
		return
	}

	for _, ent := range entries {
		module, isCFC := cutSuffixFold(ent.Name(), ".cfc")

		path := filepath.Clean(filepath.Join(dir, ent.Name()))
		if !isCFC || ent.IsDir() || idx.watchedFiles[path] || *scanned >= maxSettingConfigFiles {
			continue
		}

		idx.watchedFiles[path] = true
		*scanned++

		src, ok := s.readSettingsSource(path)
		if !ok {
			continue
		}

		c := &coldBoxScanCtx{idx: idx, file: path, src: src, lines: parser.NewLineTable(src), toks: tokenizeSettingsSource(src)}
		env := ""

		for i := 0; i+1 < len(c.toks); i++ {
			next := c.toks[i+1]

			switch {
			case c.toks[i].Kind != parser.TokIdent:
			case strings.EqualFold(c.toks[i].Value, "function") && next.Kind == parser.TokIdent:
				env = coldBoxFuncEnv(next.Value, false)
			case strings.EqualFold(c.toks[i].Value, "return") && next.Kind == parser.TokLBrace:
				if end := c.scanStructLiteral(i+1, &settingsTarget{root: "modulesettings", prefix: []string{module}}, env, 0); end > i {
					i = end
				}
			}
		}
	}
}

func cutSuffixFold(s, suffix string) (string, bool) {
	at := len(s) - len(suffix)
	if at <= 0 || !strings.EqualFold(s[at:], suffix) {
		return s, false
	}

	return s[:at], true
}

func (s *Server) scanColdBoxModulesDir(idx *frameworkSettingsIndex, dir string, depth int, scanned *int) {
	if depth > maxModuleWalkDepth || *scanned >= maxSettingConfigFiles {
		return
	}

	entries, err := s.FS.ReadDir(dir)
	if err != nil {
		return
	}

	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}

		name := ent.Name()
		if isSkippedSettingsDir(name) {
			continue
		}

		modDir := filepath.Join(dir, name)

		subEntries, err := s.FS.ReadDir(modDir)
		if err != nil {
			continue
		}

		for _, sub := range subEntries {
			if !sub.IsDir() && strings.EqualFold(sub.Name(), "ModuleConfig.cfc") {
				if *scanned >= maxSettingConfigFiles {
					return
				}

				path := filepath.Clean(filepath.Join(modDir, sub.Name()))
				if !idx.watchedFiles[path] {
					idx.watchedFiles[path] = true
					*scanned++

					if src, ok := s.readSettingsSource(path); ok {
						scanColdBoxConfigFile(idx, path, src, name)
					}
				}
			}

			if sub.IsDir() && (strings.EqualFold(sub.Name(), "modules") || strings.EqualFold(sub.Name(), "modules_app")) {
				s.scanColdBoxModulesDir(idx, filepath.Join(modDir, sub.Name()), depth+1, scanned)
			}
		}
	}
}

func (s *Server) scanWheelsRoot(idx *frameworkSettingsIndex, root string, scanned *int) {
	for _, rel := range []string{"config", filepath.Join("app", "config")} {
		cfgDir := filepath.Join(root, rel)

		entries, err := s.FS.ReadDir(cfgDir)
		if err != nil {
			continue
		}

		for _, ent := range entries {
			if *scanned >= maxSettingConfigFiles {
				return
			}

			if !ent.IsDir() && strings.EqualFold(ent.Name(), "settings.cfm") {
				s.scanWheelsFile(idx, filepath.Join(cfgDir, ent.Name()), "", scanned)

				continue
			}

			if ent.IsDir() && !isSkippedSettingsDir(ent.Name()) {
				envDir := filepath.Join(cfgDir, ent.Name())

				subEntries, err := s.FS.ReadDir(envDir)
				if err != nil {
					continue
				}

				for _, sub := range subEntries {
					if !sub.IsDir() && strings.EqualFold(sub.Name(), "settings.cfm") {
						s.scanWheelsFile(idx, filepath.Join(envDir, sub.Name()), ent.Name(), scanned)
					}
				}
			}
		}
	}
}

func (s *Server) scanWheelsFile(idx *frameworkSettingsIndex, path, env string, scanned *int) {
	path = filepath.Clean(path)
	if idx.watchedFiles[path] || *scanned >= maxSettingConfigFiles {
		return
	}

	idx.watchedFiles[path] = true
	*scanned++

	if src, ok := s.readSettingsSource(path); ok {
		scanWheelsSettingsFile(idx, path, src, env)
	}
}

func isSkippedSettingsDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}

	switch strings.ToLower(name) {
	case "node_modules", "target", "dist", "build", "vendor":
		return true
	}

	return false
}

// ---------------------------------------------------------------------------
// ColdBox ColdBox.cfc & ModuleConfig.cfc scanner
// ---------------------------------------------------------------------------

func tokenizeSettingsSource(src string) []parser.Token {
	sc := parser.NewSourceScanner(src)

	var toks []parser.Token

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		toks = append(toks, tok)
	}

	return toks
}

func tokenColRange(lines parser.LineTable, tok parser.Token) (line, col, endCol int) {
	line = int(tok.Line)

	lineStart, ok := lines.Start(line)
	if !ok {
		return line, 0, len(tok.Value)
	}

	col = max(tok.Offset-lineStart, 0)
	endCol = col + len(tok.Value)

	return line, col, endCol
}

func settingKeyRange(lines parser.LineTable, tok parser.Token) (line, col, endCol int) {
	line, col, endCol = tokenColRange(lines, tok)
	if tok.Kind == parser.TokString && endCol-col >= 2 {
		col++
		endCol--
	}

	return line, col, endCol
}

type coldBoxScanCtx struct {
	idx    *frameworkSettingsIndex
	file   string
	src    string
	lines  parser.LineTable
	toks   []parser.Token
	module string // non-empty for ModuleConfig.cfc
}

func scanColdBoxConfigFile(idx *frameworkSettingsIndex, file, src, module string) {
	toks := tokenizeSettingsSource(src)
	ctx := &coldBoxScanCtx{
		idx:    idx,
		file:   file,
		src:    src,
		lines:  parser.NewLineTable(src),
		toks:   toks,
		module: module,
	}

	if module != "" {
		modDecl := frameworkModuleDecl{
			Name:       module,
			File:       file,
			FromConfig: true,
		}
		if len(toks) > 0 {
			modDecl.Line, modDecl.Col, modDecl.EndCol = tokenColRange(ctx.lines, toks[0])
		}

		ctx.scanModuleMetadata(&modDecl)
		idx.addModule(&modDecl)
	}

	ctx.walkFunctionsAndTopLevel()
}

func (c *coldBoxScanCtx) scanModuleMetadata(mod *frameworkModuleDecl) {
	n := len(c.toks)

	for i := range n {
		if i+3 < n &&
			c.toks[i].Kind == parser.TokIdent && strings.EqualFold(c.toks[i].Value, "this") &&
			c.toks[i+1].Kind == parser.TokDot &&
			c.toks[i+2].Kind == parser.TokIdent && strings.EqualFold(c.toks[i+2].Value, "title") &&
			c.toks[i+3].Kind == parser.TokEquals && i+4 < n {
			if val, ok := unquoteToken(c.toks[i+4]); ok && c.toks[i+4].Kind == parser.TokString {
				mod.Title = val
			}
		}

		if c.toks[i].Kind == parser.TokIdent && strings.EqualFold(c.toks[i].Value, "function") &&
			i+1 < n && c.toks[i+1].Kind == parser.TokIdent && strings.EqualFold(c.toks[i+1].Value, "configure") {
			mod.Line, mod.Col, mod.EndCol = tokenColRange(c.lines, c.toks[i+1])
		}
	}
}

func (c *coldBoxScanCtx) walkFunctionsAndTopLevel() {
	n := len(c.toks)
	braceDepth := 0
	funcDepth := -1
	envName := ""

	for i := 0; i < n; {
		tok := c.toks[i]

		if tok.Kind == parser.TokLBrace {
			braceDepth++
			i++

			continue
		}

		if tok.Kind == parser.TokRBrace {
			braceDepth--
			if braceDepth < funcDepth {
				funcDepth = -1
				envName = ""
			}

			i++

			continue
		}

		// Track enclosing function name to classify environment overrides in ColdBox.cfc.
		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "function") && i+1 < n && c.toks[i+1].Kind == parser.TokIdent {
			fnName := c.toks[i+1].Value
			if next, ok := skipBalancedAfter(c.toks, i+2, parser.TokLParen, parser.TokRParen); ok {
				if next < n && c.toks[next].Kind == parser.TokLBrace {
					braceDepth++
					funcDepth = braceDepth
					envName = coldBoxFuncEnv(fnName, c.module != "")
					i = next + 1

					continue
				}
			}
		}

		// Handle structAppend(settings|coldbox|moduleSettings.mod, { ... })
		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "structAppend") &&
			i+1 < n && c.toks[i+1].Kind == parser.TokLParen {
			if next := c.tryScanStructAppend(i, envName); next > i {
				i = next

				continue
			}
		}

		// Handle assignments to [variables.]settings / [variables.]coldbox / [variables.]moduleSettings
		if tok.Kind == parser.TokIdent && (i == 0 || c.toks[i-1].Kind != parser.TokDot) {
			if next := c.tryScanSettingAssignment(i, envName); next > i {
				i = next

				continue
			}
		}

		i++
	}
}

func coldBoxFuncEnv(fnName string, isModule bool) string {
	if isModule {
		return ""
	}

	switch strings.ToLower(fnName) {
	case "configure", "init", "onload", "onunload", "preprocess", "postprocess", "afterconfigurationload":
		return ""
	default:
		return fnName
	}
}

func (c *coldBoxScanCtx) tryScanStructAppend(start int, env string) int {
	// Expect: structAppend ( target , { ... } )
	target, afterTarget, ok := c.parseSettingsTarget(start + 2)
	if !ok || afterTarget >= len(c.toks) || c.toks[afterTarget].Kind != parser.TokComma {
		return start
	}

	valIdx := afterTarget + 1
	if valIdx >= len(c.toks) || c.toks[valIdx].Kind != parser.TokLBrace {
		return start
	}

	endBrace := c.scanStructLiteral(valIdx, &target, env, 0)
	if endBrace < 0 {
		return start
	}

	return endBrace + 1
}

type settingsTarget struct {
	root   string // "settings", "coldbox", "modulesettings"
	prefix []string
	keyTok parser.Token
	hasKey bool
}

func (c *coldBoxScanCtx) parseSettingsTarget(start int) (settingsTarget, int, bool) {
	n := len(c.toks)
	i := start

	if i >= n || c.toks[i].Kind != parser.TokIdent {
		return settingsTarget{}, start, false
	}

	if strings.EqualFold(c.toks[i].Value, "variables") {
		if i+2 >= n || c.toks[i+1].Kind != parser.TokDot || c.toks[i+2].Kind != parser.TokIdent {
			return settingsTarget{}, start, false
		}

		i += 2
	}

	root := strings.ToLower(c.toks[i].Value)
	switch root {
	case "settings":
	case "coldbox", "modulesettings":
		if c.module != "" {
			return settingsTarget{}, start, false
		}
	default:
		return settingsTarget{}, start, false
	}

	i++

	t := settingsTarget{root: root}

	for i < n {
		if c.toks[i].Kind == parser.TokDot && i+1 < n && c.toks[i+1].Kind == parser.TokIdent {
			t.prefix = append(t.prefix, c.toks[i+1].Value)
			t.keyTok = c.toks[i+1]
			t.hasKey = true
			i += 2

			continue
		}

		if c.toks[i].Kind == parser.TokLBracket && i+2 < n && c.toks[i+2].Kind == parser.TokRBracket {
			if key, ok := unquoteToken(c.toks[i+1]); ok && c.toks[i+1].Kind == parser.TokString && key != "" {
				t.prefix = append(t.prefix, key)
				t.keyTok = c.toks[i+1]
				t.hasKey = true
				i += 3

				continue
			}
		}

		break
	}

	return t, i, true
}

func (c *coldBoxScanCtx) tryScanSettingAssignment(start int, env string) int {
	target, next, ok := c.parseSettingsTarget(start)

	// `settings.append( { … } )`
	if last := len(target.prefix) - 1; ok && last >= 0 && strings.EqualFold(target.prefix[last], "append") &&
		next+1 < len(c.toks) && c.toks[next].Kind == parser.TokLParen && c.toks[next+1].Kind == parser.TokLBrace {
		target.prefix = target.prefix[:last]

		if end := c.scanStructLiteral(next+1, &target, env, 0); end > next {
			return end + 1
		}

		return start
	}

	if !ok || next >= len(c.toks) || c.toks[next].Kind != parser.TokEquals {
		return start
	}

	valStart := next + 1
	if valStart >= len(c.toks) {
		return start
	}

	// Whole-struct assignment: settings = { ... }, coldbox = { ... }, moduleSettings = { ... }
	if c.toks[valStart].Kind == parser.TokLBrace {
		// If assigning a nested key to a struct literal (e.g. settings.db = { host: "x" }),
		// record the parent key itself before walking its fields.
		if target.hasKey {
			c.recordTargetValue(&target, target.keyTok, "{ ... }", true, "", env)
		}

		endBrace := c.scanStructLiteral(valStart, &target, env, 0)
		if endBrace < 0 {
			return start
		}

		return endBrace + 1
	}

	// Scalar / expression assignment to a specific key: settings.foo = "bar"
	if !target.hasKey {
		return start
	}

	preview, isLit, comp, valEnd := c.readExprSummary(valStart, true)
	c.recordTargetValue(&target, target.keyTok, preview, isLit, comp, env)

	return valEnd
}

func (c *coldBoxScanCtx) scanStructLiteral(openBrace int, target *settingsTarget, env string, depth int) int {
	n := len(c.toks)
	if depth > maxSettingNestDepth || openBrace >= n || c.toks[openBrace].Kind != parser.TokLBrace {
		return -1
	}

	i := openBrace + 1

	for i < n {
		if c.toks[i].Kind == parser.TokRBrace {
			return i
		}

		if c.toks[i].Kind == parser.TokComma {
			i++

			continue
		}

		keyTok := c.toks[i]

		key, ok := unquoteToken(keyTok)
		if !ok || i+1 >= n || (c.toks[i+1].Kind != parser.TokColon && c.toks[i+1].Kind != parser.TokEquals) {
			// Unexpected construct; jump to closing brace of this struct.
			return findMatchingBrace(c.toks, openBrace)
		}

		valStart := i + 2
		if valStart >= n {
			return n - 1
		}

		childTarget := *target
		childTarget.prefix = append(slices.Clone(target.prefix), key)
		childTarget.keyTok = keyTok
		childTarget.hasKey = true

		if c.toks[valStart].Kind == parser.TokLBrace {
			// For moduleSettings = { cbauth: { ... } }, register the module itself
			// rather than recording "cbauth" as a setting key.
			if childTarget.root != "modulesettings" || len(childTarget.prefix) != 1 {
				c.recordTargetValue(&childTarget, keyTok, "{ ... }", true, "", env)
			} else {
				line, col, endCol := settingKeyRange(c.lines, keyTok)
				c.idx.addModule(&frameworkModuleDecl{
					Name:   key,
					File:   c.file,
					Line:   line,
					Col:    col,
					EndCol: endCol,
				})
			}

			endBrace := c.scanStructLiteral(valStart, &childTarget, env, depth+1)
			if endBrace < 0 {
				return findMatchingBrace(c.toks, openBrace)
			}

			i = endBrace + 1

			continue
		}

		preview, isLit, comp, valEnd := c.readExprSummary(valStart, false)
		c.recordTargetValue(&childTarget, keyTok, preview, isLit, comp, env)

		i = valEnd
	}

	return n - 1
}

func (c *coldBoxScanCtx) recordTargetValue(target *settingsTarget, keyTok parser.Token, preview string, isLit bool, comp, env string) {
	line, col, endCol := settingKeyRange(c.lines, keyTok)

	switch target.root {
	case "modulesettings":
		if len(target.prefix) < 2 {
			return
		}

		mod := target.prefix[0]
		key := strings.Join(target.prefix[1:], ".")
		c.idx.addModuleSetting(&frameworkSettingDecl{
			Key:       key,
			Module:    mod,
			Kind:      settingKindColdBoxModule,
			Value:     preview,
			IsLiteral: isLit,
			Component: comp,
			Env:       env,
			File:      c.file,
			Line:      line,
			Col:       col,
			EndCol:    endCol,
		})
	case "coldbox":
		if len(target.prefix) == 0 {
			return
		}

		c.idx.addAppSetting(&frameworkSettingDecl{
			Key:       strings.Join(target.prefix, "."),
			Kind:      settingKindColdBoxConfig,
			Value:     preview,
			IsLiteral: isLit,
			Component: comp,
			Env:       env,
			File:      c.file,
			Line:      line,
			Col:       col,
			EndCol:    endCol,
		})
	case "settings":
		if len(target.prefix) == 0 {
			return
		}

		key := strings.Join(target.prefix, ".")
		if c.module != "" {
			c.idx.addModuleSetting(&frameworkSettingDecl{
				Key:       key,
				Module:    c.module,
				Kind:      settingKindColdBoxModule,
				Value:     preview,
				IsLiteral: isLit,
				Component: comp,
				Env:       env,
				File:      c.file,
				Line:      line,
				Col:       col,
				EndCol:    endCol,
			})
		} else {
			c.idx.addAppSetting(&frameworkSettingDecl{
				Key:       key,
				Kind:      settingKindColdBoxApp,
				Value:     preview,
				IsLiteral: isLit,
				Component: comp,
				Env:       env,
				File:      c.file,
				Line:      line,
				Col:       col,
				EndCol:    endCol,
			})
		}
	}
}

func (c *coldBoxScanCtx) readExprSummary(start int, stopAtStatement bool) (preview string, isLit bool, comp string, endIdx int) {
	return readSettingExprSummary(c.src, c.toks, start, stopAtStatement)
}

func readSettingExprSummary(src string, toks []parser.Token, start int, stopAtStatement bool) (preview string, isLit bool, comp string, endIdx int) {
	n := len(toks)
	if start >= n {
		return "", false, "", start
	}

	paren, bracket, brace := 0, 0, 0
	i := start

	for i < n {
		k := toks[i].Kind

		if paren == 0 && bracket == 0 && brace == 0 {
			if k == parser.TokSemicolon {
				break
			}

			if !stopAtStatement && (k == parser.TokComma || k == parser.TokRBrace || k == parser.TokRParen) {
				break
			}

			if stopAtStatement && k == parser.TokRBrace {
				break
			}

			if stopAtStatement && i > start && toks[i].Line > toks[i-1].Line && isStatementBoundary(toks, i) {
				break
			}
		}

		switch k {
		case parser.TokLParen:
			paren++
		case parser.TokRParen:
			if paren == 0 {
				goto done
			}

			paren--
		case parser.TokLBracket:
			bracket++
		case parser.TokRBracket:
			if bracket == 0 {
				goto done
			}

			bracket--
		case parser.TokLBrace:
			brace++
		case parser.TokRBrace:
			if brace == 0 {
				goto done
			}

			brace--
		default:
		}

		i++
	}

done:
	if i == start {
		return "", false, "", start + 1
	}

	exprToks := toks[start:i]
	rawStart := exprToks[0].Offset
	last := exprToks[len(exprToks)-1]
	rawEnd := min(last.Offset+len(last.Value), len(src))

	raw := ""
	if rawStart >= 0 && rawStart <= rawEnd {
		raw = compactExprPreview(src[rawStart:rawEnd])
	}

	isLit, comp = classifySettingExpr(exprToks)

	return raw, isLit, comp, i
}

func isStatementBoundary(toks []parser.Token, i int) bool {
	prev := toks[i-1].Kind
	switch prev {
	case parser.TokPlus, parser.TokMinus, parser.TokStar, parser.TokSlash,
		parser.TokAmpersand, parser.TokPipe, parser.TokComma, parser.TokDot,
		parser.TokQuestion, parser.TokColon, parser.TokEquals:
		return false
	default:
	}

	cur := toks[i].Kind
	if cur == parser.TokDot || cur == parser.TokAmpersand || cur == parser.TokPlus || cur == parser.TokQuestion || cur == parser.TokColon {
		return false
	}

	return true
}

func compactExprPreview(s string) string {
	var b strings.Builder

	inSpace := false

	for i := range len(s) {
		ch := s[i]
		if ch == '\r' || ch == '\n' || ch == '\t' || ch == ' ' {
			if !inSpace && b.Len() > 0 {
				b.WriteByte(' ')

				inSpace = true
			}

			continue
		}

		inSpace = false

		b.WriteByte(ch)

		if b.Len() >= maxSettingPreviewLen {
			return strings.TrimSpace(b.String()) + "..."
		}
	}

	return strings.TrimSpace(b.String())
}

func classifySettingExpr(toks []parser.Token) (isLit bool, comp string) {
	if len(toks) == 0 {
		return false, ""
	}

	if len(toks) == 1 {
		switch toks[0].Kind {
		case parser.TokString:
			return true, ""
		case parser.TokNumber:
			return true, ""
		case parser.TokIdent:
			low := strings.ToLower(toks[0].Value)
			if low == "true" || low == "false" || low == "null" {
				return true, ""
			}
		default:
		}

		return false, ""
	}

	if len(toks) == 2 && (toks[0].Kind == parser.TokMinus || toks[0].Kind == parser.TokPlus) && toks[1].Kind == parser.TokNumber {
		return true, ""
	}

	if toks[0].Kind == parser.TokLBracket || toks[0].Kind == parser.TokLBrace {
		return true, ""
	}

	// `new models.Foo()` or `new "models.Foo"()`
	if toks[0].Kind == parser.TokIdent && strings.EqualFold(toks[0].Value, "new") {
		if path := extractNewComponentPath(toks[1:]); path != "" {
			return true, path
		}
	}

	return false, ""
}

func extractNewComponentPath(toks []parser.Token) string {
	if len(toks) == 0 {
		return ""
	}

	if toks[0].Kind == parser.TokString {
		if s, ok := unquoteToken(toks[0]); ok {
			return s
		}

		return ""
	}

	var parts []string

	for i := 0; i < len(toks); i++ {
		if toks[i].Kind == parser.TokIdent {
			parts = append(parts, toks[i].Value)
			if i+1 < len(toks) && toks[i+1].Kind == parser.TokDot {
				i++

				continue
			}

			break
		}

		break
	}

	return strings.Join(parts, ".")
}

func skipBalancedAfter(toks []parser.Token, idx int, openKind, closeKind parser.TokenKind) (int, bool) {
	if idx >= len(toks) || toks[idx].Kind != openKind {
		return idx, false
	}

	depth := 0

	for i := idx; i < len(toks); i++ {
		switch toks[i].Kind {
		case openKind:
			depth++
		case closeKind:
			depth--
			if depth == 0 {
				return i + 1, true
			}
		default:
		}
	}

	return len(toks), false
}

func findMatchingBrace(toks []parser.Token, openBrace int) int {
	depth := 0

	for i := openBrace; i < len(toks); i++ {
		switch toks[i].Kind {
		case parser.TokLBrace:
			depth++
		case parser.TokRBrace:
			depth--
			if depth == 0 {
				return i
			}
		default:
		}
	}

	return len(toks) - 1
}

// ---------------------------------------------------------------------------
// Wheels config/settings.cfm scanner
// ---------------------------------------------------------------------------

func scanWheelsSettingsFile(idx *frameworkSettingsIndex, file, src, env string) {
	toks := tokenizeSettingsSource(src)
	lines := parser.NewLineTable(src)
	n := len(toks)

	for i := 0; i < n; i++ {
		if toks[i].Kind != parser.TokIdent || !strings.EqualFold(toks[i].Value, "set") {
			continue
		}

		if i > 0 && toks[i-1].Kind == parser.TokDot {
			continue
		}

		if i+1 >= n || toks[i+1].Kind != parser.TokLParen {
			continue
		}

		i = scanWheelsSetCall(idx, file, src, lines, toks, i+2, env)
	}
}

func scanWheelsSetCall(idx *frameworkSettingsIndex, file, src string, lines parser.LineTable, toks []parser.Token, start int, env string) int {
	n := len(toks)
	i := start

	// `set( functionName = "linkTo", encode = true )` sets a function's
	// defaults, which get( "encode" ) does not give.
	if i+1 < n && toks[i].Kind == parser.TokIdent && strings.EqualFold(toks[i].Value, "functionName") && toks[i+1].Kind == parser.TokEquals {
		return i
	}

	for i < n {
		if toks[i].Kind == parser.TokRParen {
			return i
		}

		if toks[i].Kind == parser.TokComma {
			i++

			continue
		}

		if toks[i].Kind == parser.TokIdent && i+1 < n && toks[i+1].Kind == parser.TokEquals {
			keyTok := toks[i]
			preview, isLit, comp, valEnd := readSettingExprSummary(src, toks, i+2, false)
			line, col, endCol := tokenColRange(lines, keyTok)

			idx.addWheelsSetting(&frameworkSettingDecl{
				Key:       keyTok.Value,
				Kind:      settingKindWheels,
				Value:     preview,
				IsLiteral: isLit,
				Component: comp,
				Env:       env,
				File:      file,
				Line:      line,
				Col:       col,
				EndCol:    endCol,
			})

			i = valEnd

			continue
		}

		// Skip unexpected positional arg up to next comma or closing paren.
		_, _, _, valEnd := readSettingExprSummary(src, toks, i, false)
		if valEnd <= i {
			return i
		}

		i = valEnd
	}

	return n - 1
}

// unquoteToken is the name or string a token spells: an identifier as written,
// a string without its quotes and with a doubled quote read as one.
func unquoteToken(tok parser.Token) (string, bool) {
	if tok.Kind == parser.TokIdent {
		return tok.Value, true
	}

	if tok.Kind == parser.TokString && len(tok.Value) >= 2 {
		q := tok.Value[0]
		if q == '"' || q == '\'' {
			inner := tok.Value[1 : len(tok.Value)-1]
			if q == '"' {
				inner = strings.ReplaceAll(inner, `""`, `"`)
			} else {
				inner = strings.ReplaceAll(inner, `''`, `'`)
			}

			return inner, true
		}
	}

	return "", false
}
