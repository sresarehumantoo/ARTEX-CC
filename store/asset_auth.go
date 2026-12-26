package store

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
)

// assetAuthPlace binds the logins of an asset to its row and engagement.
func assetAuthPlace(taskID, assetID int64) string {
	return secretPlace("assets", "auth", strconv.FormatInt(taskID, 10), strconv.FormatInt(assetID, 10))
}

// splitAssetAuth takes auth out of an asset's extra, one JSON text per login,
// as extra is stored and searched in plaintext.
func splitAssetAuth(extra json.RawMessage) (json.RawMessage, []string, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(extra, &m) != nil || m["auth"] == nil && m["auth_error"] == nil {
		return extra, nil, nil
	}
	raw := m["auth"]
	delete(m, "auth")
	// What an export says of a login it could not decrypt.
	delete(m, "auth_error")
	rest, err := json.Marshal(m)
	if err != nil {
		return nil, nil, err
	}
	var logins []json.RawMessage
	if json.Unmarshal(raw, &logins) != nil && raw != nil {
		logins = []json.RawMessage{raw}
	}
	var auth []string
	for _, l := range logins {
		if c := canonicalJSON(string(l)); c != "null" {
			auth = append(auth, c)
		}
	}
	return rest, auth, nil
}

// canonicalJSON gives equal logins equal text: PostgreSQL wrote the ones the
// migration moved with other spacing and key order.
func canonicalJSON(s string) string {
	d := json.NewDecoder(bytes.NewReader([]byte(s)))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return s
	}
	out, err := json.Marshal(v)
	if err != nil {
		return s
	}
	return string(out)
}

// addAssetAuth puts the logins the asset does not have yet after those it has.
// tx has just written the row, which keeps it locked. A stored login that
// cannot be decrypted stays as it is.
func (s *Store) addAssetAuth(tx *sql.Tx, taskID, assetID int64, auth []string) error {
	if len(auth) == 0 {
		return nil
	}
	var stored stringArray
	if err := tx.QueryRow(`SELECT auth FROM assets WHERE id = $1`, assetID).Scan(&stored); err != nil {
		return err
	}
	place := assetAuthPlace(taskID, assetID)
	var known []string
	for _, e := range stored {
		if plain, _, err := s.credentialKeys.Open(e, place); err == nil {
			known = append(known, canonicalJSON(plain))
		}
	}
	var added stringArray
	for _, login := range auth {
		if slices.Contains(known, login) {
			continue
		}
		known = append(known, login)
		sealed, err := s.credentialKeys.Seal(login, place)
		if err != nil {
			return fmt.Errorf("encrypt login: %w", err)
		}
		added = append(added, sealed)
	}
	if len(added) == 0 {
		return nil
	}
	_, err := tx.Exec(`UPDATE assets SET auth = auth || $2::text[] WHERE id = $1`, assetID, added)
	return err
}

// putAssetAuth sets auth in data to the logins of the asset, and auth_error
// when some cannot be decrypted.
func (s *Store) putAssetAuth(data map[string]any, taskID, assetID int64, stored []string) {
	var logins []any
	var failed error
	unreadable := 0
	for _, e := range stored {
		plain, _, err := s.credentialKeys.Open(e, assetAuthPlace(taskID, assetID))
		if err != nil {
			unreadable++
			failed = err
			continue
		}
		var v any
		if json.Unmarshal([]byte(plain), &v) == nil {
			logins = append(logins, v)
		}
	}
	if len(logins) > 0 {
		data["auth"] = logins
	}
	if failed != nil {
		data["auth_error"] = fmt.Sprintf("%d of %d logins %s", unreadable, len(stored), undecryptable(failed))
	}
}
