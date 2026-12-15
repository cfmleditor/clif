// Stub for java.net.URLConnection
component {
	void function connect() {}
	void function setConnectTimeout(required numeric timeout) {}
	numeric function getConnectTimeout() {}
	void function setReadTimeout(required numeric timeout) {}
	numeric function getReadTimeout() {}
	void function setDoInput(required boolean doinput) {}
	void function setDoOutput(required boolean dooutput) {}
	void function setUseCaches(required boolean usecaches) {}
	void function setRequestProperty(required string key, required string value) {}
	void function addRequestProperty(required string key, required string value) {}
	string function getRequestProperty(required string key) {}
	string function getHeaderField(required any nameOrIndex) {}
	struct function getHeaderFields() {}
	string function getContentType() {}
	string function getContentEncoding() {}
	numeric function getContentLength() {}
	numeric function getContentLengthLong() {}
	java.io.InputStream function getInputStream() {}
	java.io.OutputStream function getOutputStream() {}
	java.net.URL function getURL() {}
}
