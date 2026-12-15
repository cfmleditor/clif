// Stub for java.io.OutputStreamWriter
component {
	java.io.OutputStreamWriter function init(required any outStream, any charset) {}
	string function getEncoding() {}
	void function write(required any data, numeric off, numeric len) {}
	void function flush() {}
	void function close() {}
}
