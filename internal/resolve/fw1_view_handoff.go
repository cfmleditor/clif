package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// fw1ViewRcElement resolves the element component of `rc.<key>` or
// `rc.<key>.<field>` in a FW/1 view `.cfm` by tracing the matching FW/1
// controller action (`controllers/<section>.cfc::<item>(rc)`).
func (r *Resolver) fw1ViewRcElement(rest string, pr *parser.ParseResult, depth int) string {
	if pr == nil || !pr.URI.IsFile() {
		return ""
	}

	key, field, hasField := strings.Cut(rest, ".")
	if !isIdent(key) || (hasField && !isIdent(field)) {
		return ""
	}

	path := fileuri.Path(pr.URI)
	if !strings.EqualFold(filepath.Ext(path), ".cfm") {
		return ""
	}

	root := r.FindApplicationRoot(filepath.Dir(path))
	if root == "" {
		return ""
	}

	app := filepath.Join(root, "Application.cfc")
	if !r.isFW1Application(app, root) {
		return ""
	}

	viewsFolder, controllersFolder := "views", "controllers"

	if text, err := r.readText(app); err == nil {
		if v := fw1FolderSetting(text, "viewsFolder"); v != "" {
			viewsFolder = v
		}

		if c := fw1FolderSetting(text, "controllersFolder"); c != "" {
			controllersFolder = c
		}
	}

	section, item, ok := fw1ViewSectionItem(root, path, viewsFolder)
	if !ok {
		return ""
	}

	controllerPath := filepath.Join(root, controllersFolder, section+".cfc")
	if info, err := r.fs().Stat(controllerPath); err != nil || info.IsDir() {
		return ""
	}

	hpr := r.handlerParse(controllerPath)
	if hpr == nil {
		return ""
	}

	var scope *parser.FuncScope

	for i := range hpr.Scopes {
		if strings.EqualFold(hpr.Scopes[i].Name, item) {
			scope = &hpr.Scopes[i]

			break
		}
	}

	if scope == nil {
		return ""
	}

	writes := onLines(r.assignmentsIn(controllerPath, hpr.Content), scope.Start, scope.End)

	rhs, line, ok := lastMemberWrite(hpr.Content, writes, "rc", key)
	if !ok {
		return ""
	}

	controllerDir := filepath.Dir(controllerPath)
	if !hasField {
		return r.elementOf(rhs, line, scope.Start, scope.Name, hpr, controllerDir, depth+1, "")
	}

	return r.fieldElement(rhs, field, line, scope.Name, hpr, controllerDir, "")
}

func (r *Resolver) isFW1Application(app, root string) bool {
	if info, err := r.fs().Stat(app); err != nil || info.IsDir() {
		return false
	}

	return r.ResolveFunc(app, "view", root) != nil && r.ResolveFunc(app, "buildURL", root) != nil
}

// fw1ViewSectionItem extracts (section, item) from `<root>/<viewsFolder>/<section>/<item>.cfm`.
func fw1ViewSectionItem(root, path, viewsFolder string) (section, item string, ok bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", "", false
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 3 || !strings.EqualFold(parts[0], viewsFolder) {
		return "", "", false
	}

	item = strings.TrimSuffix(parts[2], filepath.Ext(parts[2]))
	if !isIdent(parts[1]) || !isIdent(item) {
		return "", "", false
	}

	return parts[1], item, true
}

// fw1FolderSetting extracts a single folder setting (e.g. viewsFolder or
// controllersFolder) from an Application.cfc's variables.framework config.
func fw1FolderSetting(src, key string) string {
	if parser.IndexFold(src, key) < 0 {
		return ""
	}

	tokens := allTokens(src)
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].Kind != parser.TokIdent || !strings.EqualFold(tokens[i].Value, key) {
			continue
		}

		if tokens[i+1].Kind != parser.TokColon && tokens[i+1].Kind != parser.TokEquals {
			continue
		}

		if tokens[i+2].Kind != parser.TokString || len(tokens[i+2].Value) < 2 {
			continue
		}

		val := strings.Trim(tokens[i+2].Value[1:len(tokens[i+2].Value)-1], "/\\ ")
		if val != "" && !strings.ContainsAny(val, "#/\\") {
			return val
		}
	}

	return ""
}
