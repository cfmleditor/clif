// Stub for javax.mail.internet.InternetAddress
component {
	javax.mail.internet.InternetAddress function init(string address, string personal, string charset) {}
	array function parse(required string addresslist, boolean strict) {}
	string function getAddress() {}
	void function setAddress(required string address) {}
	string function getPersonal() {}
	void function setPersonal(required string name, string charset) {}
	void function validate() {}
	string function toString() {}
}
