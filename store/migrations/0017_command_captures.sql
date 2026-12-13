-- capture_command_output records each command before it runs, and once it has
-- run, the evidence file it saved, that file's hash and where the command's
-- output starts in it, so bind_fact_evidence checks a fact against output the
-- server captured rather than an evidence file anyone could write.
-- save_evidence records the text of what it saves in evidence_inputs.
-- forms holds an input's text as bind_fact_evidence compares it (letters and
-- digits only, in a few decodings separated by spaces). Inputs outlive their
-- engagement: a claim written in one engagement and read back in another
-- must still count as written.
CREATE TABLE IF NOT EXISTS command_captures (
    id            BIGSERIAL PRIMARY KEY,
    task_id       BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    command       TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    forms         TEXT NOT NULL,
    evidence_id   TEXT UNIQUE,
    sha256        TEXT,
    output_offset BIGINT CHECK (output_offset >= 0),
    started_at    TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    finished_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_command_captures_task ON command_captures(task_id, evidence_id);
CREATE INDEX IF NOT EXISTS idx_command_captures_started ON command_captures(started_at);

CREATE TABLE IF NOT EXISTS evidence_inputs (
    id         BIGSERIAL PRIMARY KEY,
    task_id    BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    forms      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS idx_evidence_inputs_created ON evidence_inputs(created_at);
