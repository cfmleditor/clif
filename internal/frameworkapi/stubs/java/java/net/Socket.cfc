// Stub for java.net.Socket
component {
	java.net.Socket function init(any host, numeric port) {}
	void function connect(required any endpoint, numeric timeout) {}
	void function bind(required any bindpoint) {}
	java.io.InputStream function getInputStream() {}
	java.io.OutputStream function getOutputStream() {}
	java.net.InetAddress function getInetAddress() {}
	java.net.InetAddress function getLocalAddress() {}
	numeric function getPort() {}
	numeric function getLocalPort() {}
	void function setSoTimeout(required numeric timeout) {}
	numeric function getSoTimeout() {}
	void function setTcpNoDelay(required boolean on) {}
	void function setKeepAlive(required boolean on) {}
	void function setReuseAddress(required boolean on) {}
	boolean function isConnected() {}
	boolean function isBound() {}
	boolean function isClosed() {}
	void function shutdownInput() {}
	void function shutdownOutput() {}
	void function close() {}
}
