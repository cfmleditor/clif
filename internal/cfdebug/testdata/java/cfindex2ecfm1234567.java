import java.util.*;

// Test fixture for internal/cfdebug: plays the class ColdFusion compiles
// www/index.cfm to. Each statement sits on the line of the CFML it stands
// for, and the test rewrites SourceFile to the template's server path, as
// ColdFusion records it. Compiled with -g:source,lines, so, like CF's own
// classes, it has line numbers but no local variable table.
public class cfindex2ecfm1234567 {
    final FakePageContext pageContext = new FakePageContext();

    public static void main(String[] args) throws Exception {
        cfindex2ecfm1234567 page = new cfindex2ecfm1234567();
        System.in.read(); for (int req = 1; ; req++) { page.runPage(req); Thread.sleep(50); }
    }

    Object runPage(int req) { pageContext.begin(req); Map<String, Object> v = pageContext.SymTab_findBuiltinScope("VARIABLES");
        v.put("GREETING", "hello");
        v.put("USER", FakePageContext.struct("NAME", "Ada", "ROLES", FakePageContext.array("admin", "dev")));
        v.put("TOTAL", 0); cfwidget2ecfc1111111$funcGETNAME.runFunction(pageContext, new FakeLocalScope());
        for (int i = 1; i <= 3; i++) {
            v.put("TOTAL", (Integer) v.get("TOTAL") + i);
        }
        cfutils2ecfm7654321.run(pageContext);
        pageContext.out(v.get("GREETING") + " " + v.get("TOTAL"));
        return null;
    }
}
