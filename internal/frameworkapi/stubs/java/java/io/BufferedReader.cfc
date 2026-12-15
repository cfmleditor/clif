// Stub for java.io.BufferedReader
component {
	java.io.BufferedReader function init(required any inReader, numeric sz) {}
	string function readLine() {}
	numeric function read(any cbuf, numeric off, numeric len) {}
	boolean function ready() {}
	boolean function markSupported() {}
	void function mark(required numeric readAheadLimit) {}
	void function reset() {}
	numeric function skip(required numeric n) {}
	any function lines() {}
	void function close() {}
}
