import java.util.*;

// Test fixture for internal/cfdebug: plays coldfusion.runtime.LocalScope, a
// function's local scope, which the debugger knows by its class's name among
// the function's arguments.
public class FakeLocalScope extends LinkedHashMap<String, Object> {
}
