-- capture_command_output records each command it runs with the hash of the
-- evidence file it saved and where the command's output starts in it, so
-- bind_fact_evidence can check a fact against output the server captured
-- rather than an evidence file anyone could write.
CREATE TABLE IF NOT EXISTS command_captures (
    id            BIGSERIAL PRIMARY KEY,
    task_id       BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    evidence_id   TEXT NOT NULL UNIQUE,
    command       TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    sha256        TEXT NOT NULL,
    output_offset BIGINT NOT NULL CHECK (output_offset >= 0),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_command_captures_task ON command_captures(task_id, id);
