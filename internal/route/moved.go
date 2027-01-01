package route

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// MovedName is name, the way a route names a controller or a view (`users`,
// `api.v1.Users`, `admin/users`), as it is written once the file oldPath it
// names is newPath: as little of its end as says where the file went. It is ""
// where no part of name can stay, or it needs no change.
func MovedName(name, oldPath, newPath string) string {
	above, dest := withoutExt(oldPath), withoutExt(newPath)

	sep := "."
	if strings.Contains(name, "/") {
		sep = "/"
	}

	var (
		lowered bool // `users` for Users.cfc, as Wheels writes it
		partial bool // `row` for _row.cfm, as Wheels names a partial
	)

	for end := len(name); end > 0; {
		start := strings.LastIndexAny(name[:end], "./") + 1
		seg, was := name[start:end], filepath.Base(above)

		if end == len(name) && strings.EqualFold("_"+seg, was) {
			was, partial = was[1:], true
		}

		if seg == "" || !strings.EqualFold(seg, was) {
			return ""
		}

		if seg != was && seg[:1] == strings.ToLower(seg[:1]) {
			lowered = true
		}

		above = filepath.Dir(above)

		if rel, ok := cfpath.Under(dest, above); ok && rel != "" {
			dir, base := "", rel
			if at := strings.LastIndexByte(rel, '/'); at >= 0 {
				dir, base = rel[:at+1], rel[at+1:]
			}

			if partial {
				var still bool
				if base, still = strings.CutPrefix(base, "_"); !still {
					return ""
				}
			}

			if lowered {
				dir, base = lowerFirst(dir), lowerFirst(base)
			}

			if moved := name[:start] + strings.ReplaceAll(dir, "/", sep) + base; moved != name && lex.IsWordIdent(strings.NewReplacer(".", "", "/", "", "-", "").Replace(moved)) {
				return moved
			}

			return ""
		}

		end = start - 1
	}

	return ""
}

func withoutExt(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path))
}

// MoveTarget is the edit to the route ref once targets[at], one of those it
// leads to, is the file newPath: ok is false where the route does not name the file, as an
// action of the controller it is written in, or cannot name the new one.
func (r *Resolver) MoveTarget(ref *Ref, targets []Target, at int, newPath string) (e Edit, ok bool) {
	t := &targets[at]
	to := len(ref.Value)

	switch at, spelled := ref.ActionStart(t.Method); {
	case ref.NamedRoute, t.Kind == KindView && slices.ContainsFunc(targets, func(t Target) bool { return t.Kind == KindController }):
		// A route's own name; the view an action shows follows from the action.
		return Edit{}, false
	case t.Kind == KindView:
		if ext := filepath.Ext(ref.Value); lex.HasPrefixFold(ext, ".cfm") {
			to -= len(ext)
		}
	case spelled && at == 0:
		return Edit{}, false
	case spelled:
		to = at - 1
		if at > 1 && ref.Value[at-2:at] == "##" {
			to--
		}
	}

	from := strings.LastIndexByte(ref.Value[:to], ':') + 1
	for from < to && (ref.Value[from] == '/' || ref.Value[from] == '.') {
		from++
	}

	moved := MovedName(ref.Value[from:to], t.Path, newPath)
	if moved == "" {
		return Edit{}, false
	}

	return Edit{Start: int(ref.Start) + from, End: int(ref.Start) + to, Text: moved}, true
}

// MoveHandler is what to change in the call of a route file that draws dr for
// its routes to lead to the controller moved, by the URLs, verbs and names they
// had: resources( "users" ) is given the controller beside its name. ok is
// false where that cannot be told, the controller of a block around it say.
func MoveHandler(file, content string, dr *DeclarativeRoute, moved string) (edits []Edit, ok bool) {
	if dr.End <= dr.Start || dr.End > len(content) {
		return nil, false
	}

	scan := scannerOf(dr)
	drawn := scan(file, content)
	want := make([]string, 0, len(drawn))

	for i := range drawn {
		r := drawn[i]
		if r.Start == dr.Start && strings.EqualFold(r.Handler, dr.Handler) {
			r.Handler = moved
		}

		want = append(want, drawnKey(&r, r.Action))
	}

	slices.Sort(want)

	for _, edits := range handlerEdits(content, dr, moved) {
		if draws(scan(file, applyEdits(content, edits)), want) {
			return edits, true
		}
	}

	return nil, false
}

// handlerEdits are the ways a call may name its controller: in one of its
// strings, or in an argument it does not have yet.
func handlerEdits(content string, dr *DeclarativeRoute, moved string) [][]Edit {
	var ways [][]Edit

	for i := dr.Start; i < dr.End; {
		next := parser.SkipOpaque(content, i)
		if next <= i {
			i++

			continue
		}

		if c := content[i]; (c == '"' || c == '\'') && next <= dr.End && next > i+2 {
			text := content[i+1 : next-1]

			// users##show, and users.show in ColdBox.
			for _, name := range []string{text, cutLast(text, "##"), cutLast(text, ".")} {
				prefix, isEnd := cutSuffixFold(dr.Handler, name)
				if rest, same := strings.CutPrefix(moved, prefix); isEnd && same && name != "" {
					ways = append(ways, []Edit{{Start: i + 1, End: i + 1 + len(name), Text: rest}})
				}
			}
		}

		i = next
	}

	args, _ := argsOf(content, dr.Start, dr.End)
	if dr.resources == "" || len(args) == 0 || len(args) > 1 && slices.ContainsFunc(args, func(a drawnArg) bool { return a.name == "" }) {
		return ways
	}

	name, first := "controller", "name"
	if dr.Framework == "coldbox" {
		name, first = "handler", "resource"
	}

	edits := make([]Edit, 0, 2)
	if args[0].name == "" {
		edits = append(edits, Edit{Start: args[0].start, End: args[0].start, Text: first + "="})
	}

	return append(ways, append(edits, Edit{
		Start: args[0].end, End: args[0].end,
		Text: ", " + name + `="` + strings.TrimPrefix(moved, dr.scopePkg+".") + `"`,
	}))
}

func cutLast(s, sep string) string {
	if before, _, ok := strings.CutLast(s, sep); ok {
		return before
	}

	return ""
}

// cutSuffixFold is what s, a dotted name, has before its last segments, suffix.
func cutSuffixFold(s, suffix string) (before string, ok bool) {
	at := len(s) - len(suffix)
	if at < 0 || !strings.EqualFold(s[at:], suffix) || at > 0 && s[at-1] != '.' {
		return "", false
	}

	return s[:at], true
}
