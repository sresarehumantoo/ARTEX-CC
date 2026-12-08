//go:build unix

package traffic

import (
	"bytes"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOpenCreatesCAOwnerOnly(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	dir := t.TempDir()
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	assertMode(t, filepath.Join(dir, "_ca", caKeyName), 0o600)
	assertMode(t, filepath.Join(dir, "_ca", caCertName), 0o644)
	entries, err := os.ReadDir(filepath.Join(dir, "_ca"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("_ca holds %d entries, want the key and the certificate", len(entries))
	}
}

func TestOpenKeepsExistingCA(t *testing.T) {
	dir := t.TempDir()
	certPath, err := CreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "_ca", caKeyName)
	before, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	certBefore, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if tr.CACertPath() != certPath {
		t.Fatalf("CACertPath = %q, want %q", tr.CACertPath(), certPath)
	}
	tr.Close()
	assertMode(t, key, 0o600)
	after, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	certAfter, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) || !bytes.Equal(certBefore, certAfter) {
		t.Fatal("the existing CA was changed")
	}
}

func TestCreateCAConcurrentFirstStarts(t *testing.T) {
	dir := t.TempDir()
	const n = 4
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := CreateCA(dir)
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "_ca"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("_ca holds %v, want the key and the certificate", entries)
	}
	data, err := os.ReadFile(filepath.Join(dir, "_ca", caKeyName))
	if err != nil {
		t.Fatal(err)
	}
	c, err := parseCA(data)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := os.ReadFile(filepath.Join(dir, "_ca", caCertName))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil || !bytes.Equal(block.Bytes, c.RootCert.Raw) {
		t.Fatal("certificate does not match the key")
	}
}

func TestOpenRestoresMissingCACert(t *testing.T) {
	dir := t.TempDir()
	certPath, err := CreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(certPath); err != nil {
		t.Fatal(err)
	}
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	got, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("restored certificate differs from the key's")
	}
}

func TestOpenRefusesUnsafeCAKey(t *testing.T) {
	cases := map[string]func(t *testing.T, ca, outside string){
		"symlink": func(t *testing.T, ca, outside string) {
			if err := os.Symlink(outside, filepath.Join(ca, caKeyName)); err != nil {
				t.Fatal(err)
			}
		},
		"dangling symlink": func(t *testing.T, ca, outside string) {
			if err := os.Remove(outside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(ca, caKeyName)); err != nil {
				t.Fatal(err)
			}
		},
		"hard link": func(t *testing.T, ca, outside string) {
			if err := os.Link(outside, filepath.Join(ca, caKeyName)); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, ca, outside string) {
			if err := os.Mkdir(filepath.Join(ca, caKeyName), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"cert without key": func(t *testing.T, ca, outside string) {
			if err := os.WriteFile(filepath.Join(ca, caCertName), []byte("cert"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			if _, err := CreateCA(src); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(src, "_ca", caKeyName))
			if err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "host-file")
			if err := os.WriteFile(outside, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(outside, 0o644); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "_ca"), 0o755); err != nil {
				t.Fatal(err)
			}
			plant(t, filepath.Join(dir, "_ca"), outside)
			if tr, err := Open(dir, "127.0.0.1:0"); err == nil {
				tr.Close()
				t.Fatal("Open accepted the planted key")
			}
			fi, err := os.Lstat(outside)
			if name == "dangling symlink" {
				if !os.IsNotExist(err) {
					t.Fatalf("symlink target created: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got != 0o644 {
				t.Fatalf("outside file mode = %o, want 644", got)
			}
		})
	}
}

func TestOpenRefusesSymlinkedCADir(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "_ca")); err != nil {
		t.Fatal(err)
	}
	tr, err := Open(dir, "127.0.0.1:0")
	if err == nil {
		tr.Close()
		t.Fatal("Open accepted a symlinked _ca")
	}
	if !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("err = %v", err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files written outside: %v", entries)
	}
}

func TestOpenRefusesSymlinkedTrafficDir(t *testing.T) {
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "traffic")
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	tr, err := Open(dir, "127.0.0.1:0")
	if err == nil {
		tr.Close()
		t.Fatal("Open accepted a symlinked traffic directory")
	}
	if !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("err = %v", err)
	}
	if _, err := CreateCA(dir); err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Fatalf("CreateCA err = %v", err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files written outside: %v", entries)
	}
	assertMode(t, outside, 0o755)
}
