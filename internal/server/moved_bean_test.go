package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// An open page holds where its beans are, as the index does, and the workspace
// is indexed again without it: a bean moved to another folder was looked for
// at its old path until the page was edited.
func TestABeanMovedUnderAnOpenPageIsFollowed(t *testing.T) {
	const page = "component {\n\tfunction init() {\n\t\tvariables.svc = getBean(\"alias\");\n\t}\n\tfunction go() {\n\t\tvariables.svc.deliver();\n\t}\n}"

	s, doc, at := calledWorkspace(t, [][2]string{
		{"Page.cfc", page},
		{"Mailer.cfc", "component { function deliver( required to ) {} }"},
		{"Factory.cfc", "component { function getBean(string beanName) {} function addAlias(string aliasName, string beanName) {} }"},
		{"startup.cfm", `<cfset f = new Factory()><cfset f.addAlias("alias", "Mailer")>`},
		// So the name alone does not say which is called.
		{"Other.cfc", "component { function deliver() {} }"},
	})
	waitForOpenCacheBuild(t, s, doc)

	dir := s.WorkspaceFolders[0]
	s.BeanPaths = map[string]string{"": dir}
	s.StartupFiles = []string{filepath.Join(dir, "startup.cfm")}
	s.ComponentResolvers = []config.Resolver{{Match: `getBean("$1")`, Resolve: "$1", Prefix: "getBean"}}
	s.invalidateResolver()
	s.indexWorkspace()
	s.reparseOpenDocuments()

	hover := func() bool {
		out, err := s.handleHover(t.Context(), at("variables.svc.del|iver"))
		if err != nil {
			t.Fatal(err)
		}

		h, _ := out.(*protocol.Hover)

		return h != nil && strings.Contains(hoverText(h), "required any to")
	}

	eventually(t, "the bean is not known to start with", hover)

	from, to := filepath.Join(dir, "Mailer.cfc"), filepath.Join(dir, "mail", "Mailer.cfc")
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}

	s.applyWatchedFileChanges([]protocol.FileEvent{
		{URI: uri.File(from), Type: protocol.FileChangeTypeDeleted},
		{URI: uri.File(to), Type: protocol.FileChangeTypeCreated},
	})
	eventually(t, "the bean is looked for at its old path", hover)
}
