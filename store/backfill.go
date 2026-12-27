package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
	"github.com/jackc/pgx/v5/pgconn"
)

const backfillsTable = `
CREATE TABLE IF NOT EXISTS store_backfills (
    name       TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
`

const (
	assetURLBackfill         = "asset_url_normalize"
	credentialDomainBackfill = "credential_domain_fold"
	fingerprintBackfill      = "finding_fingerprint_asset_ids"
	assetAuthBackfill        = "asset_auth_encrypt"
)

// BackfillAssetURLs rewrites asset URLs stored before they were normalized on
// insert, recording any stripped userinfo as a credential of the asset's task.
// It runs once per database and needs the credential key already set. A URL
// whose normalized form belongs to another asset only has its userinfo
// stripped, and is left as it is when even that collides.
func (s *Store) BackfillAssetURLs(ctx context.Context) error {
	return runBackfill(ctx, s.DB, assetURLBackfill, s.backfillAssetURLs)
}

// BackfillCredentialDomains lowercases stored credential domains in Go, since
// migration 0007 folded only ASCII letters under a C ctype, and merges the rows
// that then collide the same way 0007 does. Stored domains are already
// trimmed and stripped of one trailing dot, and running DomainKey on them
// again would strip a second one. It runs once per database and never
// decrypts a password.
func (s *Store) BackfillCredentialDomains(ctx context.Context) error {
	return runBackfill(ctx, s.DB, credentialDomainBackfill, backfillCredentialDomains)
}

// BackfillFindingFingerprints redoes the fingerprints of the findings whose
// asset ids migration 0021 changed, which it lists in finding_fingerprint_redo
// with the ids they had. The migration cannot do it: a fingerprint takes Go to
// compute. It runs once per database.
func (s *Store) BackfillFindingFingerprints(ctx context.Context) error {
	return runBackfill(ctx, s.DB, fingerprintBackfill, backfillFindingFingerprints)
}

type staleFingerprint struct {
	id, taskID    int64
	vulnclass     string
	old           string
	before, after []int64
	loc           tools.FindingLocation
}

// redo returns the new fingerprint. A merge appends asset ids but leaves the
// fingerprint, which then covers only the first ones. ok is false when none of
// them give the old fingerprint.
func (f staleFingerprint) redo() (fingerprint string, ok bool) {
	for n := 1; n <= len(f.before) && n <= len(f.after); n++ {
		if tools.FindingFingerprint(f.vulnclass, f.before[:n], f.loc) == f.old {
			return tools.FindingFingerprint(f.vulnclass, f.after[:n], f.loc), true
		}
	}
	return "", false
}

func backfillFindingFingerprints(ctx context.Context, tx *sql.Tx) error {
	// Not a change to the finding, so list_changes must not show one.
	if _, err := tx.ExecContext(ctx, `ALTER TABLE findings DISABLE TRIGGER trg_findings_upd`); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT f.id, COALESCE(f.task_id, 0), f.vulnclass, f.fingerprint, r.asset_ids, f.asset_ids, f.method, f.path, f.parameter, f.operation
		FROM finding_fingerprint_redo r JOIN findings f ON f.id = r.finding_id
		WHERE f.fingerprint IS NOT NULL ORDER BY f.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []staleFingerprint
	var dropped []int64
	for rows.Next() {
		var f staleFingerprint
		var before, after []byte
		if err := rows.Scan(&f.id, &f.taskID, &f.vulnclass, &f.old, &before, &after, &f.loc.Method, &f.loc.Path, &f.loc.Parameter, &f.loc.Operation); err != nil {
			return err
		}
		if json.Unmarshal(before, &f.before) != nil || json.Unmarshal(after, &f.after) != nil {
			dropped = append(dropped, f.id)
			continue
		}
		stale = append(stale, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	type key struct {
		taskID int64
		old    string
	}
	redone := map[key]string{}
	var unknown []int64
	fingerprints := make([]string, len(stale))
	for i, f := range stale {
		if fp, ok := f.redo(); ok {
			fingerprints[i], redone[key{f.taskID, f.old}] = fp, fp
		}
	}
	for i, f := range stale {
		if fingerprints[i] != "" {
			continue
		}
		// A merge can also give a finding the fingerprint of the one merged
		// into it, which still has it.
		if fingerprints[i] = redone[key{f.taskID, f.old}]; fingerprints[i] != "" {
			continue
		}
		var unchanged bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM findings WHERE task_id = $1 AND fingerprint = $2
			AND id NOT IN (SELECT finding_id FROM finding_fingerprint_redo))`, f.taskID, f.old).Scan(&unchanged); err != nil {
			return err
		}
		if unchanged {
			fingerprints[i] = f.old
			continue
		}
		fingerprints[i] = tools.FindingFingerprint(f.vulnclass, f.after, f.loc)
		unknown = append(unknown, f.id)
	}
	if len(unknown) > 0 {
		slog.Warn("cannot tell which assets the fingerprints of some findings covered; they now cover all of each finding's",
			"findings", len(unknown), "finding_ids", firstIDs(unknown))
	}
	if len(dropped) > 0 {
		slog.Warn("dropped the fingerprints of findings whose asset ids cannot be read; reporting one of them again is not refused",
			"findings", len(dropped), "finding_ids", firstIDs(dropped))
		if _, err := tx.ExecContext(ctx, `UPDATE findings SET fingerprint = NULL WHERE id = ANY($1)`, dropped); err != nil {
			return err
		}
	}
	for i, f := range stale {
		// Only one live finding may hold a fingerprint, the oldest here.
		if _, err := tx.ExecContext(ctx, `
			UPDATE findings f SET fingerprint = CASE WHEN f.merged_into IS NULL AND NOT f.dismissed AND EXISTS (
				SELECT 1 FROM findings o WHERE o.task_id = f.task_id AND o.fingerprint = $2 AND o.id <> f.id
				  AND o.merged_into IS NULL AND NOT o.dismissed) THEN NULL ELSE NULLIF($2, '') END
			WHERE f.id = $1`, f.id, fingerprints[i]); err != nil {
			return fmt.Errorf("finding %d: %w", f.id, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE finding_fingerprint_redo`); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `ALTER TABLE findings ENABLE TRIGGER trg_findings_upd`)
	return err
}

func firstIDs(ids []int64) string {
	const listed = 50
	return strings.Trim(fmt.Sprint(ids[:min(len(ids), listed)]), "[]")
}

// RunBackfills does what a database needs done in Go after its migrations. The
// credential keys must be set. Each step is a transaction that runs once, and
// none should fail over stored data it cannot use, which would keep every later
// start from running.
func (s *Store) RunBackfills(ctx context.Context) error {
	for _, step := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"credential domains", s.BackfillCredentialDomains},
		{"asset URLs", s.BackfillAssetURLs},
		{"finding fingerprints", s.BackfillFindingFingerprints},
		{"asset logins", s.BackfillAssetAuth},
	} {
		if err := step.run(ctx); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}

func runBackfill(ctx context.Context, db *sql.DB, name string, fn func(context.Context, *sql.Tx) error) error {
	return withSchemaMigrationLock(ctx, db, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, backfillsTable); err != nil {
			return err
		}
		var done bool
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM store_backfills WHERE name = $1)`, name).Scan(&done); err != nil {
			return err
		}
		if done {
			return nil
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() //nolint:errcheck
		if err := fn(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO store_backfills (name) VALUES ($1)`, name); err != nil {
			return err
		}
		return tx.Commit()
	})
}

type assetURLRow struct {
	id     int64
	url    string
	taskID int64
}

func (s *Store) backfillAssetURLs(ctx context.Context, tx *sql.Tx) error {
	if err := holdEngagements(ctx, tx); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, url, task_id
		FROM assets WHERE url IS NOT NULL ORDER BY id FOR UPDATE`)
	if err != nil {
		return err
	}
	var pending []assetURLRow
	for rows.Next() {
		var r assetURLRow
		if err := rows.Scan(&r.id, &r.url, &r.taskID); err != nil {
			rows.Close()
			return err
		}
		if NormalizeAssetURL(r.url) != r.url {
			pending = append(pending, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range pending {
		if err := s.saveAssetURLCredential(ctx, tx, r.taskID, r.url); err != nil {
			return fmt.Errorf("asset %d: save url credential: %w", r.id, err)
		}
		candidates := []string{NormalizeAssetURL(r.url)}
		if stripped := tools.RedactURLUserinfo(strings.TrimSpace(r.url)); stripped != r.url && stripped != candidates[0] {
			candidates = append(candidates, stripped)
		}
		rewritten := false
		for _, u := range candidates {
			ok, err := updateAssetURL(ctx, tx, r.id, u)
			if err != nil {
				return fmt.Errorf("asset %d: %w", r.id, err)
			}
			if ok {
				rewritten = true
				break
			}
		}
		if !rewritten {
			slog.Warn("asset url left unnormalized: another asset already has that url, or it is too long", "asset_id", r.id)
		}
	}
	return nil
}

func updateAssetURL(ctx context.Context, tx *sql.Tx, id int64, u string) (bool, error) {
	if _, err := tx.ExecContext(ctx, `SAVEPOINT asset_url`); err != nil {
		return false, err
	}
	_, err := tx.ExecContext(ctx, `UPDATE assets SET url = $2 WHERE id = $1`, id, u)
	var pgErr *pgconn.PgError
	// Another asset has it, or it is too long for the index.
	if errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "54000") {
		_, err = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT asset_url`)
		return false, err
	}
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `RELEASE SAVEPOINT asset_url`)
	return true, err
}

// mergeCredentialDomains is migration 0007 with domain_key taken from
// credential_domain_fold, which holds the lowercased domain of every row it changes.
const mergeCredentialDomains = `
CREATE TEMP TABLE credential_domain_keys ON COMMIT DROP AS
SELECT k.*,
       row_number() OVER (PARTITION BY task_id, domain_key, username ORDER BY updated_at DESC, id DESC) AS rank,
       count(*) OVER (PARTITION BY task_id, domain_key, username) AS group_size
FROM (
    SELECT c.id, c.task_id, c.username, c.password, c.note, c.created_at, c.updated_at,
           COALESCE(f.domain_key, c.domain) AS domain_key
    FROM task_credentials c LEFT JOIN credential_domain_fold f ON f.id = c.id
) k;

UPDATE task_credentials c
SET password   = CASE WHEN c.password = '' THEN COALESCE(m.password, '') ELSE c.password END,
    note       = m.note,
    created_at = m.created_at
FROM (
    SELECT w.id,
           (SELECT k.password FROM credential_domain_keys k
             WHERE (k.task_id, k.domain_key, k.username) = (w.task_id, w.domain_key, w.username)
               AND k.password <> ''
             ORDER BY k.rank LIMIT 1) AS password,
           (SELECT COALESCE(string_agg(n.note, E'\n' ORDER BY n.first_rank), '')
              FROM (SELECT k.note, min(k.rank) AS first_rank FROM credential_domain_keys k
                     WHERE (k.task_id, k.domain_key, k.username) = (w.task_id, w.domain_key, w.username)
                       AND k.note <> ''
                     GROUP BY k.note) n) AS note,
           (SELECT min(k.created_at) FROM credential_domain_keys k
             WHERE (k.task_id, k.domain_key, k.username) = (w.task_id, w.domain_key, w.username)) AS created_at
    FROM credential_domain_keys w
    WHERE w.rank = 1 AND w.group_size > 1
) m
WHERE c.id = m.id;

DELETE FROM task_credentials c
USING credential_domain_keys k
WHERE c.id = k.id AND k.rank > 1;

UPDATE task_credentials c
SET domain = k.domain_key
FROM credential_domain_keys k
WHERE c.id = k.id AND c.domain <> k.domain_key;
`

func backfillCredentialDomains(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, domain FROM task_credentials ORDER BY id FOR UPDATE`)
	if err != nil {
		return err
	}
	fold := map[int64]string{}
	for rows.Next() {
		var id int64
		var domain string
		if err := rows.Scan(&id, &domain); err != nil {
			rows.Close()
			return err
		}
		if k := strings.ToLower(domain); k != domain {
			fold[id] = k
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(fold) == 0 {
		return nil
	}

	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE credential_domain_fold (id BIGINT PRIMARY KEY, domain_key TEXT NOT NULL) ON COMMIT DROP`); err != nil {
		return err
	}
	for id, k := range fold {
		if _, err := tx.ExecContext(ctx, `INSERT INTO credential_domain_fold VALUES ($1, $2)`, id, k); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, mergeCredentialDomains)
	return err
}
