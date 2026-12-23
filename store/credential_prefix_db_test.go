package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func credentialsByUser(t *testing.T, s *Store, taskID int64) map[string]tools.Credential {
	t.Helper()
	creds, err := s.ListCredentials(context.Background(), taskID)
	if err != nil {
		t.Fatalf("ListCredentials: %v", err)
	}
	out := map[string]tools.Credential{}
	for _, c := range creds {
		out[c.Username] = c
	}
	return out
}

func TestEncPrefixedPasswordsFromEveryWriterDB(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	key := make([]byte, 32)
	noKey := &Store{DB: db.DB}
	withKey := &Store{DB: db.DB, credentialKey: key}
	host := fmt.Sprintf("enc-prefix-%d.example.com", os.Getpid())
	hexLike := "enc:" + strings.Repeat("ab", 40)

	for name, writer := range map[string]*Store{"no key": noKey, "key": withKey} {
		taskID, _, err := writer.ImportEngagementData(ctx, &tools.EngagementExport{
			Version: 1,
			Goal:    "enc prefix",
			Assets: []map[string]any{
				{"id": float64(1), "type": "endpoint", "url": "https://url:enc:Fr0mUrl!@" + host + "/", "method": "GET"},
			},
			Credentials: []map[string]any{
				{"domain": host, "username": "imported", "password": "enc:Imp0rted!", "source": "agent"},
			},
		})
		if err != nil {
			t.Fatalf("%s: ImportEngagementData: %v", name, err)
		}
		for user, password := range map[string]string{"saved": "enc:S4ved!", "hex": hexLike, "escaped": "enc:plain:x"} {
			if _, err := writer.SaveCredential(ctx, taskID, tools.CredentialInput{Domain: host, Username: user, Password: password}); err != nil {
				t.Fatalf("%s: SaveCredential: %v", name, err)
			}
		}

		// Rows written without a key stay readable once one is set.
		got := credentialsByUser(t, withKey, taskID)
		for user, want := range map[string]string{
			"url": "enc:Fr0mUrl!", "imported": "enc:Imp0rted!", "saved": "enc:S4ved!", "hex": hexLike, "escaped": "enc:plain:x",
		} {
			if got[user].Password != want || got[user].PasswordError != "" {
				t.Errorf("%s: %s = %+v, want password %q", name, user, got[user], want)
			}
		}
		passwords, unreadable, err := withKey.CredentialPasswords(ctx, taskID)
		if err != nil || len(passwords) != 5 || unreadable != 0 {
			t.Errorf("%s: CredentialPasswords = %q, %d, %v, want all 5", name, passwords, unreadable, err)
		}
	}
}

func TestSuppliedCiphertextIsNeverDecryptedDB(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	key := make([]byte, 32)
	withKey := &Store{DB: db.DB, credentialKey: key}
	host := fmt.Sprintf("supplied-ciphertext-%d.example.com", os.Getpid())
	const secret = "sk-ant-api03-other-secret"
	sealed, err := SealSecret(key, secret)
	if err != nil {
		t.Fatal(err)
	}

	for name, writer := range map[string]*Store{"no key": {DB: db.DB}, "key": withKey} {
		taskID, _, err := writer.ImportEngagementData(ctx, &tools.EngagementExport{
			Version: 1,
			Goal:    "supplied ciphertext",
			Assets: []map[string]any{
				{"id": float64(1), "type": "endpoint", "url": "https://url:" + sealed + "@" + host + "/", "method": "GET"},
			},
			Credentials: []map[string]any{
				{"domain": host, "username": "password", "password": sealed, "source": "agent"},
				{"domain": host, "username": "encrypted_password", "encrypted_password": sealed, "source": "agent"},
				{"domain": host, "username": "stored", "password": "St0red-first!", "source": "agent"},
				{"domain": host, "username": "stored", "encrypted_password": sealed, "source": "agent"},
			},
		})
		if err != nil {
			t.Fatalf("%s: ImportEngagementData: %v", name, err)
		}
		if _, err := writer.SaveCredential(ctx, taskID, tools.CredentialInput{Domain: host, Username: "saved", Password: sealed}); err != nil {
			t.Fatalf("%s: SaveCredential: %v", name, err)
		}

		check := func(step string, taskID int64) {
			got := credentialsByUser(t, withKey, taskID)
			for user, want := range map[string]string{
				"url": sealed, "password": sealed, "encrypted_password": "", "stored": "St0red-first!", "saved": sealed,
			} {
				if c, ok := got[user]; !ok || c.Password != want || c.PasswordError != "" {
					t.Errorf("%s, %s: %s = %+v, want password %q", name, step, user, c, want)
				}
			}
			passwords, _, err := withKey.CredentialPasswords(ctx, taskID)
			if err != nil || slices.Contains(passwords, secret) {
				t.Errorf("%s, %s: CredentialPasswords = %q, %v", name, step, passwords, err)
			}
		}
		check("saved", taskID)

		export, err := withKey.ExportEngagementData(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(export)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), secret) {
			t.Errorf("%s: export holds the decrypted secret: %s", name, raw)
		}
		var bundle tools.EngagementExport
		if err := json.Unmarshal(raw, &bundle); err != nil {
			t.Fatal(err)
		}
		again, _, err := withKey.ImportEngagementData(ctx, &bundle)
		if err != nil {
			t.Fatal(err)
		}
		check("exported and imported", again)
	}
}

func TestExportMarksUndecryptablePasswordsDB(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	withKey := &Store{DB: db.DB, credentialKey: make([]byte, 32)}
	host := fmt.Sprintf("undecryptable-%d.example.com", os.Getpid())
	taskID, _, err := withKey.ImportEngagementData(ctx, &tools.EngagementExport{
		Version:     1,
		Goal:        "undecryptable",
		Credentials: []map[string]any{{"domain": host, "username": "sealed", "password": "S3cret-value", "source": "agent"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, reader := range map[string]*Store{
		"no key": {DB: db.DB}, "other key": {DB: db.DB, credentialKey: []byte(strings.Repeat("k", 32))},
	} {
		export, err := reader.ExportEngagementData(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		c := export.Credentials[0]
		if _, ok := c["password"]; ok || c["password_error"] == nil {
			t.Errorf("%s: exported credential = %v, want password_error and no password", name, c)
		}
		if raw, _ := json.Marshal(export); strings.Contains(string(raw), "enc:") {
			t.Errorf("%s: export holds ciphertext: %s", name, raw)
		}
	}
}
