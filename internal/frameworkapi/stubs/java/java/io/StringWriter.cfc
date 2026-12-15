// Stub for java.io.StringWriter
component {
	java.io.StringWriter function init(numeric initialSize) {}
	void function write(required any str, numeric off, numeric len) {}
	java.io.StringWriter function append(required any csq, numeric start, numeric end) {}
	java.lang.StringBuffer function getBuffer() {}
	string function toString() {}
	void function flush() {}
	void function close() {}
}
