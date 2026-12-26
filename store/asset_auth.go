package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
)

// authTables are the tables with logins, and what names a row's engagement.
var authTables = []struct{ name, task string }{{"assets", "task_id"}, {"asset_set_aside", "0"}}

// assetAuthPlace binds the logins of an asset to its row and engagement.
func assetAuthPlace(taskID, assetID int64) string {
	return authPlace("assets", taskID, assetID)
}

func authPlace(table string, taskID, id int64) string {
	return secretPlace(table, "auth", strconv.FormatInt(taskID, 10), strconv.FormatInt(id, 10))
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

// BackfillAssetAuth encrypts the asset logins stored in plaintext, which
// versions before migration 0021 always did. It runs once per database, at the
// first start with a key; RekeyAssetAuth covers what is stored without one later.
func (s *Store) BackfillAssetAuth(ctx context.Context) error {
	if s.credentialKeys.Current == nil {
		return nil
	}
	return runBackfill(ctx, s.DB, assetAuthBackfill, s.backfillAssetAuth)
}

func (s *Store) backfillAssetAuth(ctx context.Context, tx *sql.Tx) error {
	const batch = 1000
	encrypted := 0
	for _, table := range authTables {
		for after := int64(0); ; {
			rows, err := tx.QueryContext(ctx, `
				SELECT id, `+table.task+`, auth FROM `+table.name+`
				WHERE id > $1 AND EXISTS (SELECT 1 FROM unnest(auth) e WHERE e NOT LIKE 'enc:%')
				ORDER BY id LIMIT $2 FOR UPDATE`, after, batch)
			if err != nil {
				return err
			}
			var ids []int64
			var sealed []string
			for rows.Next() {
				var id, taskID int64
				var auth stringArray
				if err := rows.Scan(&id, &taskID, &auth); err != nil {
					rows.Close()
					return err
				}
				var res RekeyResult
				if auth, err = s.rekeyAuth(auth, authPlace(table.name, taskID, id), &res); err != nil {
					rows.Close()
					return err
				}
				value, _ := auth.Value()
				ids, sealed = append(ids, id), append(sealed, value.(string))
				encrypted += res.Plaintext
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			after = ids[len(ids)-1]
			if _, err := tx.ExecContext(ctx, `
				UPDATE `+table.name+` t SET auth = v.auth::text[]
				FROM unnest($1::bigint[], $2::text[]) v(id, auth) WHERE t.id = v.id`, ids, sealed); err != nil {
				return err
			}
		}
	}
	if encrypted > 0 {
		slog.Info("encrypted the asset logins stored in plaintext", "logins", encrypted)
	}
	return nil
}

// rekeyAuth encrypts the logins of a row with the current key and counts how
// it found them. One it cannot decrypt stays as it is and goes to res.Problems.
func (s *Store) rekeyAuth(auth []string, place string, res *RekeyResult) (stringArray, error) {
	out := make(stringArray, len(auth))
	for i, stored := range auth {
		login, state, err := s.credentialKeys.Open(stored, place)
		if err != nil {
			res.Problems = append(res.Problems, err.Error())
			out[i] = stored
			continue
		}
		res.Count(state)
		if state == SecretCurrent {
			out[i] = stored
			continue
		}
		if out[i], err = s.credentialKeys.Seal(login, place); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RekeyAssetAuth does for the logins of assets what RekeyCredentials does for
// passwords, those that were set aside included.
func (s *Store) RekeyAssetAuth(ctx context.Context, dryRun bool) (RekeyResult, error) {
	var res RekeyResult
	for _, table := range authTables {
		for after := int64(0); ; {
			var err error
			if after, err = s.rekeyNextAuth(ctx, table.name, table.task, after, dryRun, &res); errors.Is(err, sql.ErrNoRows) {
				break
			} else if err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

func (s *Store) rekeyNextAuth(ctx context.Context, table, task string, after int64, dryRun bool, res *RekeyResult) (int64, error) {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck
	query := `SELECT id, ` + task + `, auth FROM ` + table + ` WHERE id > $1 AND auth <> '{}' ORDER BY id LIMIT 1`
	if !dryRun {
		query += ` FOR UPDATE`
	}
	var id, taskID int64
	var auth stringArray
	if err := tx.QueryRowContext(ctx, query, after).Scan(&id, &taskID, &auth); err != nil {
		return 0, err
	}
	var row RekeyResult
	sealed, err := s.rekeyAuth(auth, authPlace(table, taskID, id), &row)
	if err != nil {
		return 0, err
	}
	if !dryRun && !slices.Equal(sealed, auth) {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET auth = $2::text[] WHERE id = $1`, id, sealed); err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}
	res.Current += row.Current
	res.PreviousKey += row.PreviousKey
	res.OldFormat += row.OldFormat
	res.Plaintext += row.Plaintext
	where := fmt.Sprintf("asset %d (engagement %d)", id, taskID)
	if table == "asset_set_aside" {
		where = fmt.Sprintf("set-aside asset %d", id)
	}
	for _, p := range row.Problems {
		res.Problems = append(res.Problems, "login of "+where+": "+p)
	}
	return id, nil
}
