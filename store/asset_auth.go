package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
)

// authTables are the tables with logins, and what names a row's engagement.
var authTables = []authTable{{"assets", "task_id"}, {"asset_set_aside", "0"}}

type authTable struct{ name, task string }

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
	if err := holdEngagements(ctx, tx); err != nil {
		return err
	}
	var res RekeyResult
	for _, table := range authTables {
		for after := int64(0); after >= 0; {
			var err error
			if after, err = s.rekeyAuthBatch(ctx, tx, table, after, true, false, &res); err != nil {
				return err
			}
		}
	}
	if res.Plaintext > 0 {
		slog.Info("encrypted the asset logins stored in plaintext", "logins", res.Plaintext)
	}
	return nil
}

// RekeyAssetAuth does for the logins of assets, those that were set aside
// included, what RekeyCredentials does for passwords, one batch and transaction
// at a time.
func (s *Store) RekeyAssetAuth(ctx context.Context, dryRun bool) (RekeyResult, error) {
	var res RekeyResult
	for _, table := range authTables {
		for after := int64(0); after >= 0; {
			var err error
			if after, err = s.rekeyAuthTx(ctx, table, after, dryRun, &res); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

func (s *Store) rekeyAuthTx(ctx context.Context, table authTable, after int64, dryRun bool, res *RekeyResult) (int64, error) {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck
	if !dryRun {
		if err := holdEngagements(ctx, tx); err != nil {
			return 0, err
		}
	}
	batch := *res
	batch.Problems = slices.Clone(res.Problems)
	last, err := s.rekeyAuthBatch(ctx, tx, table, after, false, dryRun, &batch)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	*res = batch
	return last, nil
}

// holdEngagements makes deletes of engagements wait for tx, which is about to
// lock many assets: a delete locks them in another order.
func holdEngagements(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `SELECT id FROM tasks ORDER BY id FOR KEY SHARE`)
	return err
}

const authBatch = 1000

// rekeyAuthBatch encrypts the logins of the next rows after an id with the
// current key, only those of rows with a plaintext one if asked to, and counts
// in res how it found them. One it cannot decrypt stays as it is and goes to
// res.Problems. It returns the last id it read, or -1 when there are no more.
func (s *Store) rekeyAuthBatch(ctx context.Context, tx *sql.Tx, table authTable, after int64, plaintextOnly, dryRun bool, res *RekeyResult) (int64, error) {
	query := `SELECT id, ` + table.task + `, auth FROM ` + table.name + ` WHERE id > $1 AND auth <> '{}'`
	if plaintextOnly {
		query += ` AND EXISTS (SELECT 1 FROM unnest(auth) e WHERE e NOT LIKE 'enc:%')`
	}
	query += ` ORDER BY id LIMIT $2`
	if !dryRun {
		query += ` FOR UPDATE`
	}
	rows, err := tx.QueryContext(ctx, query, after, authBatch)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	last := int64(-1)
	var ids []int64
	var values []string
	for rows.Next() {
		var taskID int64
		var auth stringArray
		if err := rows.Scan(&last, &taskID, &auth); err != nil {
			return 0, err
		}
		place := authPlace(table.name, taskID, last)
		changed := false
		for i, stored := range auth {
			login, state, err := s.credentialKeys.Open(stored, place)
			if err != nil {
				where := fmt.Sprintf("asset %d (engagement %d)", last, taskID)
				if table.name == "asset_set_aside" {
					where = fmt.Sprintf("set-aside asset %d", last)
				}
				res.Problems = append(res.Problems, "login of "+where+": "+err.Error())
				continue
			}
			res.Count(state)
			if state == SecretCurrent || dryRun {
				continue
			}
			if auth[i], err = s.credentialKeys.Seal(login, place); err != nil {
				return 0, err
			}
			changed = true
		}
		if changed {
			value, err := auth.Value()
			if err != nil {
				return 0, err
			}
			ids, values = append(ids, last), append(values, value.(string))
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE `+table.name+` t SET auth = v.auth::text[]
			FROM unnest($1::bigint[], $2::text[]) v(id, auth) WHERE t.id = v.id`, ids, values); err != nil {
			return 0, err
		}
	}
	return last, nil
}
