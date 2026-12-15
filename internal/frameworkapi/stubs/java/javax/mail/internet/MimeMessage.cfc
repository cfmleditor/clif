// Stub for javax.mail.internet.MimeMessage
component {
	javax.mail.internet.MimeMessage function init(required any sessionOrSource, any is) {}
	void function setFrom(any address) {}
	void function setRecipient(required any type, required any address) {}
	void function setRecipients(required any type, required any addresses) {}
	void function addRecipient(required any type, required any address) {}
	void function addRecipients(required any type, required any addresses) {}
	void function setReplyTo(required array addresses) {}
	void function setSubject(required string subject, string charset) {}
	string function getSubject() {}
	void function setText(required string text, string charset, string subtype) {}
	void function setContent(required any content, string type) {}
	any function getContent() {}
	string function getContentType() {}
	void function setHeader(required string name, required string value) {}
	void function addHeader(required string name, required string value) {}
	array function getHeader(required string name) {}
	void function setSentDate(required any d) {}
	java.util.Date function getSentDate() {}
	string function getMessageID() {}
	void function saveChanges() {}
	void function writeTo(required any os) {}
}
