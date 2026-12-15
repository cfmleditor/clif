// Stub for javax.mail.Transport
component {
	void function send(required any msg, array addresses) {}
	void function connect(string host, numeric port, string user, string password) {}
	void function sendMessage(required any msg, required array addresses) {}
	boolean function isConnected() {}
	void function close() {}
}
