package route

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// Edit is text to put in place of a file's bytes from Start to End.
type Edit struct {
	Start, End int
	Text       string
}

// drawnArg is an argument of a call in a route file: its name in lower case,
// or "" where it is given by position, and where its value is.
type drawnArg struct {
	name       string
	start, end int
}

// Redraw is what to change in a route file for the route dr of it, whose call
// does not write its action's name, to lead to renamed instead: the name is
// written, or resources( "users" ) leaves the action out and the route is drawn
// beside it. The edited file is read again, and ok is false unless it draws
// every route it did, by the same URL, verb and name, each to the same action
// but this one.
func Redraw(file, content string, dr *DeclarativeRoute, renamed string) (edits []Edit, ok bool) {
	if dr.End <= dr.Start || dr.End > len(content) {
		return nil, false
	}

	scan := scannerOf(dr)
	drawn := scan(file, content)
	want := make([]string, 0, len(drawn))

	var call []*DeclarativeRoute // what the call draws

	for i := range drawn {
		r := &drawn[i]
		action := r.Action

		if r.Start == dr.Start {
			call = append(call, r)

			if r.leadsWhere(dr) {
				action = renamed
			}
		}

		want = append(want, drawnKey(r, action))
	}

	args, open := argsOf(content, dr.Start, dr.End)
	if open < 0 || len(call) == 0 {
		return nil, false
	}

	slices.Sort(want)

	for _, edits := range redrawn(content, dr, call, args, open, renamed) {
		if draws(scan(file, applyEdits(content, edits)), want) {
			return edits, true
		}
	}

	return nil, false
}

// scannerOf is what reads the kind of file dr is drawn in.
func scannerOf(dr *DeclarativeRoute) func(file, content string) []DeclarativeRoute {
	if dr.Framework == "coldbox" {
		return scanColdBoxRouter
	}

	return ScanWheelsRoutes
}

// draws reports whether drawn are the routes of want, the sorted drawnKeys.
func draws(drawn []DeclarativeRoute, want []string) bool {
	got := make([]string, 0, len(drawn))
	for i := range drawn {
		got = append(got, drawnKey(&drawn[i], drawn[i].Action))
	}

	slices.Sort(got)

	return slices.Equal(got, want)
}

// leadsWhere reports whether r goes to the action dr does.
func (r *DeclarativeRoute) leadsWhere(dr *DeclarativeRoute) bool {
	return strings.EqualFold(r.Action, dr.Action) && strings.EqualFold(r.Handler, dr.Handler)
}

// drawnKey is what a route is to those who use it. The names ColdBox gives
// those of resources() are not read.
func drawnKey(r *DeclarativeRoute, action string) string {
	if r.Framework == "coldbox" {
		return strings.ToLower(strings.Join([]string{r.Method, r.Pattern, r.Handler, action}, "\x00"))
	}

	return strings.ToLower(strings.Join([]string{r.Method, r.Pattern, r.Name, r.Handler, action}, "\x00"))
}

func applyEdits(content string, edits []Edit) string {
	edits = slices.Clone(edits)
	slices.SortStableFunc(edits, func(a, b Edit) int { return a.Start - b.Start })

	var b strings.Builder

	at := 0

	for _, e := range edits {
		if e.Start < at {
			return ""
		}

		b.WriteString(content[at:e.Start])
		b.WriteString(e.Text)
		at = e.End
	}

	b.WriteString(content[at:])

	return b.String()
}

// argsOf are the arguments of the call in content[from:to], and where its
// parenthesis is.
func argsOf(content string, from, to int) (args []drawnArg, open int) {
	at := strings.IndexByte(content[from:to], '(')
	if at < 0 {
		return nil, -1
	}

	open = from + at
	depth, start, value, name := 0, open+1, open+1, ""

	add := func(end int) {
		value = lex.SkipSpace(content[:end], value)
		if text := strings.TrimRight(content[value:end], " \t\r\n"); text != "" {
			args = append(args, drawnArg{name: name, start: value, end: value + len(text)})
		}
	}

	for i := open; i < to; {
		if next := parser.SkipOpaque(content, i); next > i {
			i = next

			continue
		}

		switch c := content[i]; {
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
			if depth == 0 {
				add(i)

				return args, open
			}
		case depth != 1:
		case c == ',':
			add(i)

			start, value, name = i+1, i+1, ""
		case (c == '=' || c == ':') && name == "":
			if word := strings.TrimSpace(content[start:i]); isWord(word) {
				name, value = strings.ToLower(word), i+1
			}
		}

		i++
	}

	return nil, -1
}

func isWord(s string) bool {
	for i := range len(s) {
		if !lex.IsWord(s[i]) {
			return false
		}
	}

	return s != ""
}

// redrawn are the ways to write it, the plainest first.
func redrawn(content string, dr *DeclarativeRoute, call []*DeclarativeRoute, args []drawnArg, open int, renamed string) [][]Edit {
	quoted := `"` + renamed + `"`

	if dr.resources == "" {
		// get( name = "about" ) goes to about, and root() to home.index.
		if len(args) > 0 && args[0].name == "" {
			return nil
		}

		rest := ""
		if len(args) > 0 {
			rest = ", "
		}

		return [][]Edit{
			{{Start: open + 1, End: open + 1, Text: "action=" + quoted + rest}},
			{{Start: open + 1, End: open + 1, Text: `to="` + dr.Handler + "##" + renamed + `"` + rest}},
		}
	}

	if len(args) == 0 || len(args) > 1 && slices.ContainsFunc(args, func(a drawnArg) bool { return a.name == "" }) {
		return nil
	}

	indent := indentOf(content, dr.Start)

	if dr.Framework == "coldbox" {
		return redrawnColdBox(content, dr, call, args, indent, renamed)
	}

	// A constraint after the call is one of the last route it drew.
	if after := lex.SkipSpace(content, dr.blockEnd); dr.blockEnd == 0 || lex.HasPrefixFold(content[min(after, len(content)):], ".where") {
		return nil
	}

	leave := leaveOut(content, args, "name", call, []string{strings.ToLower(dr.Action)})
	if leave == nil || lex.IndexFold(content, "mapFormat") >= 0 {
		return nil
	}

	plain := true

	var same strings.Builder // the arguments that say what the resource is

	for _, a := range args {
		switch a.name {
		case "only", "except", "nested", "callback":
			continue
		case "", "name", "path", "controller", "singular", "plural":
		default:
			plain = false
		}

		name := a.name
		if name == "" {
			name = "name"
		}

		same.WriteString(name + "=" + content[a.start:a.end] + ", ")
	}

	var one, block strings.Builder

	for _, r := range call {
		if !r.leadsWhere(dr) {
			continue
		}

		verb := "." + strings.ToLower(r.Method) + "("
		name := lowerFirst(strings.TrimPrefix(r.Name, r.scopeName))
		pattern := strings.Trim(strings.TrimPrefix(strings.Trim(r.Pattern, "/"), strings.Trim(r.scopePath, "/")), "/")
		handler := strings.TrimPrefix(r.Handler, r.scopePkg+".")

		one.WriteString(indent + verb + `name="` + name + `", pattern="` + pattern + `(.[format])", to="` + handler + "##" + renamed + `")`)

		on, own := "member", ""

		switch strings.ToLower(dr.Action) {
		case "index", "create":
			on = "collection"
		case "edit":
			own = "edit"
		}

		block.WriteString(indent + "\t" + verb)

		if own != "" {
			block.WriteString(`name="` + own + `", `)
		}

		block.WriteString(`pattern="` + own + `(.[format])", action=` + quoted + `, on="` + on + `")`)
	}

	kind := "." + dr.resources + "("
	inBlock := indent + kind + same.String() + `nested=true, except="` + strings.Join(restActions, ",") + `")` + block.String() + indent + ".end()"

	// users/new is also a users/[key], which the call still draws: the first
	// route a URL matches is the one it goes to.
	if strings.EqualFold(dr.Action, "new") {
		if !plain {
			return nil
		}

		return [][]Edit{append(leave, Edit{Start: dr.Start, End: dr.Start, Text: strings.TrimPrefix(one.String(), indent) + indent})}
	}

	ways := make([][]Edit, 0, 2)
	if plain {
		ways = append(ways, append(slices.Clone(leave), Edit{Start: dr.blockEnd, End: dr.blockEnd, Text: one.String()}))
	}

	return append(ways, append(slices.Clone(leave), Edit{Start: dr.blockEnd, End: dr.blockEnd, Text: inBlock}))
}

// redrawnColdBox draws every route of the URL again, since ColdBox takes the
// first route a URL matches whatever its verb.
func redrawnColdBox(content string, dr *DeclarativeRoute, call []*DeclarativeRoute, args []drawnArg, indent, renamed string) [][]Edit {
	for _, a := range args {
		if a.name == "module" || a.name == "namespace" || a.name == "meta" {
			return nil
		}
	}

	var (
		verbs []string
		moved []string
	)

	for _, r := range call {
		if r.Pattern != dr.Pattern {
			continue
		}

		action := r.Action
		if strings.EqualFold(action, dr.Action) {
			action = renamed
		}

		verbs = append(verbs, r.Method+` : "`+action+`"`)
		moved = append(moved, strings.ToLower(r.Action))
	}

	leave := leaveOut(content, args, "resource", call, moved)
	if leave == nil {
		return nil
	}

	name := dr.Handler

	switch strings.ToLower(dr.Action) {
	case "new", "edit":
		name += "." + strings.ToLower(dr.Action)
	case "show", "update", "delete":
		name += ".process"
	}

	text := `route( "` + dr.Pattern + `" )` + indent + `.as( "` + name + `" )` + indent + `.withHandler( "` + dr.Handler + `" )` +
		indent + ".toAction( { " + strings.Join(verbs, ", ") + " } )"

	// photos/new is also a photos/:id, which the call still draws.
	if strings.EqualFold(dr.Action, "new") {
		return [][]Edit{append(leave, Edit{Start: dr.Start, End: dr.Start, Text: text + indent + "."})}
	}

	return [][]Edit{append(leave, Edit{Start: dr.End, End: dr.End, Text: indent + "." + text})}
}

// leaveOut changes the only or the except argument of a resources() call that
// draws call, so that it does not draw the actions of moved, or is nil where
// that cannot be done. first is the name of the call's first argument.
func leaveOut(content string, args []drawnArg, first string, call []*DeclarativeRoute, moved []string) []Edit {
	var only, except *drawnArg

	for i := range args {
		switch args[i].name {
		case "only":
			only = &args[i]
		case "except":
			except = &args[i]
		}
	}

	for _, a := range []*drawnArg{only, except} {
		if a == nil {
			continue
		}

		// One that is not all read may leave out what is not known.
		text := content[a.start:a.end]
		if vars := (routerVars{content: content}); len(vars.actionList(text)) != strings.Count(text, ",")+1 && (text[0] == '[' || vars.actionList(text) == nil) {
			return nil
		}
	}

	var kept, left []string

	for _, action := range restActions {
		draws := slices.ContainsFunc(call, func(r *DeclarativeRoute) bool { return strings.EqualFold(r.Action, action) })

		switch {
		case draws && !slices.Contains(moved, action):
			kept = append(kept, action)
		case only == nil || draws:
			left = append(left, action)
		}
	}

	if only != nil && except == nil && len(kept) > 0 {
		return []Edit{{Start: only.start, End: only.end, Text: `"` + strings.Join(kept, ",") + `"`}}
	}

	text := `"` + strings.Join(left, ",") + `"`
	if except != nil {
		return []Edit{{Start: except.start, End: except.end, Text: text}}
	}

	edits := make([]Edit, 0, 3)
	if args[0].name == "" {
		edits = append(edits, Edit{Start: args[0].start, End: args[0].start, Text: first + "="})
	}

	// Before a callback, which may be a page long.
	return append(edits, Edit{Start: args[0].end, End: args[0].end, Text: ", except=" + text})
}

// indentOf is a new line for a call that goes on the chain at start.
func indentOf(content string, start int) string {
	line := strings.LastIndexByte(content[:start], '\n') + 1
	at := lex.SkipSpace(content[:start], line)

	newline := "\n"
	if line > 1 && content[line-2] == '\r' {
		newline = "\r\n"
	}

	indent := newline + content[line:at]
	if at < start || content[start] != '.' {
		indent += "\t"
	}

	return indent
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToLower(s[:1]) + s[1:]
}
