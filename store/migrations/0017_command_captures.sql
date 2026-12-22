-- capture_command_output records each command before it runs, and once it has
-- run, the evidence file it saved, that file's hash and where the command's
-- output starts in it, so bind_fact_evidence checks a fact against output the
-- server captured rather than an evidence file anyone could write.
-- agent_inputs holds other text the agent wrote that a command could read
-- back: save_evidence files and traffic_replay overrides.
-- windows holds an input as bind_fact_evidence compares it: the sorted,
-- distinct 64-bit hashes of its stretches of eight letters and digits, as
-- big-endian bytes. Inputs outlive their engagement: a claim written in one
-- engagement and read back in another must still count as written.
CREATE TABLE IF NOT EXISTS command_captures (
    id            BIGSERIAL PRIMARY KEY,
    task_id       BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    command       TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    windows       BYTEA NOT NULL,
    evidence_id   TEXT UNIQUE,
    sha256        TEXT,
    output_offset BIGINT CHECK (output_offset >= 0),
    started_at    TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    finished_at   TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS agent_inputs (
    id         BIGSERIAL PRIMARY KEY,
    task_id    BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    windows    BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
