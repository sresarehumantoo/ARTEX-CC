-- Each engagement gets its own asset rows. An asset several engagements
-- recorded becomes one row for each, with a copy of its details. Nothing says
-- which of them recorded its logins, so those move to asset_set_aside, as does
-- everything about an asset whose engagements are all deleted.
-- Parallel workers can run out of the 64 MB of shared memory a PostgreSQL
-- container gets by default, which would fail every start on a large database.
SET LOCAL max_parallel_workers_per_gather = 0;
SET LOCAL max_parallel_maintenance_workers = 0;

LOCK TABLE assets, exploration_anchors IN ACCESS EXCLUSIVE MODE;

-- strip_login removes a URL's userinfo as tools.SplitURLUserinfo does, and
-- clean_url repeats it, since what follows one login can read as another.
CREATE FUNCTION pg_temp.strip_login(url TEXT) RETURNS TEXT LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN url ~ '^(?:[^/?#@]*:)?//[^/?#]*@'
        THEN regexp_replace(url, '^((?:[^/?#@]*:)?//)[^/?#]*@', '\1')
        ELSE regexp_replace(url, '^((?:[^/?#@]*:)?//)[^/?#@:\s]*:(?![0-9]+[/?#])\S*@', '\1') END
$$;
CREATE FUNCTION pg_temp.clean_url(url TEXT) RETURNS TEXT LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN url LIKE '%@%' THEN (
        WITH RECURSIVE step(u, n) AS (
            SELECT url, 0 UNION ALL SELECT pg_temp.strip_login(u), n + 1 FROM step WHERE pg_temp.strip_login(u) <> u)
        SELECT u FROM step ORDER BY n DESC LIMIT 1) ELSE url END
$$;
-- asset_ref reads one of the asset_ids of a node or finding, a number or its text.
CREATE FUNCTION pg_temp.asset_ref(id JSONB) RETURNS BIGINT LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN id #>> '{}' ~ '^[0-9]{1,18}(\.0*)?$' THEN split_part(id #>> '{}', '.', 1)::bigint END
$$;
CREATE FUNCTION pg_temp.asset_refs(ids JSONB) RETURNS TABLE (value JSONB, ord BIGINT) LANGUAGE sql IMMUTABLE AS $$
    SELECT * FROM jsonb_array_elements(CASE jsonb_typeof(ids) WHEN 'array' THEN ids ELSE '[]' END) WITH ORDINALITY
$$;

-- reason: shared, several engagements recorded the asset; former, one did and
-- so did one that no longer exists; orphaned, none that still exists did.
-- task_ids are the engagements that recorded it, gone_task_ids those of them
-- that no longer exist.
CREATE TABLE asset_set_aside (
    id         BIGSERIAL PRIMARY KEY,
    asset_id   BIGINT NOT NULL,
    reason     TEXT NOT NULL CHECK (reason IN ('shared','former','orphaned')),
    task_ids   BIGINT[] NOT NULL DEFAULT '{}',
    gone_task_ids BIGINT[] NOT NULL DEFAULT '{}',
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
    SELECT pg_temp.asset_ref(e.value), t.id, false FROM exploration_nodes n
      JOIN tasks t ON t.exploration_id = n.exploration_id, pg_temp.asset_refs(n.payload->'asset_ids') e
    UNION ALL
    SELECT pg_temp.asset_ref(e.value), f.task_id, false FROM findings f, pg_temp.asset_refs(f.asset_ids) e
) r
JOIN tasks t ON t.id = r.task_id
JOIN assets a ON a.id = r.asset_id
GROUP BY r.asset_id, r.task_id;

-- The assets with details that cannot be attributed, and why. An asset created
-- before the only engagement that has it was recorded first by a deleted one.
-- One that a deleted engagement recorded later looks like any other: nothing
-- stored tells, so its engagement keeps those details, logins included.
CREATE TEMP TABLE asset_doubt ON COMMIT DROP AS
SELECT d.id, d.reason, d.task_ids, d.gone_task_ids
FROM (
    SELECT a.id,
           CASE WHEN count(*) FILTER (WHERE o.recorded) = 0 THEN 'orphaned'
                WHEN count(*) FILTER (WHERE o.recorded) > 1 THEN 'shared'
                WHEN bool_or(o.recorded AND a.created_at < t.created_at) OR g.ids <> '{}' THEN 'former'
           END AS reason,
           COALESCE(array_agg(o.task_id ORDER BY o.task_id) FILTER (WHERE o.recorded), '{}') AS task_ids,
           g.ids AS gone_task_ids
    FROM assets a
    CROSS JOIN LATERAL (SELECT ARRAY(SELECT DISTINCT u FROM unnest(a.task_ids) u
                                     WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE id = u) ORDER BY u) AS ids) g
    LEFT JOIN asset_owner o ON o.asset_id = a.id
    LEFT JOIN tasks t ON t.id = o.task_id
    GROUP BY a.id, g.ids
) d
WHERE d.reason IS NOT NULL;
CREATE UNIQUE INDEX ON asset_doubt (id);

-- A URL's login stays only with the one engagement known to have recorded it.
-- Without it, an engagement can have the same asset twice: keeper is then the
-- one of them it keeps, and its references to the others move there.
CREATE TEMP TABLE asset_claim ON COMMIT DROP AS
SELECT o.asset_id, o.task_id, o.recorded, a.type, a.service_type, a.method, a.url AS old_url,
       CASE WHEN o.recorded AND d.id IS NULL THEN a.url ELSE pg_temp.clean_url(a.url) END AS url,
       o.asset_id AS keeper
FROM asset_owner o
JOIN assets a ON a.id = o.asset_id
LEFT JOIN asset_doubt d ON d.id = o.asset_id;
UPDATE asset_claim c
SET keeper = k.keeper
FROM (SELECT asset_id, task_id,
             first_value(asset_id) OVER (PARTITION BY task_id, type, method, url
                                         ORDER BY recorded DESC, url = old_url DESC, asset_id) AS keeper
      FROM asset_claim
      WHERE (service_type = 'http' OR type = 'endpoint' AND method IS NOT NULL)
        AND (task_id, url) IN (SELECT task_id, url FROM asset_claim WHERE url <> old_url)) k
WHERE c.asset_id = k.asset_id AND c.task_id = k.task_id AND k.keeper <> c.asset_id;

-- The first engagement that recorded the asset keeps its id. rank is null for
-- one that has another asset instead.
CREATE TEMP TABLE asset_move ON COMMIT DROP AS
SELECT m.asset_id, m.task_id, m.recorded, m.url, m.keeper, m.rank,
       CASE WHEN m.rank = 1 THEN m.asset_id WHEN m.rank > 1 THEN nextval('assets_id_seq') END AS new_id
FROM (SELECT *, CASE WHEN keeper = asset_id
                     THEN row_number() OVER (PARTITION BY asset_id, keeper = asset_id ORDER BY recorded DESC, task_id) END AS rank
      FROM asset_claim) m;
CREATE UNIQUE INDEX ON asset_move (asset_id, task_id);
ANALYZE asset_move;
UPDATE asset_move m
SET new_id = k.new_id
FROM asset_move k
WHERE m.rank IS NULL AND k.asset_id = m.keeper AND k.task_id = m.task_id;

CREATE TEMP TABLE task_company ON COMMIT DROP AS
SELECT task_id, company_id FROM task_scope WHERE company_id IS NOT NULL
UNION SELECT id, company_id FROM tasks WHERE company_id IS NOT NULL;

-- Everything is set aside for an asset with no engagement left, and for one an
-- engagement recorded but has no row of. For the rest, the copies hold the details.
INSERT INTO asset_set_aside (asset_id, reason, task_ids, gone_task_ids, asset, auth)
SELECT a.id, d.reason, d.task_ids, d.gone_task_ids,
       (SELECT jsonb_object_agg(key, value) FROM jsonb_each(CASE WHEN d.reason = 'orphaned' OR l.lost
            THEN to_jsonb(a) - '{task_ids,task_id,auth}'::text[]
            ELSE jsonb_build_object('type', a.type, 'domain', a.domain, 'ip', a.ip, 'port', a.port, 'method', a.method,
                 'record_type', a.record_type, 'service_type', a.service_type, 'service_name', a.service_name,
                 'bundle_id', a.bundle_id, 'app_name', a.app_name, 'created_at', a.created_at)
              || CASE WHEN d.reason = 'shared' AND a.company_id IS NOT NULL
                 THEN jsonb_build_object('company_id', a.company_id, 'company_source', a.company_source) ELSE '{}' END
            END || jsonb_build_object('url', u.clean))
        WHERE value <> 'null'),
       a.auth || CASE WHEN a.url <> u.clean THEN ARRAY[jsonb_build_object('url', a.url)::text] ELSE '{}' END
FROM assets a
JOIN asset_doubt d USING (id)
CROSS JOIN LATERAL (SELECT pg_temp.clean_url(a.url) AS clean) u
CROSS JOIN LATERAL (SELECT EXISTS (SELECT 1 FROM asset_move m WHERE m.asset_id = a.id AND m.recorded AND m.rank IS NULL) AS lost) l
WHERE d.reason = 'orphaned' OR a.auth <> '{}' OR a.url <> u.clean
   OR (d.reason = 'shared' AND a.company_id IS NOT NULL AND EXISTS (
        SELECT 1 FROM unnest(d.task_ids) t
        WHERE NOT EXISTS (SELECT 1 FROM task_company tc WHERE tc.task_id = t AND tc.company_id = a.company_id)))
ORDER BY a.id;

INSERT INTO assets (id, task_id, task_ids, type, company_id, company_source, domain, root_domain, ip, c_segment, port, icp,
    bound_domains, open_ports, record_type, record_value, bundle_id, app_name, category, app_description, app_icp,
    url, service_type, service_name, favicon_mmh3, status_code, content_length, page_title, technologies, method, params,
    extra, created_at, last_seen, updated_at)
SELECT m.new_id, m.task_id, '{}', a.type,
       CASE WHEN m.recorded THEN tc.company_id END, CASE WHEN m.recorded THEN a.company_source ELSE 'explicit' END,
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
       m.url, a.service_type, a.service_name,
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

UPDATE assets a
SET task_id = m.task_id,
    url = m.url,
    auth = CASE WHEN d.id IS NULL THEN a.auth ELSE '{}' END,
    company_id = CASE WHEN d.reason = 'shared' THEN (SELECT tc.company_id FROM task_company tc WHERE tc.task_id = m.task_id AND tc.company_id = a.company_id) ELSE a.company_id END,
    created_at = GREATEST(a.created_at, t.created_at)
FROM asset_move m
JOIN tasks t ON t.id = m.task_id
LEFT JOIN asset_doubt d ON d.id = m.asset_id
WHERE a.id = m.asset_id AND m.rank = 1 AND m.recorded;

-- Nobody left who recorded it, but an engagement refers to it: identity only.
UPDATE assets a
SET task_id = m.task_id, url = m.url, company_id = NULL, company_source = 'explicit',
    domain = CASE WHEN a.type IN ('root_domain','subdomain') OR a.service_type = 'other' THEN a.domain END,
    root_domain = CASE WHEN a.type IN ('root_domain','subdomain') THEN a.root_domain END,
    ip = CASE WHEN a.type = 'ip' OR a.service_type = 'other' THEN a.ip END,
    c_segment = CASE WHEN a.type = 'ip' THEN a.c_segment END,
    port = CASE WHEN a.service_type = 'other' THEN a.port END,
    app_name = CASE WHEN a.bundle_id IS NULL THEN a.app_name END,
    icp = NULL, bound_domains = '{}', open_ports = '{}', record_value = NULL, category = NULL, app_description = NULL, app_icp = NULL,
    favicon_mmh3 = NULL, status_code = NULL, content_length = NULL, page_title = NULL, technologies = '{}', params = '{}', extra = '{}', auth = '{}'
FROM asset_move m
WHERE a.id = m.asset_id AND m.rank = 1 AND NOT m.recorded;

WITH moved AS (
    DELETE FROM exploration_anchors an
    USING exploration_nodes n, tasks t, asset_move m
    WHERE n.id = an.node_id AND t.exploration_id = n.exploration_id
      AND m.asset_id = an.asset_id AND m.task_id = t.id AND m.new_id <> m.asset_id
    RETURNING an.node_id, m.new_id)
INSERT INTO exploration_anchors (node_id, asset_id) SELECT DISTINCT node_id, new_id FROM moved
ON CONFLICT DO NOTHING;

UPDATE exploration_nodes n
SET payload = jsonb_set(n.payload, '{asset_ids}', r.ids)
FROM (
    SELECT n.id, jsonb_agg(CASE WHEN m.new_id IS NULL THEN e.value
                                WHEN jsonb_typeof(e.value) = 'string' THEN to_jsonb(m.new_id::text)
                                ELSE to_jsonb(m.new_id) END ORDER BY e.ord) AS ids
    FROM exploration_nodes n
    JOIN tasks t ON t.exploration_id = n.exploration_id
    CROSS JOIN pg_temp.asset_refs(n.payload->'asset_ids') e
    LEFT JOIN asset_move m ON m.new_id <> m.asset_id AND m.task_id = t.id AND m.asset_id = pg_temp.asset_ref(e.value)
    GROUP BY n.id
    HAVING bool_or(m.new_id IS NOT NULL)
) r
WHERE n.id = r.id;

CREATE TEMP TABLE finding_move ON COMMIT DROP AS
SELECT f.id, jsonb_agg(CASE WHEN m.new_id IS NULL THEN e.value
                            WHEN jsonb_typeof(e.value) = 'string' THEN to_jsonb(m.new_id::text)
                            ELSE to_jsonb(m.new_id) END ORDER BY e.ord) AS ids
FROM findings f
CROSS JOIN pg_temp.asset_refs(f.asset_ids) e
LEFT JOIN asset_move m ON m.new_id <> m.asset_id AND m.task_id = f.task_id AND m.asset_id = pg_temp.asset_ref(e.value)
GROUP BY f.id
HAVING bool_or(m.new_id IS NOT NULL);

-- A fingerprint covers asset ids, so these findings need a new one, which takes
-- the ids they had. BackfillFindingFingerprints does it and drops the table.
CREATE TABLE finding_fingerprint_redo (
    finding_id BIGINT PRIMARY KEY REFERENCES findings(id) ON DELETE CASCADE,
    asset_ids  JSONB NOT NULL
);
INSERT INTO finding_fingerprint_redo
SELECT f.id, f.asset_ids FROM findings f JOIN finding_move USING (id) WHERE f.fingerprint IS NOT NULL;
UPDATE findings f SET asset_ids = m.ids FROM finding_move m WHERE m.id = f.id;

DELETE FROM assets WHERE task_id IS NULL;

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
CREATE INDEX idx_av2_domain       ON assets(task_id, domain) WHERE domain IS NOT NULL;
CREATE INDEX idx_av2_ip           ON assets(task_id, ip) WHERE ip IS NOT NULL;
CREATE INDEX idx_av2_company      ON assets(company_id) WHERE company_id IS NOT NULL;

-- Encrypting logins again is not a change to the asset.
DROP TRIGGER trg_av2_upd ON assets;
CREATE TRIGGER trg_av2_upd BEFORE UPDATE ON assets
    FOR EACH ROW WHEN (OLD.auth IS NOT DISTINCT FROM NEW.auth) EXECUTE FUNCTION set_updated_at();
ALTER TABLE exploration_nodes ENABLE TRIGGER trg_expnodes_upd;
ALTER TABLE findings ENABLE TRIGGER trg_findings_upd;

DROP FUNCTION pg_temp.asset_refs, pg_temp.asset_ref, pg_temp.clean_url, pg_temp.strip_login;

ANALYZE assets;
