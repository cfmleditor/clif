package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// ColdBox keeps a request's response object in prc.response:
// RequestContext.getResponse() — "The response object lives in
// `prc.response`" — stores a coldbox.system.web.context.Response there, and
// RestHandler calls it before reading `arguments.prc.response`. In a handler
// whose chain reaches ColdBox's EventHandler, prc.response is that Response,
// unless the file assigns it itself. No application in the corpus does.

const coldboxResponse = "coldbox.system.web.context.Response"

// coldboxPrcResponse is ColdBox's Response for prc.response in a handler, or "".
func (r *Resolver) coldboxPrcResponse(variable string, pr *parser.ParseResult) string {
	v := strings.ToLower(strings.TrimPrefix(strings.ToLower(variable), "arguments."))
	if v != "prc.response" || !pr.URI.IsFile() || mentions(pr.Content, "response") && writesPrcResponse(fileTokens(pr)) {
		return ""
	}

	path := fileuri.Path(pr.URI)
	if !r.reachesEventHandler(path) {
		return ""
	}

	return r.ComponentPath(coldboxResponse, filepath.Dir(path))
}

// reachesEventHandler reports whether path's extends chain reaches ColdBox's
// EventHandler: by its dotted name, or by resolving to its file, as ColdBox's
// own RestHandler does with a bare extends="EventHandler".
func (r *Resolver) reachesEventHandler(path string) bool {
	target := r.ComponentPath("coldbox.system.EventHandler", filepath.Dir(path))

	return walkAncestors(path, 12, func(path string) (string, bool) {
		ext, ok := r.extendsOf(path, cfpath.ToURI(path))
		if !ok || ext == "" {
			return "", false
		}

		if strings.EqualFold(ext, "coldbox.system.EventHandler") {
			return "", true
		}

		next := r.ComponentPath(ext, filepath.Dir(path))
		if next != "" && target != "" && cfpath.SamePath(next, target) {
			return "", true
		}

		return next, false
	})
}

// writesPrcResponse reports whether tokens, a file's, assign prc.response or
// prc["response"]: written in code, not in a comment or a string.
func writesPrcResponse(tokens []parser.Token) bool {
	for _, code := range codeLists(tokens) {
		for i := 0; i+3 < len(code); i++ {
			if !isWord(code[i], "prc") {
				continue
			}

			next := i + 1

			switch {
			case code[next].Kind == parser.TokDot && isWord(code[next+1], "response"):
				next += 2
			case code[next].Kind == parser.TokLBracket && next+2 < len(code) && code[next+2].Kind == parser.TokRBracket:
				if lit, ok := stringLiteral(code[next+1]); !ok || !strings.EqualFold(lit, "response") {
					continue
				}

				next += 3
			default:
				continue
			}

			if isAssignAt(code, next) {
				return true
			}
		}
	}

	return false
}
