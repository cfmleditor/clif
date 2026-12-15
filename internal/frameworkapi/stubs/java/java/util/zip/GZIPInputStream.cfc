// Stub for java.util.zip.GZIPInputStream
component extends="java.io.InputStream" {
	java.util.zip.GZIPInputStream function init(required any inStream, numeric size) {}
	numeric function read(any buf, numeric off, numeric len) {}
	void function close() {}
}
