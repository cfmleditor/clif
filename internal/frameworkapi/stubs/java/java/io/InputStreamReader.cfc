// Stub for java.io.InputStreamReader
component {
	java.io.InputStreamReader function init(required any inStream, any charset) {}
	string function getEncoding() {}
	numeric function read(any cbuf, numeric offset, numeric length) {}
	boolean function ready() {}
	void function close() {}
}
