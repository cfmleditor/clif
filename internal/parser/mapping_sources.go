package parser

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/lex"
)

// MappingSources reads statically knowable application mappings in execution
// order, including literal includes and parent constructors. It never runs CFML.
func MappingSources(file string, initial map[string]string, read func(string) ([]byte, error)) map[string]string {
	return MappingSourcesWithParent(file, initial, read, nil)
}

// MappingSourcesWithParent accepts a bootstrap path lookup that must not depend
// on the mappings being computed. A nil lookup retains declaring-relative parents.
func MappingSourcesWithParent(file string, initial map[string]string, read func(string) ([]byte, error), parent func(string, string) string) map[string]string {
	return ApplicationSources(file, initial, read, parent).Mappings
}

// AppSources is what an Application file's constructor states that a lookup
// needs: its mappings, and the directories this.customTagPaths names, each
// absolute. Both come from one walk of the file (ApplicationSources).
type AppSources struct {
	Mappings       map[string]string
	CustomTagPaths []string
}

// ApplicationSources reads an Application file's mappings and custom tag paths
// in execution order, through literal includes and the parent Application.cfc,
// as MappingSourcesWithParent describes, in one walk: a caller that wants both
// does not read the file twice.
func ApplicationSources(file string, initial map[string]string, read func(string) ([]byte, error), parent func(string, string) string) AppSources {
	return ApplicationSourcesWith(file, initial, read, parent, nil)
}

// ApplicationSourcesWith is ApplicationSources keeping what it reads from each
// file's text in facts, which may be nil. Every application directory walks its
// own Application file and, through it, the parents and includes it shares
// with the others: a MasaCMS scan read the same few files' functions 86 times
// over 95 walks.
func ApplicationSourcesWith(file string, initial map[string]string, read func(string) ([]byte, error), parent func(string, string) string, facts *MappingFacts) AppSources {
	s := &mappingSourceState{mappings: map[string]string{}, defaults: initial, env: map[string]string{}, seen: map[string]bool{}, read: read, base: file, parent: parent, facts: facts}
	s.file(file, 0)

	if source := s.requestMethod; source != nil {
		if body, proven := requestMappingBody(source.content); proven {
			s.content(body, source.file, 0)
		}
	}

	return AppSources{Mappings: s.mappings, CustomTagPaths: s.customTags}
}

type mappingSourceState struct {
	mappings, defaults, env map[string]string
	seen                    map[string]bool
	read                    func(string) ([]byte, error)
	base                    string
	parent                  func(string, string) string
	requestMethod           *mappingRequestSource
	// customTags is this.customTagPaths, each directory absolute; see
	// ApplicationSources.
	customTags []string
	facts      *MappingFacts
}

// MappingFacts keeps what the mapping walk reads from a text alone: where its
// functions are and its literal includes. It is keyed by the text itself and
// its file's extension, so a changed file is a new entry, and a file and the onRequest body cut from it
// do not displace each other. The zero value is ready to use.
type MappingFacts struct{ m sync.Map }

type mappingFact struct {
	content   string
	spansOnce sync.Once
	spans     []FunctionSpan
	incOnce   sync.Once
	includes  []IncludeSite
}

// Clear forgets every text.
func (f *MappingFacts) Clear() { f.m.Clear() }

// mappingFactKey is a text and its file's extension, which decides whether a
// tag-free page is read as script.
type mappingFactKey struct{ ext, content string }

// fact is content's entry. Walks that meet a text together share one entry,
// and its onces read it for all of them.
func (f *MappingFacts) fact(file, content string) *mappingFact {
	key := mappingFactKey{ext: strings.ToLower(filepath.Ext(file)), content: content}

	if held, ok := f.m.Load(key); ok {
		fact, _ := held.(*mappingFact)

		return fact
	}

	held, _ := f.m.LoadOrStore(key, &mappingFact{content: content})
	fact, _ := held.(*mappingFact)

	return fact
}

// functionSpans is FunctionSpansOf the file's text, read once.
func (m *mappingFact) functionSpans(file string) []FunctionSpan {
	m.spansOnce.Do(func() { m.spans = FunctionSpansOf(file, m.content) })

	return m.spans
}

// literalIncludes is literalIncludeSites of the file's text, read once.
func (m *mappingFact) literalIncludes() []IncludeSite {
	m.incOnce.Do(func() { m.includes = literalIncludeSites(m.content) })

	return m.includes
}

type mappingRequestSource struct{ file, content string }

func mappingParentName(content string) string {
	sc := NewSourceScanner(content)
	for {
		t := sc.NextSkipComments()
		if t.Kind == TokEOF {
			return ""
		}

		if t.Kind != TokIdent || !identEq(t.Value, "component") && !identEq(t.Value, "cfcomponent") {
			continue
		}

		for {
			t = sc.NextSkipComments()
			if t.Kind == TokEOF || t.Kind == TokGT || t.Kind == TokLBrace {
				return ""
			}

			if t.Kind == TokIdent && identEq(t.Value, "extends") && sc.NextSkipComments().Kind == TokEquals {
				t = sc.NextSkipComments()
				if t.Kind == TokString {
					value, ok := stringLiteral(t.Value)
					if ok && !strings.Contains(value, "#") {
						return value
					}
				}

				if t.Kind == TokIdent {
					return dottedRest(sc, t.Value)
				}
			}
		}
	}
}

func (s *mappingSourceState) file(file string, depth int) {
	file = filepath.Clean(file)
	if depth >= 16 || len(s.seen) >= 64 || s.seen[file] {
		return
	}

	s.seen[file] = true

	data, err := s.read(file)
	if err != nil {
		return
	}

	content := string(data)
	if strings.EqualFold(filepath.Ext(file), ".cfc") {
		if parent := mappingParentName(content); parent != "" {
			path := relativeMappingParent(parent, file)

			if s.parent != nil {
				path = s.parent(parent, filepath.Dir(file))
			}

			if path != "" {
				s.file(path, depth+1)
			}
		}
	}

	s.content(content, file, depth)

	if strings.EqualFold(filepath.Ext(file), ".cfc") {
		if method, ok := ApplicationMethod(content, "onrequest"); ok {
			s.requestMethod = &mappingRequestSource{file, method}
		}
	}
}

func relativeMappingParent(parent, file string) string {
	relative := strings.ReplaceAll(parent, "\\", "/")
	if strings.HasPrefix(relative, "./") || strings.HasPrefix(relative, "../") {
		if !strings.HasSuffix(strings.ToLower(relative), ".cfc") {
			relative += ".cfc"
		}

		return filepath.Join(filepath.Dir(file), filepath.FromSlash(relative))
	}

	return filepath.Join(filepath.Dir(file), strings.ReplaceAll(parent, ".", string(filepath.Separator))+".cfc")
}

func (s *mappingSourceState) content(content, file string, depth int) {
	s.env["@template"] = file
	s.env["@baseTemplate"] = s.base
	sc := NewSourceScanner(content)
	previous := TokEOF

	var fact *mappingFact
	if s.facts != nil {
		fact = s.facts.fact(file, content)
	}

	var includes []IncludeSite

	switch {
	case s.read == nil:
	case fact != nil:
		includes = fact.literalIncludes()
	default:
		includes = literalIncludeSites(content)
	}

	// functions is where content declares its methods, as the parse reads
	// them: strings by the parse's rule, comments skipped, a body-less
	// declaration ending at its `;` or `/>`, and a word "function" in a
	// page's prose or a closure passed as an argument no declaration.
	var functions []FunctionSpan
	if fact != nil {
		functions = fact.functionSpans(file)
	} else {
		functions = FunctionSpansOf(file, content)
	}

	// skipTo drops the includes the walk stepped over without running: those
	// in a method's body, which a declaration does not execute.
	skipTo := func(offset int) {
		for len(includes) > 0 && includes[0].Offset < offset {
			includes = includes[1:]
		}
	}

	for {
		t := sc.NextSkipComments()
		before := previous

		previous = t.Kind
		if t.Kind == TokEOF {
			return
		}

		// An include runs where it stands, between the assignments before and
		// after it, so each is followed once the walk reaches it.
		for len(includes) > 0 && includes[0].Offset <= t.Offset {
			s.file(s.includePath(includes[0].Path, file), depth+1)
			s.env["@template"] = file
			includes = includes[1:]
		}

		// Declaring a method does not execute its mapping assignments or
		// includes. Constructor extraction deliberately excludes even
		// lifecycle methods. A method is one the parse finds, from its first
		// modifier or <cffunction> to its closing brace or </cffunction>.
		for len(functions) > 0 && functions[0].End <= t.Offset {
			functions = functions[1:]
		}

		if len(functions) > 0 && functions[0].Start <= t.Offset {
			end := functions[0].End
			for next := sc.PeekSkipComments(); next.Kind != TokEOF && next.Offset < end; next = sc.PeekSkipComments() {
				sc.NextSkipComments()
			}

			skipTo(end)

			continue
		}

		if t.Kind != TokIdent || before == TokDot {
			continue
		}

		if identEq(t.Value, "component") || identEq(t.Value, "cfcomponent") {
			for {
				header := sc.NextSkipComments()
				if header.Kind == TokLBrace || header.Kind == TokGT || header.Kind == TokEOF {
					break
				}
			}

			continue
		}

		cursor := *sc
		cursor.Restore(ScannerState{pos: t.Offset, line: int(t.Line)})

		dir := filepath.Dir(file)

		if text, ok := mappingCallText(&cursor); ok {
			s.call(text, dir)

			continue
		}

		target, key, expression, ok := s.assigned(&cursor)
		if !ok {
			continue
		}

		*sc = cursor

		s.assignment(target, key, expression, dir)
	}
}

// assigned is the assignment the scanner is at: what target takes, and the
// value `root &= "lib/"` leaves in it, written out.
func (s *mappingSourceState) assigned(sc *Scanner) (target, key, expression string, ok bool) {
	target, key, ok = s.target(sc)
	if !ok {
		return "", "", "", false
	}

	operator := sc.NextSkipComments().Kind

	joined := operator == TokAmpersand && sc.PeekSkipComments().Kind == TokEquals
	if joined {
		operator = sc.NextSkipComments().Kind
	}

	if operator != TokEquals || sc.PeekSkipComments().Kind == TokEquals {
		return "", "", "", false
	}

	expression = mappingSourceExpression(sc)

	switch {
	case !joined:
	case key == "":
		expression = target + " & " + expression
	default:
		expression = target + `["` + key + `"] & ` + expression
	}

	return target, key, expression, true
}

// literalIncludeSites is the includes of content that name one template
// literally, in source order. They are the document walk's (IncludeSites), so
// an include in a comment, a string or a page's prose is none. A computed
// path, which IncludeSites reads as a glob or keeps as `#attributes.x#`, names
// no one file the walk could read.
func literalIncludeSites(content string) []IncludeSite {
	sites := IncludeSites(content)

	out := sites[:0]
	for _, site := range sites {
		if !strings.ContainsAny(site.Path, "#*") {
			out = append(out, site)
		}
	}

	slices.SortStableFunc(out, func(a, b IncludeSite) int { return a.Offset - b.Offset })

	return out
}

// target is the variable the scanner is at, and the key of its last bracket:
// this.mappings and "/x" for `this.mappings["/x"]`. A bracket naming a member
// of this or variables is that member: `this["mappings"]["/x"]`.
func (s *mappingSourceState) target(sc *Scanner) (target, key string, ok bool) {
	t := sc.NextSkipComments()
	if t.Kind != TokIdent {
		return "", "", false
	}

	if identEq(t.Value, "var") {
		t = sc.NextSkipComments()
		if t.Kind != TokIdent {
			return "", "", false
		}
	}

	var path chainBuilder
	path.reset(t.Value)

	for sc.PeekSkipComments().Kind == TokDot {
		sc.NextSkipComments()

		t = sc.NextSkipComments()
		if t.Kind != TokIdent {
			return "", "", false
		}

		path.writeDot()
		path.writeString(t.Value)
	}

	target = path.String()

	if sc.PeekSkipComments().Kind != TokLBracket {
		return target, "", true
	}

	if key, ok = s.key(sc); !ok {
		return "", "", false
	}

	if (strings.EqualFold(target, "this") || strings.EqualFold(target, "variables")) && isDottedName(key) {
		target += "." + key
		key = ""

		if sc.PeekSkipComments().Kind == TokLBracket {
			if key, ok = s.key(sc); !ok {
				return "", "", false
			}
		}
	}

	return target, key, true
}

// key is the value of the bracket the scanner is at, when the file states it:
// `["/x"]`, `["/#name#"]`, `["/" & name]`.
func (s *mappingSourceState) key(sc *Scanner) (string, bool) {
	sc.NextSkipComments()

	start, depth := sc.PeekSkipComments().Offset, 0

	for {
		t := sc.NextSkipComments()

		switch t.Kind {
		case TokEOF, TokSemicolon:
			return "", false
		case TokLBracket, TokLParen, TokLBrace:
			depth++
		case TokRParen, TokRBrace:
			depth--
		case TokRBracket:
			if depth == 0 {
				return evalPathExpr(strings.TrimSpace(sc.src[start:t.Offset]), s.env, "")
			}

			depth--
		default:
		}
	}
}

// mappingCalls are the functions that change a struct or an array they are
// given, and so this.mappings or this.customTagPaths.
var mappingCalls = []string{"structAppend", "structInsert", "structDelete", "arrayAppend"}

// mappingMembers are the member functions that do the same, after `this`.
var mappingMembers = []string{".mappings.append", ".mappings.insert", ".mappings.delete", ".customtagpaths.append"}

// mappingCallText is the statement the scanner is at, when it is a call that
// may change this.mappings or this.customTagPaths: one of mappingCalls, or
// `this.mappings.append( … )`.
func mappingCallText(at *Scanner) (string, bool) {
	sc, start := *at, *at
	name := sc.NextSkipComments()

	switch {
	case identEq(name.Value, "this"):
		member := strings.ToLower(dottedRest(&sc, ""))
		if !slices.Contains(mappingMembers, member) {
			return "", false
		}
	case !lex.ContainsFold(mappingCalls, name.Value):
		return "", false
	}

	if sc.PeekSkipComments().Kind != TokLParen {
		return "", false
	}

	return mappingSourceExpression(&start), true
}

// call applies a statement mappingCallText read.
func (s *mappingSourceState) call(text, dir string) {
	var (
		parts []string
		name  string
	)

	for _, fn := range mappingCalls {
		if args, ok := callArg(text, fn); ok {
			name, parts = strings.ToLower(fn), splitTopLevel(args)
		}
	}

	if name == "" {
		target, rest, _ := strings.Cut(text, "(")
		at := strings.LastIndexByte(target, '.')

		args, ok := callArg(text[at+1:], strings.TrimSpace(target[at+1:]))
		if !ok || rest == "" {
			return
		}

		target = strings.TrimSpace(target[:at])

		name = "struct" + strings.ToLower(strings.TrimSpace(text[at+1:at+1+len("append")]))
		if strings.EqualFold(target, "this.customTagPaths") {
			name = "arrayappend"
		}

		parts = append([]string{target}, splitTopLevel(args)...)
	}

	if len(parts) < 2 {
		return
	}

	target := strings.ReplaceAll(strings.ToLower(parts[0]), " ", "")

	switch {
	case target == "this.customtagpaths" && name == "arrayappend":
		if v, ok := s.directory(parts[1], dir); ok && strings.TrimSpace(v) != "" {
			s.customTags = append(s.customTags, cleanMappingPath(strings.TrimSpace(v), dir))
			s.env[customTagPathsVar] = strings.Trim(s.env[customTagPathsVar]+","+strings.TrimSpace(v), ",")
		}
	case target != "this.mappings":
	case name == "structappend":
		entries, _ := mappingLiteral(parts[1])
		keep := len(parts) > 2 && lex.ContainsFold([]string{"false", "no", "0"}, strings.Trim(parts[2], `"'`))

		for key, expr := range entries {
			if _, held := s.mappings[strings.ToLower(strings.Trim(key, "/"))]; !held || !keep {
				s.mapping(key, expr, dir)
			}
		}
	case name == "structinsert" && len(parts) > 2:
		if key, ok := evalPathExpr(parts[1], s.env, dir); ok {
			s.mapping(key, parts[2], dir)
		}
	case name == "structdelete":
		if key, ok := evalPathExpr(parts[1], s.env, dir); ok {
			key = strings.ToLower(strings.Trim(key, "/"))
			delete(s.mappings, key)
			delete(s.env, "mapping:"+key)
		}
	}
}

// directory is the directory expr names: a path, or Lucee's struct of a
// mapping's settings, `{ physical: expandPath( "lib" ), primary: "physical" }`.
func (s *mappingSourceState) directory(expr, dir string) (string, bool) {
	if !strings.HasPrefix(strings.TrimSpace(expr), "{") {
		return evalPathExpr(expr, s.env, dir)
	}

	settings, ok := mappingLiteral(expr)
	if !ok {
		return "", false
	}

	for name, value := range settings {
		if strings.EqualFold(name, "physical") {
			return evalPathExpr(value, s.env, dir)
		}
	}

	return "", false
}

// mappingSourceExpression is the assigned expression the scanner is at, its
// comments left out.
func mappingSourceExpression(sc *Scanner) string {
	expr := mappingSourceText(sc)
	if strings.Contains(expr, "/*") || strings.Contains(expr, "//") || strings.Contains(expr, "<!---") {
		return withoutComments(expr)
	}

	return expr
}

func mappingSourceText(sc *Scanner) string {
	start := sc.PeekSkipComments().Offset
	depth, lastLine := 0, sc.PeekSkipComments().Line
	previous := TokEOF

	for {
		t := sc.PeekSkipComments()
		if t.Kind == TokEOF || depth == 0 && (t.Kind == TokSemicolon || t.Kind == TokGT || t.Kind == TokRBrace || t.Line > lastLine && previous != TokAmpersand) {
			return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(sc.src[start:t.Offset]), "/"))
		}

		t = sc.NextSkipComments()
		lastLine = t.Line

		previous = t.Kind
		switch t.Kind {
		case TokLBrace, TokLBracket, TokLParen:
			depth++
		case TokRBrace, TokRBracket, TokRParen:
			depth--
		default:
		}
	}
}

func (s *mappingSourceState) assignment(target, key, expr, dir string) {
	if strings.EqualFold(target, "this.customTagPaths") && key == "" || strings.EqualFold(target, "this") && strings.EqualFold(key, "customTagPaths") {
		s.customTagPaths(expr, dir)

		return
	}

	// Lucee also takes a struct, keyed like this.mappings (its LDEV-1276
	// test): each key adds one directory.
	if strings.EqualFold(target, "this.customTagPaths") {
		if v, ok := evalPathExpr(expr, s.env, dir); ok && strings.TrimSpace(v) != "" {
			s.customTags = append(s.customTags, cleanMappingPath(strings.TrimSpace(v), dir))
			s.env[customTagPathsVar] = strings.Trim(s.env[customTagPathsVar]+","+strings.TrimSpace(v), ",")
		}

		return
	}

	if strings.EqualFold(target, "this.mappings") && key == "" {
		entries, _ := mappingLiteral(expr)
		// Evaluate the whole RHS against the old struct, before replacing it.
		// Iteration order cannot make a sibling literal key visible prematurely.
		values := map[string]string{}
		unknownRoot := false

		for k, expression := range entries {
			if value, ok := s.directory(expression, dir); ok && k != "" {
				values[strings.ToLower(strings.Trim(k, "/"))] = value
			} else if k == "/" {
				unknownRoot = true
			}
		}

		for name := range s.env {
			if strings.HasPrefix(name, "mapping:") {
				delete(s.env, name)
			}
		}

		s.mappings = map[string]string{}

		for name, value := range values {
			s.mappings[name] = cleanMappingPath(value, dir)
			s.env["mapping:"+name] = value
		}

		if unknownRoot {
			s.mappings[""] = ""
		}

		return
	}

	if strings.EqualFold(target, "this.mappings") {
		s.mapping(key, expr, dir)

		return
	}

	if lex.HasPrefixFold(target, "this.mappings.") {
		s.mapping(target[len("this.mappings."):], expr, dir)

		return
	}

	if key != "" {
		return
	}

	value, ok := evalPathExpr(expr, s.env, dir)
	if ok {
		s.env[envName(target)] = value
	} else {
		delete(s.env, envName(target))
	}
}

func (s *mappingSourceState) mapping(key, expr, dir string) {
	if key == "" {
		return
	}

	key = strings.ToLower(strings.Trim(key, "/"))

	value, ok := s.directory(expr, dir)
	if !ok {
		delete(s.mappings, key)

		if _, fallback := s.defaults[key]; fallback || key == "" {
			s.mappings[key] = ""
		}

		delete(s.env, "mapping:"+strings.ToLower(key))

		return
	}

	s.mappings[key] = cleanMappingPath(value, dir)
	s.env["mapping:"+strings.ToLower(key)] = value
}

// mappingLiteral is a struct literal's entries, each key's value expression.
// Its braces are the script scanner's, so a `}` in a value's string, or in a
// quoted argument inside one's #...#, does not end the literal.
func mappingLiteral(expr string) (map[string]string, bool) {
	if emptyCollection(expr) {
		return map[string]string{}, true
	}

	sc := NewScriptScanner(expr)
	if sc.NextSkipComments().Kind != TokLBrace {
		return nil, false
	}

	out := map[string]string{}

	for sc.PeekSkipComments().Kind != TokRBrace {
		key := sc.NextSkipComments()
		if key.Kind != TokIdent && key.Kind != TokString {
			return nil, false
		}

		separator := sc.NextSkipComments()
		if separator.Kind != TokColon && separator.Kind != TokEquals {
			return nil, false
		}

		// The value runs from its first token to its last: a comment after
		// it is not part of it.
		start := sc.PeekSkipComments().Offset
		end, depth := start, 0

		for {
			t := sc.PeekSkipComments()
			if t.Kind == TokEOF {
				return nil, false
			}

			if depth == 0 && (t.Kind == TokComma || t.Kind == TokRBrace) {
				out[strings.Trim(key.Value, `"'`)] = expr[start:end]

				break
			}

			sc.NextSkipComments()
			end = sc.Pos()

			switch t.Kind {
			case TokLParen, TokLBrace, TokLBracket:
				depth++
			case TokRParen, TokRBrace, TokRBracket:
				depth--
			default:
			}
		}

		if sc.PeekSkipComments().Kind == TokComma {
			sc.NextSkipComments()
		}
	}

	sc.NextSkipComments()

	return out, sc.NextSkipComments().Kind == TokEOF
}

func (s *mappingSourceState) includePath(raw, file string) string {
	if !strings.HasPrefix(raw, "/") {
		return filepath.Join(filepath.Dir(file), filepath.FromSlash(raw))
	}

	for prefix := strings.TrimPrefix(raw, "/"); prefix != ""; {
		root, ok := s.mappings[strings.ToLower(prefix)]
		if !ok {
			root, ok = s.defaults[strings.ToLower(prefix)]
		}

		if ok {
			return filepath.Join(root, strings.TrimPrefix(strings.TrimPrefix(raw, "/"), prefix))
		}

		index := strings.LastIndexByte(prefix, '/')
		if index < 0 {
			break
		}

		prefix = prefix[:index]
	}

	return filepath.Join(filepath.Dir(s.base), filepath.FromSlash(strings.TrimPrefix(raw, "/")))
}

// Path slicing is common in shared application templates. Only literal length
// arithmetic on an already known path is accepted.
func slicedMappingPath(term string, env map[string]string, dir string) (string, bool) {
	for _, fn := range []string{"left", "right"} {
		args, ok := callArg(term, fn)
		if !ok {
			continue
		}

		parts := splitTopLevel(args)
		if len(parts) != 2 {
			return "", false
		}

		value, ok := evalPathExpr(parts[0], env, dir)
		if !ok {
			return "", false
		}

		n, ok := mappingLength(parts[1], env, dir)

		runes := []rune(value)
		if !ok || n < 0 || n > len(runes) {
			return "", false
		}

		if fn == "left" {
			return string(runes[:n]), true
		}

		return string(runes[len(runes)-n:]), true
	}

	return "", false
}

func mappingLength(expr string, env map[string]string, dir string) (int, bool) {
	expr = strings.TrimSpace(expr)
	if n, err := strconv.Atoi(expr); err == nil {
		return n, true
	}

	index := strings.LastIndexAny(expr, "+-")
	delta := 0

	if index >= 0 {
		n, err := strconv.Atoi(strings.TrimSpace(expr[index+1:]))
		if err != nil {
			return 0, false
		}

		delta = n
		if expr[index] == '-' {
			delta = -n
		}

		expr = strings.TrimSpace(expr[:index])
	}

	arg, ok := callArg(expr, "len")
	if !ok {
		return 0, false
	}

	value, ok := evalPathExpr(arg, env, dir)

	return len([]rune(value)) + delta, ok
}

// replacedMappingPath evaluates reReplace and reReplaceNoCase of a path by a
// literal pattern: ColdBox's test Application.cfc finds its root as
// `REReplaceNoCase( this.mappings[ "/tests" ], "tests(\\|/)", "" )`. The
// pattern must compile as Go reads it, the replacement must be a literal
// with no backreference and the scope, when given, "one" or "all"; anything
// else is declined.
func replacedMappingPath(term string, env map[string]string, dir string) (string, bool) {
	for _, fn := range []string{"reReplaceNoCase", "reReplace"} {
		args, ok := callArg(term, fn)
		if !ok {
			continue
		}

		parts := splitTopLevel(args)
		if len(parts) != 3 && len(parts) != 4 {
			return "", false
		}

		value, ok := evalPathExpr(parts[0], env, dir)
		if !ok {
			return "", false
		}

		pattern, ok := stringLiteral(strings.TrimSpace(parts[1]))
		if !ok || pattern == "" {
			return "", false
		}

		replacement, ok := stringLiteral(strings.TrimSpace(parts[2]))
		if !ok || strings.ContainsAny(replacement, "\\$") {
			return "", false
		}

		all := false

		if len(parts) == 4 {
			scope, ok := stringLiteral(strings.TrimSpace(parts[3]))
			if !ok || !strings.EqualFold(scope, "one") && !strings.EqualFold(scope, "all") {
				return "", false
			}

			all = strings.EqualFold(scope, "all")
		}

		if fn == "reReplaceNoCase" {
			pattern = "(?i)" + pattern
		}

		re, err := regexp.Compile(pattern)
		if err != nil {
			return "", false
		}

		if all {
			return re.ReplaceAllLiteralString(value, replacement), true
		}

		loc := re.FindStringIndex(value)
		if loc == nil {
			return value, true
		}

		return value[:loc[0]] + replacement + value[loc[1]:], true
	}

	return "", false
}

// editedMappingPath evaluates the string functions a path is tidied with:
// trim, replace of literals (the `\` of a Windows path by `/`) and
// listDeleteAt, which older code finds the parent directory with.
func editedMappingPath(term string, env map[string]string, dir string) (string, bool) {
	if arg, ok := callArg(term, "trim"); ok {
		value, ok := evalPathExpr(arg, env, dir)

		return strings.TrimSpace(value), ok
	}

	for _, fn := range []string{"replace", "replaceNoCase"} {
		args, ok := callArg(term, fn)
		if !ok {
			continue
		}

		parts := splitTopLevel(args)
		if len(parts) != 3 && len(parts) != 4 {
			return "", false
		}

		value, ok := evalPathExpr(parts[0], env, dir)
		from, isText := stringLiteral(parts[1])
		to, isText2 := stringLiteral(parts[2])

		if !ok || !isText || !isText2 || from == "" {
			return "", false
		}

		all := false

		if len(parts) == 4 {
			scope, ok := stringLiteral(parts[3])
			if all = strings.EqualFold(scope, "all"); !ok || !all && !strings.EqualFold(scope, "one") {
				return "", false
			}
		}

		return replacedText(value, from, to, all, fn == "replaceNoCase"), true
	}

	args, ok := callArg(term, "listDeleteAt")
	if !ok {
		return "", false
	}

	parts := splitTopLevel(args)
	if len(parts) != 3 {
		return "", false
	}

	value, ok := evalPathExpr(parts[0], env, dir)
	delims, isText := stringLiteral(parts[2])
	count, isCount := callArg(parts[1], "listLen")

	// Only the last element, `listLen( path, "/" )`, is a directory's name.
	if !ok || !isText || !isCount || delims == "" {
		return "", false
	}

	if counted := splitTopLevel(count); len(counted) != 2 || !strings.EqualFold(counted[0], parts[0]) || strings.Trim(counted[1], `"'`) != delims {
		return "", false
	}

	value = strings.TrimRight(value, delims)
	at := strings.LastIndexAny(value, delims)

	return value[:at+1], at >= 0
}

func replacedText(value, from, to string, all, anyCase bool) string {
	var b strings.Builder

	for {
		at := strings.Index(value, from)
		if anyCase {
			at = lex.IndexFold(value, from)
		}

		if at < 0 {
			break
		}

		b.WriteString(value[:at] + to)
		value = value[at+len(from):]

		if !all {
			break
		}
	}

	return b.String() + value
}

// customTagPathsVar is where the walk keeps this.customTagPaths' value, as a
// list, so a later `this.customTagPaths & ",x"` or listAppend reads it.
const customTagPathsVar = "this.customtagpaths"

// customTagPaths reads an assignment to this.customTagPaths: a list (ColdFusion
// takes a comma-delimited string), an array literal (Lucee takes either), or
// listAppend( this.customTagPaths, dir ), which is how Mura adds its own. An
// element that is not a path the source states is left out; a whole value that
// is not clears what was known, as a mapping does.
func (s *mappingSourceState) customTagPaths(expr, dir string) {
	var raw []string

	switch {
	case strings.HasPrefix(strings.TrimSpace(expr), "["):
		elems, ok := arrayElements(expr)
		if !ok {
			break
		}

		for _, e := range elems {
			// An array element is one directory: only a list is split.
			if v, ok := s.directory(e, dir); ok && strings.TrimSpace(v) != "" {
				raw = append(raw, strings.TrimSpace(v))
			}
		}
	default:
		if args, ok := callArg(strings.TrimSpace(expr), "listAppend"); ok {
			parts := splitTopLevel(args)
			if len(parts) >= 2 && envName(parts[0]) == customTagPathsVar {
				raw = append(raw, splitPathList(s.env[customTagPathsVar])...)

				if v, ok := evalPathExpr(parts[1], s.env, dir); ok {
					raw = append(raw, splitPathList(v)...)
				}

				break
			}
		}

		if v, ok := evalPathExpr(expr, s.env, dir); ok {
			raw = splitPathList(v)
		}
	}

	s.env[customTagPathsVar] = strings.Join(raw, ",")
	s.customTags = s.customTags[:0]

	for _, p := range raw {
		s.customTags = append(s.customTags, cleanMappingPath(p, dir))
	}
}

// splitPathList is a comma-delimited list of paths, each trimmed, empty ones
// left out.
func splitPathList(v string) []string {
	var out []string

	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}

	return out
}

// arrayElements is the element expressions of an array literal, alone.
func arrayElements(expr string) ([]string, bool) {
	expr = strings.TrimSpace(expr)
	if len(expr) < 2 || expr[0] != '[' || expr[len(expr)-1] != ']' {
		return nil, false
	}

	body := strings.TrimSpace(expr[1 : len(expr)-1])
	if body == "" {
		return nil, true
	}

	return splitTopLevel(body), true
}

// splitTopLevel is expr's comma-separated parts: an argument list's
// arguments or an array literal's elements, each from its first token to its
// last, so a comment before or after one is not part of it. A comma, bracket
// or brace counts where the script scanner reads one, so none in a string, in
// a string's #...# argument or in a comment splits or nests anything. It
// replaces a byte loop that ended a string at a quote inside its #...# and
// split inside a comment, and a path-argument splitter that nested in
// parentheses alone.
func splitTopLevel(expr string) []string {
	sc := NewScriptScanner(expr)
	start, end, depth := -1, 0, 0

	var parts []string

	part := func() string {
		if start < 0 {
			return ""
		}

		return expr[start:end]
	}

	for {
		t := sc.NextSkipComments()
		if t.Kind == TokEOF {
			return append(parts, part())
		}

		if t.Kind == TokComma && depth == 0 {
			parts = append(parts, part())
			start = -1

			continue
		}

		switch t.Kind {
		case TokLParen, TokLBracket, TokLBrace:
			depth++
		case TokRParen, TokRBracket, TokRBrace:
			depth--
		default:
		}

		if start < 0 {
			start = t.Offset
		}

		end = sc.Pos()
	}
}
