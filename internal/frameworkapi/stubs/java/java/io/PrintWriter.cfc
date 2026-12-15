// Stub for java.io.PrintWriter
component {
	java.io.PrintWriter function init(required any out, boolean autoFlush) {}
	void function print(required any x) {}
	void function println(any x) {}
	java.io.PrintWriter function printf(required string format, any args) {}
	java.io.PrintWriter function format(required string format, any args) {}
	void function write(required any s, numeric off, numeric len) {}
	boolean function checkError() {}
	void function flush() {}
	void function close() {}
}
