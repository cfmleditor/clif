package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
)

// CollectionChoice follows cond ? obj.all() : [obj.one(key)] when one
// selects a member of all or throws. A unique owner of both operations
// suggests a target but does not prove the runtime type of obj.
func (r *Resolver) CollectionChoice(rhs string) (owner, element string) {
	if r.Index == nil || !strings.Contains(rhs, "[") {
		return "", ""
	}

	branches, ok := ternaryBranches(rhs)
	if !ok || len(branches) != 2 {
		return "", ""
	}

	if strings.HasPrefix(branches[0], "[") {
		branches[0], branches[1] = branches[1], branches[0]
	}

	many, one := branches[0], branches[1]
	if !strings.HasPrefix(one, "[") || !strings.HasSuffix(one, "]") {
		return "", ""
	}

	left, list, ok := callChain(many)
	if !ok || !isIdent(left) || len(list) != 1 || strings.TrimSpace(list[0].args) != "" {
		return "", ""
	}

	right, item, ok := callChain(strings.TrimSpace(one[1 : len(one)-1]))
	if !ok || !strings.EqualFold(left, right) || len(item) != 1 || strings.EqualFold(item[0].name, list[0].name) {
		return "", ""
	}

	return r.selectionSource(list[0].name, item[0].name)
}

func (r *Resolver) selectionSource(list, item string) (owner, element string) {
	var (
		selector, collection *parser.FunctionDef
		declarers            int
	)

	for _, fd := range r.Index.Lookup(list) {
		if !fd.URI.IsFile() {
			continue
		}

		path := fileuri.Path(fd.URI)
		if frameworkapi.IsStub(path) || !strings.EqualFold(filepath.Ext(path), ".cfc") {
			continue
		}

		declarers++
		if declarers > 32 {
			return "", ""
		}

		picked := r.LookupFuncWithExtends(path, item)
		if picked == nil {
			continue
		}

		if owner != "" || picked.URI != fd.URI {
			return "", ""
		}

		owner, selector, collection = path, picked, fd
	}

	if selector == nil || !r.publicChoiceMethods(owner, list, item) || !selectsListItem(r.producerFor(selector), list) {
		return "", ""
	}

	elem := r.builtCollectionElement(collection)
	if elem == "" || strings.Contains(elem, "|") {
		return "", ""
	}

	return owner, r.ComponentPath(elem, filepath.Dir(owner))
}

func selectsListItem(plan *producerMethod, list string) bool {
	if plan == nil || len(plan.body) != 2 {
		return false
	}

	loop, fail := &plan.body[0], &plan.body[1]
	if loop.kind != "loop" || loop.target == "" || fail.kind != "stop" {
		return false
	}

	header := producerTokens(loop.header)
	if len(header) != 5 || !isWord(header[1], "in") || !isWord(header[2], list) || header[3].Value != "(" || header[4].Value != ")" {
		return false
	}

	body := loop.body
	for len(body) == 1 {
		n := &body[0]
		switch n.kind {
		case "block", "if":
			if len(n.alternative) != 0 {
				return false
			}

			body = n.body
		case "return":
			return strings.EqualFold(producerPath(producerTokens(n.expression)), loop.target)
		default:
			return false
		}
	}

	return false
}

func (r *Resolver) publicChoiceMethods(owner, list, item string) bool {
	src := r.sourceInfo(owner)
	spans := src.functionSpans()

	var a, b int

	for i := range spans {
		s := &spans[i]
		switch {
		case strings.EqualFold(s.Name, list):
			a++
		case strings.EqualFold(s.Name, item):
			b++
		default:
			continue
		}

		if s.Access != "" && !strings.EqualFold(s.Access, "public") && !strings.EqualFold(s.Access, "remote") {
			return false
		}
	}

	return a == 1 && b == 1
}
