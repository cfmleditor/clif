import java.util.*;

// Test fixture for internal/cfdebug: plays the class ColdFusion compiles one
// function of a component to (models/Widget.cfc, function getName). Its name is
// the component's class and $func plus the function's name, and the function
// runs in runFunction, whose first line is the declaration, where the arguments
// are bound. Lines here are the lines of the CFML they stand for.
public class cfwidget2ecfc1111111$funcGETNAME {
    static Object runFunction(FakePageContext pc, FakeLocalScope local) { local.put("COUNT", 1); local.put("BOX", FakePageContext.struct("A", 1)); Map<String, Object> v = pc.SymTab_findBuiltinScope("VARIABLES");
        v.put("WIDGETNAME", "sprocket"); local.put("BOX", FakePageContext.struct("A", 2));
        String name = (String) v.get("WIDGETNAME");
        return name;
    }
}
