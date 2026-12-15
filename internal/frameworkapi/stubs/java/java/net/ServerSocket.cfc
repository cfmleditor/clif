// Stub for java.net.ServerSocket
component {
	java.net.ServerSocket function init(numeric port, numeric backlog, any bindAddr) {}
	void function bind(required any endpoint, numeric backlog) {}
	java.net.Socket function accept() {}
	java.net.InetAddress function getInetAddress() {}
	numeric function getLocalPort() {}
	void function setSoTimeout(required numeric timeout) {}
	numeric function getSoTimeout() {}
	void function setReuseAddress(required boolean on) {}
	boolean function isBound() {}
	boolean function isClosed() {}
	void function close() {}
}
