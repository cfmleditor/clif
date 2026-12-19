package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// A class name and a known member are evidence, not proof that a matching
// jar is installed. Keep static and instance contracts distinct.
var javaMembers = map[string]string{ //nolint:gosec // Java method names only.
	"java.lang.System":                                            "::setProperty",
	"java.lang.Double":                                            "::valueOf",
	"java.util.HashMap":                                           ".size",
	"java.io.FileOutputStream":                                    ".flush",
	"lucee.runtime.util.AstUtil":                                  ".astFromString",
	"lucee.runtime.type.StructImpl":                               ".size",
	"lucee.runtime.config.s3.BundleProvider":                      "::getMappings",
	"lucee.loader.engine.BundleProvider":                          "::getMappings",
	"org.apache.poi.Version":                                      "::getVersion",
	"org.apache.poi.xwpf.usermodel.XWPFDocument":                  ".createParagraph",
	"org.apache.batik.transcoder.image.PNGTranscoder":             ".transcode",
	"software.amazon.awssdk.auth.credentials.AwsBasicCredentials": "::create",
	"com.microsoft.aad.msal4j.ClientCredentialFactory":            "::createFromSecret",
	"com.microsoft.aad.msal4j.ConfidentialClientApplication":      "::builder",
}

func (a *annotator) javaImport(c *Call, site *parser.CallSite) *Inference {
	name, ok := missingComponent(c.Reason)
	if !ok || int(site.StartByte) > len(a.pr.Content) {
		return nil
	}

	if len(site.Chain) != 0 {
		return a.importedClassObject(name, site)
	}

	prefix := a.pr.Content[:site.StartByte]

	member := "." + site.FuncName
	if site.Variable == "" {
		if site.Component != name || !strings.HasSuffix(prefix, name+"::") {
			return nil
		}

		member = "::" + site.FuncName
	}

	class := name

	basis := "Qualified class " + name
	if !strings.Contains(name, ".") {
		class, basis = importedClass(prefix, name)
		if javaMembers[class] != member && strings.HasSuffix(basis, ".*") && javaMembers["java.lang."+name] == member {
			class, basis = "java.lang."+name, "Implicit java.lang class"
		}
	}

	if javaMembers[class] != member {
		return nil
	}

	return inferred(ConfidenceMedium, "java-class", class, basis, "Java API "+class+member, "Runtime classpath unverified")
}

// classMembers are java.lang.Class methods every class answers, reached
// through getClass(), which every Java object has.
var classMembers = map[string]bool{
	"getName": true, "getSimpleName": true, "getCanonicalName": true,
	"getTypeName": true, "getPackageName": true,
}

// importedClassObject is new X().getClass().getName() where X is a Java
// class the enclosing blocks import: Lucee's tests read a class's name that
// way. Only an import counts, explicit or by package; a bare name could as
// well be a CFC that is missing, and an implicit java.lang class has no
// reason to be constructed only to be named.
func (a *annotator) importedClassObject(name string, site *parser.CallSite) *Inference {
	if !classMembers[site.FuncName] {
		return nil
	}

	// The receiver is the class's own object: new X().getClass().
	prefix := a.pr.Content[:site.StartByte]
	if !strings.HasSuffix(strings.TrimRight(prefix, " \t."), name+"().getClass()") {
		return nil
	}

	class, basis := importedClass(prefix, name)
	if !strings.HasPrefix(basis, "import ") {
		return nil
	}

	return inferred(ConfidenceMedium, "java-class", class, basis, "Java object "+class+": getClass()."+site.FuncName+"()", "Runtime classpath unverified")
}

// Track imports only in enclosing blocks. In particular, inline components
// can import different classes with the same simple name in sibling blocks.
func importedClass(prefix, name string) (class, evidence string) {
	sc := parser.NewScriptScanner(prefix)

	var (
		paths []string
		marks []int
	)

	prev := ";"

	for {
		t := sc.NextSkipComments()
		if t.Kind == parser.TokEOF {
			break
		}

		switch t.Value {
		case "{":
			marks = append(marks, len(paths))
		case "}":
			if len(marks) == 0 {
				return "", ""
			}

			paths = paths[:marks[len(marks)-1]]
			marks = marks[:len(marks)-1]
		}

		if (prev == "{" || prev == ";" || prev == "}") && strings.EqualFold(t.Value, "import") {
			path := javaImportPath(sc)
			if path == "" {
				return "", ""
			}

			paths = append(paths, path)
			prev = ";"

			continue
		}

		prev = t.Value
	}

	explicit, wild := "", ""

	for _, path := range paths {
		switch {
		case strings.HasSuffix(path, "."+name):
			if explicit != "" && explicit != path {
				return "", ""
			}

			explicit = path
		case strings.HasSuffix(path, ".*"):
			if wild != "" && wild != path {
				return "", ""
			}

			wild = path
		}
	}

	if explicit != "" {
		return explicit, "import " + explicit
	}

	if wild != "" {
		return strings.TrimSuffix(wild, "*") + name, "import " + wild
	}

	return "java.lang." + name, "Implicit java.lang class"
}

func javaImportPath(sc *parser.Scanner) string {
	t := sc.NextSkipComments()
	if t.Kind == parser.TokString && len(t.Value) >= 2 && sc.NextSkipComments().Value == ";" {
		return t.Value[1 : len(t.Value)-1]
	}

	var b strings.Builder
	for t.Kind == parser.TokIdent || t.Value == "*" {
		b.WriteString(t.Value)

		switch sc.NextSkipComments().Value {
		case ";":
			return b.String()
		case ".":
			b.WriteByte('.')
		default:
			return ""
		}

		t = sc.NextSkipComments()
	}

	return ""
}

// Infer the receiver of the last call only. A second direct method on
// the root in the same caller must corroborate the proposed Java API.
func (a *annotator) javaChain(site *parser.CallSite) *Inference {
	if len(site.Chain) != 1 || site.Caller == "" {
		return nil
	}

	hop := parser.CallHopName(site.Chain[0])

	var target, peer string

	switch hop + "." + site.FuncName {
	case "getConstructor.newInstance":
		target, peer = "java.lang.reflect.Constructor", "getName"
	case "getClassLoader.toString":
		target, peer = "java.lang.ClassLoader", "getName"
	case "getBodyPart.getContent", "getBodyPart.getContentType":
		target, peer = "JavaMail BodyPart", "getCount"
	default:
		return nil
	}

	for i := range a.calls {
		s := &a.calls[i]
		if s.Caller == site.Caller && strings.EqualFold(s.Variable, site.Variable) && len(s.Chain) == 0 && s.FuncName == peer {
			return inferred(ConfidenceMedium, "java-chain", target, site.Variable+"."+peer+"()", hop+"()."+site.FuncName+"()")
		}
	}

	return nil
}
