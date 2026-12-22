package redact

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/config"
)

func TestHashStableOutput(t *testing.T) {
	t.Parallel()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	a := Hash(key, []byte("secret-value"))
	b := Hash(key, []byte("secret-value"))
	if a != b {
		t.Errorf("same key and input produced different hashes: %s vs %s", a, b)
	}
}

func TestHashLength(t *testing.T) {
	t.Parallel()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	h := Hash(key, []byte("data"))
	if len(h) != 32 {
		t.Errorf("hash length %d, want 32 hex chars (128 bits)", len(h))
	}
	if _, err := hex.DecodeString(h); err != nil {
		t.Errorf("hash is not valid hex: %v", err)
	}
}

func TestHashDifferentKeys(t *testing.T) {
	t.Parallel()
	key1 := make([]byte, 32)
	key2 := make([]byte, 32)
	if _, err := rand.Read(key1); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(key2); err != nil {
		t.Fatal(err)
	}
	h1 := Hash(key1, []byte("same-input"))
	h2 := Hash(key2, []byte("same-input"))
	if h1 == h2 {
		t.Error("different keys produced the same hash")
	}
}

func TestHashDifferentInputs(t *testing.T) {
	t.Parallel()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	h1 := Hash(key, []byte("input-a"))
	h2 := Hash(key, []byte("input-b"))
	if h1 == h2 {
		t.Error("different inputs produced the same hash")
	}
}

func TestParseKeyValid(t *testing.T) {
	t.Parallel()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	key, err := ParseKey(hex.EncodeToString(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 32 {
		t.Errorf("key length %d, want 32", len(key))
	}
}

func TestParseKeyInvalidHex(t *testing.T) {
	t.Parallel()
	_, err := ParseKey("not-valid-hex")
	if err == nil {
		t.Error("accepted invalid hex")
	}
}

func TestParseKeyWrongLength(t *testing.T) {
	t.Parallel()
	_, err := ParseKey(hex.EncodeToString(make([]byte, 16)))
	if err == nil {
		t.Error("accepted 16-byte key")
	}
}

func TestParseKeyEmpty(t *testing.T) {
	t.Parallel()
	_, err := ParseKey("")
	if err == nil {
		t.Error("accepted empty key")
	}
}

func TestParseKeyWhitespace(t *testing.T) {
	t.Parallel()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	key, err := ParseKey("  " + hex.EncodeToString(raw) + "\n")
	if err != nil {
		t.Fatalf("rejected key with surrounding whitespace: %v", err)
	}
	if len(key) != 32 {
		t.Errorf("key length %d, want 32", len(key))
	}
}

func TestLoadKeyFromEnv(t *testing.T) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	hexKey := hex.EncodeToString(raw)
	t.Setenv("ARTEX_REDACTION_KEY", hexKey)
	key, err := LoadKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(key) != hexKey {
		t.Error("LoadKey did not return the env var key")
	}
}

func TestLoadKeyFromFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARTEX_REDACTION_KEY", "")
	key1, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(key1) != 32 {
		t.Fatalf("key length %d, want 32", len(key1))
	}
	if _, err := os.Stat(filepath.Join(dir, config.RedactionKeyFile)); err != nil {
		t.Fatalf("key file not created: %v", err)
	}
	key2, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(key1) != hex.EncodeToString(key2) {
		t.Error("file-based key not stable across loads")
	}
}

func TestLoadKeyEnvTakesPrecedence(t *testing.T) {
	dir := t.TempDir()
	fileKey, err := config.RedactionKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	envRaw := make([]byte, 32)
	if _, err := rand.Read(envRaw); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARTEX_REDACTION_KEY", hex.EncodeToString(envRaw))
	key, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(key) == hex.EncodeToString(fileKey) {
		t.Error("env var did not take precedence over file")
	}
	if hex.EncodeToString(key) != hex.EncodeToString(envRaw) {
		t.Error("LoadKey did not return the env var key")
	}
}

func TestLoadKeyInvalidEnv(t *testing.T) {
	t.Setenv("ARTEX_REDACTION_KEY", "not-hex")
	_, err := LoadKey(t.TempDir())
	if err == nil {
		t.Error("accepted invalid env var")
	}
}
