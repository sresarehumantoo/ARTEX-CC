-- report_finding stores the endpoint a finding names in its own arguments and
-- the fingerprint derived from it, or NULL when it has none. One live finding
-- per engagement may hold each fingerprint, so two concurrent reports of the
-- same issue cannot both be filed.
ALTER TABLE findings
    ADD COLUMN IF NOT EXISTS method      TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS path        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS parameter   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS operation   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS fingerprint TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_findings_fingerprint ON findings(task_id, fingerprint)
    WHERE fingerprint IS NOT NULL AND merged_into IS NULL AND dismissed = false;
