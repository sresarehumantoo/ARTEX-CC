package config

// RedactionKeyFile is the name of the redaction HMAC key inside the data
// directory. It is separate from the other keys so the redaction hash cannot
// be correlated with identity tokens, claim labels or audit digests.
const RedactionKeyFile = "redaction.key"

// RedactionKey returns the key for the redaction HMAC hash, creating it on
// the first call.
func RedactionKey(dataDir string) ([]byte, error) {
	return loadOrCreateKey(dataDir, RedactionKeyFile)
}
