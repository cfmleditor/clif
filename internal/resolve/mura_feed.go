package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// A Mura scope forwards getFeed(id) to the named bean. Only specialize
// the branch selected by a registered entity-specific feed. The fallback
// bean, arbitrary overrides and computed IDs keep their existing types.
func (r *Resolver) muraFeedReturn(fd *parser.FunctionDef, expression, dir string) string {
	if fd == nil || !strings.EqualFold(fd.Name, "getFeed") || len(fd.Arguments) != 1 || !strings.EqualFold(fd.Arguments[0].Name, "entityName") {
		return ""
	}

	scanner := callArgumentScanner(expression)
	if scanner == nil {
		return ""
	}

	args := beanArguments(scanner)
	if len(args) != 1 {
		return ""
	}

	id := beanArgument(args, "entityName", 0)
	if id == "" {
		return ""
	}

	wrapper := r.producerFor(fd)
	if wrapper == nil || len(wrapper.body) != 1 || wrapper.body[0].kind != "return" || !strings.EqualFold(wrapper.body[0].expression, "getBean ( arguments . entityName ) . getFeed ( )") {
		return ""
	}

	bean := r.registeredLiteralBean(id, dir)
	if bean == "" {
		return ""
	}

	pr := r.plainParseOf(bean, r.sourceInfo(bean).content)
	if pr == nil || !strings.EqualFold(pr.EntityName(), id) {
		return ""
	}

	getter := r.LookupFuncWithExtends(bean, "getFeed")
	if getter == nil || !selectsEntityFeed(r.producerFor(getter)) {
		return ""
	}

	return r.registeredLiteralBean(id+"Feed", dir)
}

// The first branch must bind the returned local. Configuration calls may
// follow, but another assignment or an early return invalidates the binding.
func selectsEntityFeed(method *producerMethod) bool {
	if method == nil || len(method.body) < 2 {
		return false
	}

	first, last := method.body[0], method.body[len(method.body)-1]
	if first.kind != "if" || len(first.body) != 1 || last.kind != "return" || !strings.EqualFold(last.expression, "feed") {
		return false
	}

	bind := first.body[0]
	if bind.kind == "block" && len(bind.body) == 1 {
		bind = bind.body[0]
	}

	if bind.kind != "set" || bind.target != "local.feed" {
		return false
	}

	for _, suffix := range []string{"'Feed'", `"Feed"`} {
		if strings.EqualFold(first.expression, "getServiceFactory ( ) . containsBean ( variables . entityName & "+suffix+" )") && strings.EqualFold(bind.expression, "getBean ( variables . entityName & "+suffix+" )") {
			return feedConfiguration(method.body[1 : len(method.body)-1])
		}
	}

	return false
}

func feedConfiguration(nodes []producerNode) bool {
	for i := range nodes {
		n := &nodes[i]
		switch n.kind {
		case "effect", "noop":
		case "if", "block":
			if !feedConfiguration(n.body) || !feedConfiguration(n.alternative) {
				return false
			}
		default:
			return false
		}
	}

	return true
}
