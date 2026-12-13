-- report_finding now writes a finding's location into its node payload, so
-- graph_overview and node_detail show it. Give the same to findings reported
-- since migration 0015 added the columns.
UPDATE exploration_nodes n SET payload = n.payload || jsonb_build_object('location', jsonb_strip_nulls(jsonb_build_object(
       'method', NULLIF(f.method, ''), 'path', NULLIF(f.path, ''),
       'parameter', NULLIF(f.parameter, ''), 'operation', NULLIF(f.operation, ''))))
FROM findings f
WHERE n.id = f.node_id AND NOT n.payload ? 'location'
  AND (f.method <> '' OR f.path <> '' OR f.parameter <> '' OR f.operation <> '');
