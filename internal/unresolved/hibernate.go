package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Hibernate 5.6 SessionFactoryImplementor exposes getDialect() (deprecated
// since 5.2). It isn't part of the portable SessionFactory contract.
func (a *annotator) hibernateDialect(c *Call, site *parser.CallSite) *Inference {
	const (
		reason  = "method 'getDialect' not found on builtin native.sessionfactory"
		factory = "org.hibernate.engine.spi.SessionFactoryImplementor.getDialect()"
	)

	if !strings.EqualFold(c.Reason, reason) && !strings.EqualFold(c.Reason, reason+" (chain to 'toString')") {
		return nil
	}

	if site.Variable != "" || len(site.Chain) == 0 || site.StartByte >= site.EndByte || uint64(site.EndByte) > uint64(len(a.pr.Content)) {
		return nil
	}

	root, ok := parser.CallExpression(site.Chain[0])
	if !ok || evidenceTokens(root) != evidenceTokens("ormGetSessionFactory()") {
		return nil
	}

	leaf := evidenceTokens(a.pr.Content[site.StartByte:site.EndByte])
	target := factory

	if strings.EqualFold(c.Reason, reason) {
		if len(site.Chain) != 1 || leaf != evidenceTokens("getDialect()") {
			return nil
		}
	} else {
		if len(site.Chain) != 2 || leaf != evidenceTokens("toString()") {
			return nil
		}

		hop, ok := parser.CallExpression(site.Chain[1])
		if !ok || evidenceTokens(hop) != evidenceTokens("getDialect()") {
			return nil
		}

		target = "org.hibernate.dialect.Dialect.toString()"
	}

	return inferred(ConfidenceMedium, "hibernate-spi", target, "ormGetSessionFactory() returns a session factory", "Hibernate 5.6 declares "+factory+" returning Dialect", "Deprecated SPI, runtime version unverified")
}
