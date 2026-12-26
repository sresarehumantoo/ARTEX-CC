-- Each engagement gets its own asset rows. An asset several engagements
-- recorded becomes one row for each, with a copy of its details. Nothing says
-- which of them recorded its logins, so those move to asset_set_aside, as does
-- everything about an asset whose engagements are all deleted.
-- Parallel workers can run out of the 64 MB of shared memory a PostgreSQL
-- container gets by default, which would fail every start on a large database.
SET LOCAL max_parallel_workers_per_gather = 0;
SET LOCAL max_parallel_maintenance_workers = 0;

LOCK TABLE assets, exploration_anchors IN ACCESS EXCLUSIVE MODE;

-- reason: shared, several engagements recorded the asset; former, one did and
-- so did one that no longer exists; orphaned, none that still exists did.
CREATE TABLE asset_set_aside (
    id         BIGSERIAL PRIMARY KEY,
    asset_id   BIGINT NOT NULL,
    reason     TEXT NOT NULL CHECK (reason IN ('shared','former','orphaned')),
    task_ids   BIGINT[] NOT NULL DEFAULT '{}',
    asset      JSONB NOT NULL,
    auth       TEXT[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
COMMENT ON TABLE asset_set_aside IS
    'Asset logins and details no engagement could be named for. No tool, page or export may read it, and migrations must keep its rows.';

DROP INDEX IF EXISTS uq_av2_root_domain, uq_av2_ip, uq_av2_subdomain, uq_av2_app_bundle, uq_av2_app_name,
    uq_av2_service_http, uq_av2_service_other, uq_av2_endpoint,
    idx_av2_company, idx_av2_company_type, idx_av2_task_ids, idx_av2_domain, idx_av2_root_domain, idx_av2_ip,
    idx_av2_c_segment, idx_av2_technologies, idx_av2_bound_domains, idx_av2_open_ports, idx_av2_last_seen, idx_av2_type_seen;

-- updated_at orders list_changes, so moving a row must not look like a change.
ALTER TABLE assets DISABLE TRIGGER trg_av2_upd;
ALTER TABLE exploration_nodes DISABLE TRIGGER trg_expnodes_upd;
ALTER TABLE findings DISABLE TRIGGER trg_findings_upd;

ALTER TABLE assets DROP COLUMN auth;
ALTER TABLE assets
    ADD COLUMN task_id BIGINT,
    ADD COLUMN auth    TEXT[] NOT NULL DEFAULT '{}';
UPDATE assets
SET auth  = ARRAY(SELECT e::text FROM jsonb_array_elements('[]'::jsonb || (extra->'auth')) WITH ORDINALITY x(e, n)
                  WHERE e <> 'null' GROUP BY e ORDER BY min(n)),
    extra = extra - 'auth'
WHERE extra->'auth' IS NOT NULL;

-- One row per engagement that has the asset. recorded is false for one that
-- only refers to it, which was possible before 0.14.2; it gets the identity.
CREATE TEMP TABLE asset_owner ON COMMIT DROP AS
SELECT r.asset_id, r.task_id, bool_or(r.recorded) AS recorded
FROM (
    SELECT a.id AS asset_id, u.task_id, true AS recorded FROM assets a, unnest(a.task_ids) u(task_id)
    UNION ALL
    SELECT an.asset_id, t.id, false FROM exploration_anchors an
      JOIN exploration_nodes n ON n.id = an.node_id JOIN tasks t ON t.exploration_id = n.exploration_id
    UNION ALL
    SELECT (e.v #>> '{}')::bigint, f.task_id, false FROM findings f,
      jsonb_array_elements(CASE jsonb_typeof(f.asset_ids) WHEN 'array' THEN f.asset_ids ELSE '[]' END) e(v)
     WHERE (e.v #>> '{}') ~ '^[0-9]{1,18}$'
) r
JOIN tasks t ON t.id = r.task_id
JOIN assets a ON a.id = r.asset_id
GROUP BY r.asset_id, r.task_id;

-- The first engagement that recorded the asset keeps its id.
CREATE TEMP TABLE asset_move ON COMMIT DROP AS
SELECT o.asset_id, o.task_id, o.recorded, o.rank, o.recorders,
       CASE WHEN o.rank = 1 THEN o.asset_id ELSE nextval('assets_id_seq') END AS new_id
FROM (SELECT *, row_number() OVER (PARTITION BY asset_id ORDER BY recorded DESC, task_id) AS rank,
             count(*) FILTER (WHERE recorded) OVER (PARTITION BY asset_id) AS recorders
      FROM asset_owner) o;
CREATE UNIQUE INDEX ON asset_move (asset_id, task_id);
ANALYZE asset_move;

-- The assets with details that cannot be attributed, and why. An asset created
-- before the only engagement that has it was recorded first by a deleted one.
CREATE TEMP TABLE asset_doubt ON COMMIT DROP AS
SELECT d.id, d.reason, d.task_ids
FROM (
    SELECT a.id,
           CASE WHEN count(*) FILTER (WHERE m.recorded) = 0 THEN 'orphaned'
                WHEN count(*) FILTER (WHERE m.recorded) > 1 THEN 'shared'
                WHEN bool_or(m.recorded AND a.created_at < t.created_at)
                  OR EXISTS (SELECT 1 FROM unnest(a.task_ids) u WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE id = u)) THEN 'former'
           END AS reason,
           COALESCE(array_agg(m.task_id ORDER BY m.task_id) FILTER (WHERE m.recorded), '{}') AS task_ids
    FROM assets a
    LEFT JOIN asset_move m ON m.asset_id = a.id
    LEFT JOIN tasks t ON t.id = m.task_id
    GROUP BY a.id
) d
WHERE d.reason IS NOT NULL;
CREATE UNIQUE INDEX ON asset_doubt (id);

CREATE TEMP TABLE task_company ON COMMIT DROP AS
SELECT task_id, company_id FROM task_scope WHERE company_id IS NOT NULL
UNION SELECT id, company_id FROM tasks WHERE company_id IS NOT NULL;

-- A URL can still hold a login in a database no server since 0.7.0 has run on.
INSERT INTO asset_set_aside (asset_id, reason, task_ids, asset, auth)
SELECT a.id, d.reason, d.task_ids,
       jsonb_strip_nulls(CASE WHEN d.reason = 'orphaned'
           THEN to_jsonb(a) - '{task_ids,task_id,auth}'::text[]
           ELSE jsonb_build_object('type', a.type, 'domain', a.domain, 'ip', a.ip, 'port', a.port, 'method', a.method,
                'record_type', a.record_type, 'service_type', a.service_type, 'service_name', a.service_name,
                'bundle_id', a.bundle_id, 'app_name', a.app_name)
             || CASE WHEN d.reason = 'shared' AND a.company_id IS NOT NULL
                THEN jsonb_build_object('company_id', a.company_id, 'company_source', a.company_source) ELSE '{}' END
           END || jsonb_build_object('url', regexp_replace(a.url, '^([^/?#]*//)[^/?#]*@', '\1'))),
       a.auth || CASE WHEN d.reason = 'orphaned' AND a.url ~ '^[^/?#]*//[^/?#]*@'
           THEN ARRAY[jsonb_build_object('url', a.url)::text] ELSE '{}' END
FROM assets a JOIN asset_doubt d USING (id)
WHERE d.reason = 'orphaned' OR a.auth <> '{}'
   OR (d.reason = 'shared' AND a.company_id IS NOT NULL AND EXISTS (
        SELECT 1 FROM unnest(d.task_ids) t
        WHERE NOT EXISTS (SELECT 1 FROM task_company tc WHERE tc.task_id = t AND tc.company_id = a.company_id)))
ORDER BY a.id;

INSERT INTO assets (id, task_id, task_ids, type, company_id, company_source, domain, root_domain, ip, c_segment, port, icp,
    bound_domains, open_ports, record_type, record_value, bundle_id, app_name, category, app_description, app_icp,
    url, service_type, service_name, favicon_mmh3, status_code, content_length, page_title, technologies, method, params,
    extra, created_at, last_seen, updated_at)
SELECT m.new_id, m.task_id, '{}', a.type,
       CASE WHEN m.recorded THEN tc.company_id END, a.company_source,
       CASE WHEN m.recorded OR a.type IN ('root_domain','subdomain') OR a.service_type = 'other' THEN a.domain END,
       CASE WHEN m.recorded OR a.type IN ('root_domain','subdomain') THEN a.root_domain END,
       CASE WHEN m.recorded OR a.type = 'ip' OR a.service_type = 'other' THEN a.ip END,
       CASE WHEN m.recorded OR a.type = 'ip' THEN a.c_segment END,
       CASE WHEN m.recorded OR a.service_type = 'other' THEN a.port END,
       CASE WHEN m.recorded THEN a.icp END,
       CASE WHEN m.recorded THEN a.bound_domains ELSE '{}' END,
       CASE WHEN m.recorded THEN a.open_ports ELSE '{}' END,
       a.record_type,
       CASE WHEN m.recorded THEN a.record_value END,
       a.bundle_id,
       CASE WHEN m.recorded OR a.bundle_id IS NULL THEN a.app_name END,
       CASE WHEN m.recorded THEN a.category END,
       CASE WHEN m.recorded THEN a.app_description END,
       CASE WHEN m.recorded THEN a.app_icp END,
       a.url, a.service_type, a.service_name,
       CASE WHEN m.recorded THEN a.favicon_mmh3 END,
       CASE WHEN m.recorded THEN a.status_code END,
       CASE WHEN m.recorded THEN a.content_length END,
       CASE WHEN m.recorded THEN a.page_title END,
       CASE WHEN m.recorded THEN a.technologies ELSE '{}' END,
       a.method,
       CASE WHEN m.recorded THEN a.params ELSE '{}' END,
       CASE WHEN m.recorded THEN a.extra ELSE '{}' END,
       GREATEST(a.created_at, t.created_at), GREATEST(a.last_seen, t.created_at), GREATEST(a.updated_at, t.created_at)
FROM asset_move m
JOIN assets a ON a.id = m.asset_id
JOIN tasks t ON t.id = m.task_id
LEFT JOIN task_company tc ON tc.task_id = m.task_id AND tc.company_id = a.company_id
WHERE m.rank > 1;

DELETE FROM assets a WHERE a.task_id IS NULL AND NOT EXISTS (SELECT 1 FROM asset_move m WHERE m.asset_id = a.id);

UPDATE assets a
SET task_id = m.task_id,
    auth = CASE WHEN d.id IS NULL THEN a.auth ELSE '{}' END,
    company_id = CASE WHEN m.recorders > 1 THEN (SELECT tc.company_id FROM task_company tc WHERE tc.task_id = m.task_id AND tc.company_id = a.company_id) ELSE a.company_id END,
    created_at = GREATEST(a.created_at, t.created_at)
FROM asset_move m
JOIN tasks t ON t.id = m.task_id
LEFT JOIN asset_doubt d ON d.id = m.asset_id
WHERE a.id = m.asset_id AND m.rank = 1 AND m.recorded;

-- Nobody left who recorded it, but an engagement refers to it: identity only.
UPDATE assets a
SET task_id = m.task_id, company_id = NULL, company_source = 'explicit',
    domain = CASE WHEN a.type IN ('root_domain','subdomain') OR a.service_type = 'other' THEN a.domain END,
    root_domain = CASE WHEN a.type IN ('root_domain','subdomain') THEN a.root_domain END,
    ip = CASE WHEN a.type = 'ip' OR a.service_type = 'other' THEN a.ip END,
    port = CASE WHEN a.service_type = 'other' THEN a.port END,
    app_name = CASE WHEN a.bundle_id IS NULL THEN a.app_name END,
    icp = NULL, bound_domains = '{}', open_ports = '{}', record_value = NULL, category = NULL, app_description = NULL, app_icp = NULL,
    favicon_mmh3 = NULL, status_code = NULL, content_length = NULL, page_title = NULL, technologies = '{}', params = '{}', extra = '{}', auth = '{}'
FROM asset_move m
WHERE a.id = m.asset_id AND m.rank = 1 AND NOT m.recorded;

UPDATE exploration_anchors an
SET asset_id = m.new_id
FROM exploration_nodes n, tasks t, asset_move m
WHERE n.id = an.node_id AND t.exploration_id = n.exploration_id
  AND m.asset_id = an.asset_id AND m.task_id = t.id AND m.rank > 1;

UPDATE exploration_nodes n
SET payload = jsonb_set(n.payload, '{asset_ids}', r.ids)
FROM (
    SELECT n.id, jsonb_agg(COALESCE(to_jsonb(m.new_id), e.v) ORDER BY e.ord) AS ids
    FROM exploration_nodes n
    JOIN tasks t ON t.exploration_id = n.exploration_id
    CROSS JOIN jsonb_array_elements(CASE jsonb_typeof(n.payload->'asset_ids') WHEN 'array' THEN n.payload->'asset_ids' ELSE '[]' END) WITH ORDINALITY e(v, ord)
    LEFT JOIN asset_move m ON m.rank > 1 AND m.task_id = t.id AND to_jsonb(m.asset_id) = e.v
    GROUP BY n.id
    HAVING bool_or(m.new_id IS NOT NULL)
) r
WHERE n.id = r.id;

-- A fingerprint covers the asset ids, so BackfillFindingFingerprints replaces
-- the ones marked here.
UPDATE findings f
SET asset_ids = r.ids, fingerprint = 'stale:' || f.fingerprint
FROM (
    SELECT f.id, jsonb_agg(COALESCE(to_jsonb(m.new_id), e.v) ORDER BY e.ord) AS ids
    FROM findings f
    CROSS JOIN jsonb_array_elements(CASE jsonb_typeof(f.asset_ids) WHEN 'array' THEN f.asset_ids ELSE '[]' END) WITH ORDINALITY e(v, ord)
    LEFT JOIN asset_move m ON m.rank > 1 AND m.task_id = f.task_id AND to_jsonb(m.asset_id) = e.v
    GROUP BY f.id
    HAVING bool_or(m.new_id IS NOT NULL)
) r
WHERE f.id = r.id;

ALTER TABLE assets
    DROP COLUMN task_ids,
    ALTER COLUMN task_id SET NOT NULL,
    ADD CONSTRAINT assets_task_id_fkey FOREIGN KEY (task_id) REFERENCES tasks(id) ON DELETE CASCADE;

-- The names are those schema.sql used, so an older binary that applies its
-- schema.sql here skips them instead of making assets unique across engagements.
CREATE UNIQUE INDEX uq_av2_root_domain  ON assets(task_id, domain) WHERE type = 'root_domain';
CREATE UNIQUE INDEX uq_av2_ip           ON assets(task_id, ip) WHERE type = 'ip';
CREATE UNIQUE INDEX uq_av2_subdomain    ON assets(task_id, domain, COALESCE(record_type,'')) WHERE type = 'subdomain';
CREATE UNIQUE INDEX uq_av2_app_bundle   ON assets(task_id, bundle_id) WHERE type = 'app' AND bundle_id IS NOT NULL;
CREATE UNIQUE INDEX uq_av2_app_name     ON assets(task_id, app_name) WHERE type = 'app' AND bundle_id IS NULL;
CREATE UNIQUE INDEX uq_av2_service_http ON assets(task_id, url) WHERE type = 'service' AND service_type = 'http';
CREATE UNIQUE INDEX uq_av2_service_other
    ON assets(task_id, COALESCE(domain,''), COALESCE(ip,''), port, service_name) WHERE type = 'service' AND service_type = 'other';
CREATE UNIQUE INDEX uq_av2_endpoint     ON assets(task_id, url, method) WHERE type = 'endpoint';
CREATE INDEX idx_av2_task_seen    ON assets(task_id, last_seen DESC, id DESC);
CREATE INDEX idx_av2_task_updated ON assets(task_id, updated_at, id);
CREATE INDEX idx_av2_company      ON assets(company_id) WHERE company_id IS NOT NULL;

-- Encrypting logins again is not a change to the asset.
DROP TRIGGER trg_av2_upd ON assets;
CREATE TRIGGER trg_av2_upd BEFORE UPDATE ON assets
    FOR EACH ROW WHEN (OLD.auth IS NOT DISTINCT FROM NEW.auth) EXECUTE FUNCTION set_updated_at();
ALTER TABLE exploration_nodes ENABLE TRIGGER trg_expnodes_upd;
ALTER TABLE findings ENABLE TRIGGER trg_findings_upd;

ANALYZE assets;
