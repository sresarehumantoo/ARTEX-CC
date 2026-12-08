package redact

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/SREsAreHumanToo/ARTEX-CC/config"
)

// Hash returns the HMAC-SHA256 of data truncated to 128 bits (16 bytes),
// hex-encoded. The output matches the rewrite fingerprint format: 32 hex
// characters, stable for a given key and input.
func Hash(key, data []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// ParseKey validates a hex-encoded 32-byte key from the ARTEX_REDACTION_KEY
// environment variable.
func ParseKey(hexKey string) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(hexKey))
	if err != nil {
		return nil, fmt.Errorf("ARTEX_REDACTION_KEY: invalid hex: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("ARTEX_REDACTION_KEY: expected 32 bytes (64 hex chars), got %d bytes", len(key))
	}
	return key, nil
}

// LoadKey resolves the redaction key. It checks ARTEX_REDACTION_KEY first; when
// unset it falls back to the auto-generated file in dataDir.
func LoadKey(dataDir string) ([]byte, error) {
	if v := os.Getenv("ARTEX_REDACTION_KEY"); v != "" {
		return ParseKey(v)
	}
	return config.RedactionKey(dataDir)
}
