import java.util.*;

// Test fixture for internal/cfdebug: plays www/lib/utils.cfm, which
// index.cfm includes. Static, so the debugger must find the page context in
// its argument rather than in "this".
public class cfutils2ecfm7654321 {
    static void run(FakePageContext pc) { Map<String, Object> v = pc.SymTab_findBuiltinScope("VARIABLES");
        v.put("SHOUT", ((String) v.get("GREETING")).toUpperCase());
        v.put("LEN", ((String) v.get("SHOUT")).length());
        try { throw new IllegalStateException("boom " + v.get("LEN")); } catch (IllegalStateException e) { v.put("CAUGHT", e.getMessage()); }
    }
}
