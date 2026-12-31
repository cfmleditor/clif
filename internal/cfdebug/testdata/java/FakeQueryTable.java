import java.util.*;

// Test fixture for internal/cfdebug: the parts of ColdFusion's query class,
// coldfusion.sql.QueryTable, the debugger reads. The rows are in list, except
// in the ColdFusion 10 class (V10), which has rowVector instead.
abstract class FakeQueryTable {
    protected String[] col_names;
    protected int row_count;
    private int cursor;

    static class Row {
        Object[] rowData;

        Row(Object... cells) {
            rowData = cells;
        }
    }

    static class Current extends FakeQueryTable {
        private final List<Row> list = new ArrayList<>();

        void add(Object... cells) {
            list.add(new Row(cells));
            row_count++;
        }
    }

    static class V10 extends FakeQueryTable {
        private final Vector<Row> rowVector = new Vector<>();

        void add(Object... cells) {
            rowVector.add(new Row(cells));
            row_count++;
        }
    }

    abstract void add(Object... cells);

    // java.sql.ResultSet's: 0 when no loop is on a row.
    public int getRow() {
        return cursor;
    }

    static FakeQueryTable fill(FakeQueryTable q, int cursor) {
        q.col_names = new String[] {"id", "name", "tags"};
        q.add(7, "Ada", FakePageContext.array("x", "y"));
        q.add(8, "Bob", null);
        q.add(9, "Cy", FakePageContext.struct("K", "v"));
        q.cursor = cursor;
        return q;
    }
}
