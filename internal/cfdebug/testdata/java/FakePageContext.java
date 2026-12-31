import java.util.*;

// Test fixture for internal/cfdebug: the part of ColdFusion's page context
// the debugger relies on, SymTab_findBuiltinScope, which returns a scope as
// a java.util.Map (or null when the scope does not exist here).
public class FakePageContext {
    private final Map<String, Map<String, Object>> scopes = new HashMap<>();

    void begin(int req) {
        scopes.clear();
        scope("URL").put("ID", String.valueOf(req));
        scope("CGI").put("SCRIPT_NAME", "/index.cfm");
        scope("REQUEST").put("Q", FakeQueryTable.fill(new FakeQueryTable.Current(), 0));
        scope("REQUEST").put("LOOPED", FakeQueryTable.fill(new FakeQueryTable.Current(), 2));
        scope("REQUEST").put("Q10", FakeQueryTable.fill(new FakeQueryTable.V10(), 0));
    }

    private Map<String, Object> scope(String name) {
        return scopes.computeIfAbsent(name, k -> new LinkedHashMap<>());
    }

    public Map<String, Object> SymTab_findBuiltinScope(String name) {
        String n = name.toUpperCase();
        if (!Arrays.asList("VARIABLES", "URL", "FORM", "CGI", "REQUEST").contains(n)) {
            return null;
        }
        return scope(n);
    }

    void out(String s) {
    }

    static Map<String, Object> struct(Object... kv) {
        Map<String, Object> m = new LinkedHashMap<>();
        for (int i = 0; i + 1 < kv.length; i += 2) {
            m.put((String) kv[i], kv[i + 1]);
        }
        return m;
    }

    static List<Object> array(Object... xs) {
        return new ArrayList<>(Arrays.asList(xs));
    }
}
