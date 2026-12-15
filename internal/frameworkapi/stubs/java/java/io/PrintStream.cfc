// Stub for java.io.PrintStream
component extends="java.io.OutputStream" {
	java.io.PrintStream function init(required any out, boolean autoFlush, any encoding) {}
	void function print(required any x) {}
	void function println(any x) {}
	java.io.PrintStream function printf(required string format, any args) {}
	java.io.PrintStream function format(required string format, any args) {}
	java.io.PrintStream function append(required any csq, numeric start, numeric end) {}
	boolean function checkError() {}
	void function flush() {}
	void function close() {}
}
