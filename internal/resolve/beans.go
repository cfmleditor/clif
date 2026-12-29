package resolve

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// BeanResolvers augments a configured getBean ID resolver with literal startup
// registrations. It never changes component basename lookup (new Content must
// still mean Content.cfc), or overrides an earlier explicit resolver rule.
// Call before publishing the resolver or indexing application files.
func (r *Resolver) BeanResolvers(beanPaths map[string]string) []parser.Resolver {
	// Registration validation can traverse methods before the caller installs
	// the augmented rules. Discard those provisional context views so subsequent
	// calls use the finalized resolver configuration.
	defer func() {
		r.mu.Lock()
		r.contextViews = nil
		r.mu.Unlock()
	}()

	if assumed := r.assumedMuraBeans(beanPaths); len(assumed) > 0 {
		out := make([]parser.Resolver, 0, len(r.Resolvers)+len(assumed))
		for i := range r.Resolvers {
			rule := &r.Resolvers[i]
			out = append(out, parser.Resolver{
				Match: rule.Match, Resolve: rule.Resolve, Prefix: rule.Prefix, Matcher: rule.Matcher,
				NoFollow: rule.NoFollow, Anchored: rule.Anchored,
				DynamicIfMissing: rule.DynamicIfMissing, NameOnly: rule.NameOnly,
			})
		}

		return append(out, assumed...)
	}

	insertion := -1

	for i := range r.Resolvers {
		rule := &r.Resolvers[i]
		if strings.EqualFold(rule.Prefix, "getBean") && rule.Resolve == "$1" {
			insertion = i

			break
		}
	}

	if insertion < 0 || len(r.StartupFiles) == 0 {
		return r.Resolvers
	}

	appDirs := []string{}

	for _, root := range r.WorkspaceFolders {
		if dir := r.FindApplicationRoot(root); dir != "" {
			appDirs = append(appDirs, dir)
		}
	}

	beans := cfpath.BuildBeanMap(cfpath.BeanPathsFor(beanPaths, appDirs), r.fs())
	factories := map[string]map[string][]beanRegistration{}
	seen := map[string]bool{}

	queue := r.configuredStartupFiles()
	for len(queue) > 0 && len(seen) < maxStartupTemplates {
		file := queue[0]
		queue = queue[1:]

		if seen[pathKey(file)] {
			continue
		}

		seen[pathKey(file)] = true

		text, err := r.readText(file)
		if err != nil {
			continue
		}

		for _, source := range r.startupSources(file, text) {
			file, content := source.file, source.content

			r.collectBeanRegistrations(file, content, factories)

			for _, raw := range parser.ExtractIncludes(content) {
				if target := r.IncludePath(raw, file); target != "" {
					queue = append(queue, target)
				}
			}
		}
	}
	// Different factories may register the same ID. Only publish a type on
	// which every observed registration agrees; never chain across factories.
	paths := map[string]string{}

	for _, registrations := range factories {
		for key := range registrations {
			path := r.registeredBean(key, registrations, beans, map[string]bool{})
			if old, found := paths[key]; found && !cfpath.SamePath(old, path) {
				paths[key] = ""
			} else if !found {
				paths[key] = path
			}
		}
	}

	keys := make([]string, 0, len(paths))
	for key := range paths {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	discovered := []parser.Resolver{}

	for _, key := range keys {
		path := paths[key]
		if path == "" {
			continue
		}

		discovered = append(discovered, parser.Resolver{
			Matcher: &parser.LiteralCall{Func: "getBean", Named: parser.AnyNamedArg, Form: parser.IDLiteral, Literal: key, Rest: true},
			Resolve: path, Prefix: "getBean",
		})
	}

	// Startup parsing may have initialized a rule's sync.Once. Recreate
	// configured rules rather than copying their synchronization state.
	out := make([]parser.Resolver, 0, len(r.Resolvers)+len(discovered))
	for i := range r.Resolvers {
		if i == insertion {
			out = append(out, discovered...)
		}

		rule := &r.Resolvers[i]
		out = append(out, parser.Resolver{
			Match: rule.Match, Resolve: rule.Resolve, Prefix: rule.Prefix, Matcher: rule.Matcher,
			NoFollow: rule.NoFollow, Anchored: rule.Anchored,
			DynamicIfMissing: rule.DynamicIfMissing, NameOnly: rule.NameOnly,
		})
	}

	return out
}

func (r *Resolver) collectBeanRegistrations(file, content string, factories map[string]map[string][]beanRegistration) {
	pr := parser.Parse(cfpath.ToURI(file), content, r.Resolvers)

	calls := beanCalls(content)
	for i := range calls {
		call := &calls[i]
		if call.method != "addalias" && call.method != "declarebean" {
			continue
		}

		caller := ""
		if scope, ok := enclosingScope(pr, call.line); ok {
			caller = scope.Name
		}

		comp, _ := r.receiverComponent(call.receiver, call.line, caller, call.method, pr, filepath.Dir(file), nil)

		name, entry, valid := r.beanRegistration(comp, call, filepath.Dir(file))
		if !valid {
			continue
		}

		factoryKey := strings.ToLower(comp + ":" + call.receiver)
		if caller != "" && !strings.Contains(call.receiver, ".") {
			factoryKey += ":" + file + ":" + strings.ToLower(caller)
		}

		registrations := factories[factoryKey]
		if registrations == nil {
			registrations = map[string][]beanRegistration{}
			factories[factoryKey] = registrations
		}

		key := strings.ToLower(name)
		registrations[key] = append(registrations[key], entry)
	}
}

type beanRegistration struct {
	target    string
	component bool
}

func (r *Resolver) registeredBean(name string, registrations map[string][]beanRegistration, beans map[string]string, visiting map[string]bool) string {
	if visiting[name] || len(visiting) >= maxStartupTemplates {
		return ""
	}

	entries, found := registrations[name]
	if !found {
		return beans[name]
	}

	visiting[name] = true
	defer delete(visiting, name)

	var targets []string

	for _, entry := range entries {
		next := entry.target
		if !entry.component {
			next = r.registeredBean(next, registrations, beans, visiting)
		}

		if next == "" {
			return ""
		}

		if !slices.ContainsFunc(targets, func(t string) bool { return cfpath.SamePath(t, next) }) {
			targets = append(targets, next)
		}
	}

	return r.commonBase(targets)
}

// commonBase is the one of targets every other extends, or "" when none is.
// Registrations of one id that disagree are a choice made at run time, and
// this is the type every choice has: Mura aliases contentGateway to
// contentGatewayAdobe on Adobe ColdFusion and to contentGatewayLucee, which
// extends it, otherwise. A method the base declares exists under either
// engine; one only a subclass declares is still reported.
func (r *Resolver) commonBase(targets []string) string {
	if len(targets) == 1 {
		return targets[0]
	}

	for _, base := range targets {
		if !slices.ContainsFunc(targets, func(t string) bool { return !cfpath.SamePath(t, base) && !r.descendsFrom(t, base) }) {
			return base
		}
	}

	return ""
}

// descendsFrom reports whether the component at path extends the one at
// ancestor, directly or through its chain.
func (r *Resolver) descendsFrom(path, ancestor string) bool {
	return r.descendsFromWithin(path, ancestor, 16)
}

// descendsFromDeclared is descendsFrom for a file whose own extends attribute
// the caller already holds (the index lists it beside the file): the first link
// is read from declared instead of looking the file up again.
func (r *Resolver) descendsFromDeclared(path, declared, ancestor string) bool {
	ext := r.extendsFor(declared, path)
	if ext == "" {
		return false
	}

	next := r.ComponentPath(ext, filepath.Dir(path))
	if next == "" || cfpath.SamePath(next, path) {
		return false
	}

	if cfpath.SamePath(next, ancestor) {
		return true
	}

	return r.descendsFromWithin(next, ancestor, 15)
}

func (r *Resolver) descendsFromWithin(path, ancestor string, links int) bool {
	for range links {
		ext, ok := r.extendsOf(path, cfpath.ToURI(path))
		if !ok || ext == "" {
			return false
		}

		next := r.ComponentPath(ext, filepath.Dir(path))
		if next == "" || cfpath.SamePath(next, path) {
			return false
		}

		if cfpath.SamePath(next, ancestor) {
			return true
		}

		path = next
	}

	return false
}

type beanCall struct {
	receiver, method string
	component        string // literal new component, for factory policy discovery
	line             uint32
	args             [][]parser.Token
}

// Use tokens, rather than source regexes, to exclude comments, quoted examples,
// interpolation and computed IDs. Tag templates only contribute cfset calls.
func beanCalls(content string) []beanCall {
	calls := []beanCall{}

	// Only the immediate dotted receiver is needed; the window bounds storage on large files.
	walkActiveTokens(content, 16, func(a *activeTokens, tok *parser.Token) bool {
		method := strings.ToLower(tok.Value)
		if tok.Kind != parser.TokIdent {
			return false
		}

		if method == "new" && len(a.Previous) > 0 && a.Previous[len(a.Previous)-1].Kind == parser.TokEquals {
			if call, ok := beanConstruction(a.Scanner, a.Previous); ok {
				call.line = conv.Uint32(a.Region.StartLine + int(tok.Line))
				calls = append(calls, call)
			}

			return true
		}

		if (method == "addalias" || method == "declarebean" || method == "addbean" || method == "getbean") && a.Scanner.PeekSkipComments().Kind == parser.TokLParen {
			receiver := beanReceiver(a.Previous)

			a.Scanner.NextSkipComments()

			args := beanArguments(a.Scanner)

			if receiver != "" {
				calls = append(calls, beanCall{receiver: receiver, method: method, line: conv.Uint32(a.Region.StartLine + int(tok.Line)), args: args})
			}

			return true
		}

		return false
	})

	return calls
}

func beanReceiver(tokens []parser.Token) string {
	end := len(tokens)
	if end < 2 || tokens[end-1].Kind != parser.TokDot || tokens[end-2].Kind != parser.TokIdent {
		return ""
	}

	start := end - 2
	for start >= 2 && tokens[start-1].Kind == parser.TokDot && tokens[start-2].Kind == parser.TokIdent {
		start -= 2
	}
	// Do not mistake a computed or chained receiver's last member for a variable.
	if start > 0 && (tokens[start-1].Kind == parser.TokDot || tokens[start-1].Kind == parser.TokRParen || tokens[start-1].Kind == parser.TokRBracket) {
		return ""
	}

	var receiver strings.Builder
	for _, tok := range tokens[start : end-1] {
		receiver.WriteString(tok.Value)
	}

	return receiver.String()
}

func beanArguments(scanner *parser.Scanner) [][]parser.Token {
	args := [][]parser.Token{{}}
	depth := 0

	for {
		tok := scanner.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return nil
		}

		switch tok.Kind {
		case parser.TokRParen:
			if depth == 0 {
				return args
			}

			depth--
		case parser.TokLParen, parser.TokLBrace, parser.TokLBracket:
			depth++
		case parser.TokRBrace, parser.TokRBracket:
			depth--
		case parser.TokComma:
			if depth == 0 {
				args = append(args, nil)

				continue
			}
		default:
			// Other tokens are retained so computed arguments fail the literal check.
		}

		args[len(args)-1] = append(args[len(args)-1], tok)
	}
}

func beanArgument(args [][]parser.Token, name string, position int) string {
	for i, arg := range args {
		if len(arg) >= 2 && arg[0].Kind == parser.TokIdent && (arg[1].Kind == parser.TokEquals || arg[1].Kind == parser.TokColon) {
			if !strings.EqualFold(arg[0].Value, name) {
				continue
			}

			arg = arg[2:]
		} else if i != position {
			continue
		}

		if len(arg) != 1 || arg[0].Kind != parser.TokString {
			return ""
		}

		value := arg[0].Value
		if len(value) < 2 || value[0] != value[len(value)-1] {
			return ""
		}

		value = value[1 : len(value)-1]
		if strings.ContainsAny(value, "#\"'") {
			return ""
		}

		return value
	}

	return ""
}

func (r *Resolver) beanRegistration(comp string, call *beanCall, dir string) (string, beanRegistration, bool) {
	if call.method != "addalias" && call.method != "declarebean" {
		return "", beanRegistration{}, false
	}

	first, second := "aliasName", "beanName"
	if call.method == "declarebean" {
		first, second = "beanName", "dottedPath"
	}

	def := r.ResolveFunc(comp, call.method, dir)
	// A similarly named method on another API is not a registration.
	if def == nil || len(def.Arguments) < 2 || !strings.EqualFold(def.Arguments[0].Name, first) || !strings.EqualFold(def.Arguments[1].Name, second) || r.ResolveFunc(comp, "getBean", dir) == nil {
		return "", beanRegistration{}, false
	}

	name, target := beanArgument(call.args, first, 0), beanArgument(call.args, second, 1)
	if name == "" {
		return "", beanRegistration{}, false
	}

	entry := beanRegistration{target: strings.ToLower(target)}
	if call.method == "declarebean" {
		entry.component = true
		if target != "" {
			entry.target = r.ComponentPath(target, dir)
		}
	}

	return name, entry, true
}

func beanConstruction(scanner *parser.Scanner, previous []parser.Token) (beanCall, bool) {
	receiver := beanReceiver(append(previous[:len(previous)-1:len(previous)-1], parser.Token{Kind: parser.TokDot}))
	component := scanner.NextSkipComments()

	name := component.Value
	switch component.Kind {
	case parser.TokString:
		name = beanArgument([][]parser.Token{{component}}, "", 0)
	case parser.TokIdent:
		var suffix strings.Builder

		for scanner.PeekSkipComments().Kind == parser.TokDot {
			scanner.NextSkipComments()

			part := scanner.NextSkipComments()
			if part.Kind != parser.TokIdent {
				return beanCall{}, false
			}

			suffix.WriteString("." + part.Value)
		}

		name += suffix.String()
	default:
		return beanCall{}, false
	}

	if receiver == "" || name == "" || scanner.PeekSkipComments().Kind != parser.TokLParen {
		return beanCall{}, false
	}

	scanner.NextSkipComments()

	return beanCall{receiver: receiver, method: "new", component: name, args: beanArguments(scanner)}, true
}
