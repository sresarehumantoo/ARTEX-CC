package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRedactionKeyPersistedAndSeparate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	key, err := RedactionKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 32 {
		t.Fatalf("key length %d, want 32", len(key))
	}
	info, err := os.Stat(filepath.Join(dir, RedactionKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("key file mode %o, want 600", perm)
	}
	again, err := RedactionKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key, again) {
		t.Error("key changed across loads")
	}
	label, err := OwnerLabelKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(key, label) {
		t.Error("redaction key equals owner label key")
	}
}

func TestRedactionKeyRejectsCorruptFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, RedactionKeyFile), []byte("abcd\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RedactionKey(dir); err == nil {
		t.Error("corrupt key file accepted")
	}
}
