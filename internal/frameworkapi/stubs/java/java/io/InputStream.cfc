// Stub for java.io.InputStream
component {
	numeric function read(any b, numeric off, numeric len) {}
	any function readAllBytes() {}
	any function readNBytes(required any lenOrBuf, numeric off, numeric len) {}
	numeric function skip(required numeric n) {}
	numeric function available() {}
	void function mark(required numeric readlimit) {}
	void function reset() {}
	boolean function markSupported() {}
	numeric function transferTo(required any out) {}
	void function close() {}
}
