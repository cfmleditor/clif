// Stub for org.mindrot.jbcrypt.BCrypt
component {
	string function gensalt(numeric log_rounds, any random) {}
	string function hashpw(required string password, required string salt) {}
	boolean function checkpw(required string plaintext, required string hashed) {}
}
