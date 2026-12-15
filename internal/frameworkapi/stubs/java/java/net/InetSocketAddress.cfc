// Stub for java.net.InetSocketAddress
component {
	java.net.InetSocketAddress function init(required any addrOrPort, numeric port) {}
	java.net.InetSocketAddress function createUnresolved(required string host, required numeric port) {}
	java.net.InetAddress function getAddress() {}
	string function getHostName() {}
	string function getHostString() {}
	numeric function getPort() {}
	boolean function isUnresolved() {}
}
