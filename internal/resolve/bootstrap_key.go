package resolve

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// ColdBox publishes its controller at application[locateAppKey()].
// The parser collapses every index to [], so recover this specific key
// from the call's source before using the bootstrap binding.
func (r *Resolver) bootstrapController(pr *parser.ParseResult, c *parser.CallSite) string {
	if pr == nil || !pr.URI.IsFile() || !c.HasSpan || int(c.StartByte) > len(pr.Content) {
		return ""
	}

	file := fileuri.Path(pr.URI)
	if !strings.HasSuffix(strings.ToLower(filepath.ToSlash(file)), "/system/bootstrap.cfc") {
		return ""
	}

	tokens := r.fileTokens(pr)

	at := 0
	for at < len(tokens) && tokens[at].Offset < int(c.StartByte) {
		at++
	}

	for _, v := range slices.Backward(c.Chain) {
		if at < 4 || tokens[at-1].Kind != parser.TokDot || tokens[at-2].Kind != parser.TokRParen {
			return ""
		}

		open := producerGroupStart(tokens, at-2)
		if open < 2 || !strings.EqualFold(tokens[open-1].Value, parser.CallHopName(v)) {
			return ""
		}

		at = open - 1
	}

	if at < 5 || tokens[at-1].Kind != parser.TokDot || tokens[at-2].Kind != parser.TokRBracket {
		return ""
	}

	key := at - 3
	switch {
	case strings.EqualFold(tokens[key].Value, "appKey"):
		scope := pr.FuncScopeAt(int(c.Line))

		writes := writesTo(onLines(pr.Assignments(), scope.Start, scope.End), "appKey", writeRule{scopes: []string{"local"}, compound: true})
		if len(writes) != 1 || !writes[0].Local || writes[0].At >= int(c.StartByte) || wheelsTokens(writes[0].ValueText(pr.Content)) != wheelsTokens("locateAppKey()") {
			return ""
		}
	case at >= 7 && tokens[key].Kind == parser.TokRParen && tokens[key-1].Kind == parser.TokLParen && strings.EqualFold(tokens[key-2].Value, "locateAppKey"):
		key -= 2
	default:
		return ""
	}

	if tokens[key-1].Kind != parser.TokLBracket || !strings.EqualFold(tokens[key-2].Value, "application") {
		return ""
	}

	const controller = "coldbox.system.web.Controller"

	if !samePath(r.ComponentPath("coldbox.system.Bootstrap", filepath.Dir(file)), file) {
		return ""
	}

	methods := r.sourceMethods(file)
	if !strings.Contains(methods["loadcoldbox"].body, wheelsTokens("var appKey=locateAppKey()")) || !strings.Contains(methods["loadcoldbox"].body, wheelsTokens("application[appKey]=new coldbox.system.web.Controller(variables.COLDBOX_APP_ROOT_PATH,appKey)")) {
		return ""
	}

	return controller
}
