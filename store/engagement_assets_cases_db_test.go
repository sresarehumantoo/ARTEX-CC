package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/rand"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// Engagements 1, 2 and 3, each with one node of the same id to anchor from.
const threeEngagements = `
INSERT INTO companies (id, name, nkey) SELECT g, 'Company ' || g, 'company ' || g FROM generate_series(1, 3) g;
INSERT INTO explorations (id, goal) SELECT g, 'goal ' || g FROM generate_series(1, 3) g;
INSERT INTO tasks (id, description, goal, exploration_id, created_at) SELECT g, '', 'goal ' || g, g, now() - interval '9 days' FROM generate_series(1, 3) g;
INSERT INTO exploration_nodes (id, exploration_id, kind, state, payload) SELECT g, g, 'fact', 'confirmed', '{}' FROM generate_series(1, 3) g;
SELECT setval('assets_id_seq', 500), setval('findings_id_seq', 500);
`

// upgraded returns a database as startUp leaves it when version 20 had
// threeEngagements and setup.
func upgraded(t *testing.T, keys CredentialKeys, setup string) *Store {
	t.Helper()
	old, dsn := databaseAt(t, 20)
	if _, err := old.ExecContext(context.Background(), threeEngagements+setup); err != nil {
		t.Fatal(err)
	}
	s, err := startUp(dsn, keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func queryStrings(t *testing.T, s *Store, query string, args ...any) []string {
	t.Helper()
	rows, err := s.QueryContext(context.Background(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantStrings(t *testing.T, s *Store, what string, want []string, query string, args ...any) {
	t.Helper()
	if got := queryStrings(t, s, query, args...); !slices.Equal(got, want) {
		t.Errorf("%s:\ngot  %q\nwant %q", what, got, want)
	}
}

func TestMigrationKeepsURLLoginsWithTheirEngagement(t *testing.T) {
	t.Parallel()
	s := upgraded(t, CredentialKeys{}, `
INSERT INTO assets (id, type, service_type, method, url, task_ids, extra) VALUES
	(1,  'service', 'http', NULL, 'http://ops:own-pw@own.example/', '{1}', '{"page_title":"one"}'),
	(2,  'service', 'http', NULL, 'http://ops:shared-pw@shared.example/', '{1,2}', '{"page_title":"two"}'),
	(3,  'service', 'http', NULL, 'http://ops:both-pw@both.example/', '{2,3}', '{"page_title":"three","deep":{"a":null}}'),
	(4,  'service', 'http', NULL, 'http://both.example/', '{2}', '{"page_title":"four"}'),
	(5,  'service', 'http', NULL, 'http://ops:cited-pw@cited.example/', '{1}', '{"page_title":"five"}'),
	(6,  'service', 'http', NULL, 'http://cited.example/', '{3}', '{"page_title":"six"}'),
	(7,  'service', 'http', NULL, 'http://ops:first-pw@twice.example/', '{1}', '{}'),
	(8,  'service', 'http', NULL, 'http://ops:second-pw@twice.example/', '{1}', '{}'),
	(9,  'service', 'http', NULL, 'http://ops:odd-pw/a?b@odd.example/x', '{}', '{"page_title":"nine","auth":[{"pass":"nine-pw"}]}'),
	(10, 'endpoint', NULL, 'GET', 'http://ops:get-pw@api.example/', '{1}', '{}'),
	(11, 'endpoint', NULL, 'POST', 'http://api.example/', '{2}', '{}'),
	(12, 'service', 'http', NULL, 'http://x-pw@y:z-pw/w@nested.example/', '{1}', '{}'),
	(13, 'service', 'http', NULL, 'http://ops:lost-pw@lost.example/', '{2,99}', '{"page_title":"thirteen"}'),
	(14, 'service', 'http', NULL, 'http://lost.example/', '{2}', '{}');
UPDATE exploration_nodes SET payload = '{"asset_ids":[1,2,7,8,9,10,12]}' WHERE id = 2;
UPDATE exploration_nodes SET payload = '{"asset_ids":[5,6,5]}' WHERE id = 3;
INSERT INTO exploration_anchors SELECT 2, unnest(ARRAY[1,2,7,8,9,10,12]) UNION ALL SELECT 3, unnest(ARRAY[5,6]);
INSERT INTO findings (id, task_id, vulnclass, asset_ids) VALUES (1, 3, 'xss', '[5,6]');`)

	const list = `SELECT concat_ws(' ', id < 500, method, url, extra->>'page_title') FROM assets WHERE task_id = $1 ORDER BY url COLLATE "C", method DESC`
	// It recorded these logins itself. BackfillAssetURLs makes them credentials
	// and leaves a URL alone that would then be the same as another.
	wantStrings(t, s, "engagement 1", []string{
		"t GET http://api.example/", "t http://cited.example/ five", "t http://ops:second-pw@twice.example/", "t http://own.example/ one",
		"t http://shared.example/ two", "t http://twice.example/", "t http://y:z-pw/w@nested.example/",
	}, list, 1)
	wantStrings(t, s, "engagement 2", []string{
		"t POST http://api.example/", "f GET http://api.example/", "t http://both.example/ four", "t http://lost.example/", "f http://nested.example/",
		"t http://odd.example/x", "f http://own.example/", "f http://shared.example/ two", "f http://twice.example/",
	}, list, 2)
	wantStrings(t, s, "engagement 3", []string{"t http://both.example/ three", "t http://cited.example/ six"}, list, 3)
	if leaked := queryStrings(t, s, `SELECT concat_ws(' ', task_id, domain, username, password) FROM task_credentials WHERE task_id <> 1`); len(leaked) > 0 {
		t.Errorf("credentials of engagements that did not record a login: %q", leaked)
	}
	wantStrings(t, s, "credentials of engagement 1", []string{"api.example get-pw", "cited.example cited-pw", "own.example own-pw", "twice.example first-pw", "y "},
		`SELECT domain || ' ' || password FROM task_credentials WHERE task_id = 1 ORDER BY domain`)

	wantStrings(t, s, "anchors", []string{"2 6", "3 1"}, `SELECT concat_ws(' ', node_id, count(*)) FROM exploration_anchors GROUP BY node_id ORDER BY node_id`)
	const names = `SELECT a.task_id || ' ' || a.url FROM jsonb_array_elements_text($1::jsonb) WITH ORDINALITY e(id, n) JOIN assets a ON a.id = e.id::bigint ORDER BY n`
	payload := func(node int) string {
		return queryStrings(t, s, `SELECT payload->>'asset_ids' FROM exploration_nodes WHERE id = $1`, node)[0]
	}
	wantStrings(t, s, "references of engagement 3", []string{"3 http://cited.example/", "3 http://cited.example/", "3 http://cited.example/"}, names, payload(3))
	wantStrings(t, s, "references of its finding", []string{"3 http://cited.example/", "3 http://cited.example/"}, names, queryStrings(t, s, `SELECT asset_ids::text FROM findings`)[0])
	wantStrings(t, s, "references of engagement 2", []string{"2 http://own.example/", "2 http://shared.example/", "2 http://twice.example/", "2 http://twice.example/",
		"2 http://odd.example/x", "2 http://api.example/", "2 http://nested.example/"}, names, payload(2))
	wantStrings(t, s, "anchors point where the ids do", []string{}, `
		SELECT n.id::text FROM exploration_nodes n WHERE ARRAY(SELECT DISTINCT e::bigint FROM jsonb_array_elements_text(n.payload->'asset_ids') e ORDER BY 1)
			<> ARRAY(SELECT asset_id FROM exploration_anchors WHERE node_id = n.id ORDER BY 1)`)

	// Engagement 2 recorded 3 and 13 besides 4 and 14, so their details are set aside whole.
	wantStrings(t, s, "set aside", []string{
		`2 shared {} http://shared.example/ [{"url": "http://ops:shared-pw@shared.example/"}]`,
		`3 shared {} http://both.example/ three {"a": null} [{"url": "http://ops:both-pw@both.example/"}]`,
		`9 orphaned {} http://odd.example/x nine [{"pass": "nine-pw"}, {"url": "http://ops:odd-pw/a?b@odd.example/x"}]`,
		`13 former {99} http://lost.example/ thirteen [{"url": "http://ops:lost-pw@lost.example/"}]`,
	}, `SELECT concat_ws(' ', asset_id, reason, gone_task_ids, asset->>'url', asset->'extra'->>'page_title', asset->'extra'->>'deep', to_jsonb(auth::jsonb[])) FROM asset_set_aside ORDER BY asset_id`)
	wantStrings(t, s, "logins left in set-aside details or in assets", []string{}, `
		SELECT asset::text FROM asset_set_aside WHERE asset::text LIKE '%-pw%'
		UNION ALL SELECT a::text FROM assets a WHERE a::text LIKE '%-pw%' AND task_id <> 1`)
}

// strip_login must take what NormalizeAssetURL would, or a login stays in the
// URL of an engagement that did not record it. An IPv6 host followed by an @ is
// the exception: the migration has shipped and still takes it for a login.
func TestMigrationStripsURLLoginsLikeGo(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	raw, err := fs.ReadFile(migrationsFS(), "0021_engagement_assets.sql")
	if err != nil {
		t.Fatal(err)
	}
	functions := regexp.MustCompile(`(?s)CREATE FUNCTION pg_temp\.(strip_login|clean_url).*?\n\$\$;\n`).FindAllString(string(raw), -1)
	if len(functions) != 2 {
		t.Fatalf("%d functions", len(functions))
	}
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck
	for _, f := range functions {
		if _, err := tx.ExecContext(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	urls := []string{"", "http://h/", "http://u:p@h/", "http://u@h/", "//u:p@h/", "u:p@h", "http://u:p/a@h/", "http://u:p?a@h/x@y", "http://u:p@h/x@y", "http://h:80/x@y",
		"http://h:80", "http://u:80x/@h/", "http://a@b:c/d@h/", " http://u:p@h/", "http://u:p q@h/", "http://u:p/q r@h/", "a/b://u:p@h/", "a:b://u:p@h/", "http://u:p#f@h", "http://:p@h/", "http://@h/"}
	r := rand.New(rand.NewSource(1))
	const alphabet = "ab1:/?#@ ."
	for range 5000 {
		b := []byte("http://")
		if r.Intn(4) == 0 {
			b = nil
		}
		for range r.Intn(14) {
			b = append(b, alphabet[r.Intn(len(alphabet))])
		}
		urls = append(urls, string(b))
	}
	var stripped, clean stringArray
	raws, err := json.Marshal(urls)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT array_agg('=' || pg_temp.strip_login(u) ORDER BY n), array_agg('=' || pg_temp.clean_url(u) ORDER BY n)
		FROM jsonb_array_elements_text($1::jsonb) WITH ORDINALITY e(u, n)`, string(raws)).Scan(&stripped, &clean); err != nil {
		t.Fatal(err)
	}
	for i, u := range urls {
		once := tools.RedactURLUserinfo(u)
		if stripped[i] != "="+once {
			t.Errorf("strip_login(%q) = %q, Go %q", u, stripped[i][1:], once)
		}
		all := once
		for next := tools.RedactURLUserinfo(all); next != all; next = tools.RedactURLUserinfo(all) {
			all = next
		}
		if clean[i] != "="+all {
			t.Errorf("clean_url(%q) = %q, Go %q", u, clean[i][1:], all)
		}
	}
}

// Every column of a copy, for an engagement that recorded the asset and for one
// that only refers to it.
func TestMigrationCopiesDetailsOnlyToRecorders(t *testing.T) {
	t.Parallel()
	const details = `company_id, company_source, icp, bound_domains, open_ports, record_value, category, app_description, app_icp,
		favicon_mmh3, status_code, content_length, page_title, technologies, params, extra, c_segment, created_at, last_seen, updated_at`
	const values = `2, 'scope', 'icp', '{b.example}', ARRAY['{"port":1}'::jsonb], '{v}', 'cat', 'desc', 'app icp', 'mmh', 418, 7, 'title', '{tech}',
		ARRAY['{"name":"p"}'::jsonb], '{"k":"v"}', '192.0.2.0/24', now() - interval '5 days', now() - interval '4 days', now() - interval '3 days'`
	var setup strings.Builder
	kinds := []struct {
		name, columns, values string
		identity              []string
	}{
		{"http", "type, service_type, url, domain, root_domain, ip, port", "'service', 'http', 'http://k%[1]d.example/', 'd.example', 'example', '192.0.2.1', 80", []string{"type", "service_type", "url"}},
		{"other", "type, service_type, service_name, domain, root_domain, ip, port", "'service', 'other', 'ssh%[1]d', 'd.example', 'example', '192.0.2.1', 22", []string{"type", "service_type", "service_name", "domain", "ip", "port"}},
		{"endpoint", "type, url, method, domain, root_domain, ip, port", "'endpoint', 'http://k%[1]d.example/x', 'GET', 'd.example', 'example', '192.0.2.1', 80", []string{"type", "url", "method"}},
		{"subdomain", "type, domain, root_domain, record_type, ip, port", "'subdomain', 'k%[1]d.example', 'example', 'A', '192.0.2.1', 80", []string{"type", "domain", "root_domain", "record_type"}},
		{"root_domain", "type, domain, root_domain, ip, port", "'root_domain', 'k%[1]d.example', 'k%[1]d.example', '192.0.2.1', 80", []string{"type", "domain", "root_domain"}},
		{"ip", "type, ip, domain, root_domain, port", "'ip', '192.0.2.%[1]d', 'd.example', 'example', 80", []string{"type", "ip", "c_segment"}},
		{"app by bundle", "type, bundle_id, app_name, domain, root_domain, ip, port", "'app', 'bundle%[1]d', 'name', 'd.example', 'example', '192.0.2.1', 80", []string{"type", "bundle_id"}},
		{"app by name", "type, app_name, domain, root_domain, ip, port", "'app', 'name%[1]d', 'd.example', 'example', '192.0.2.1', 80", []string{"type", "app_name"}},
	}
	// Recorded by 1 and 2 and cited by 3, and recorded by nobody left and cited by 3 and 1.
	for i, k := range kinds {
		for j, recorders := range []string{"{1,2}", "{}"} {
			id := 10*(j+1) + i
			fmt.Fprintf(&setup, "INSERT INTO assets (id, task_ids, %s, %s) VALUES (%d, '%s', %s, %s);\n", k.columns, details, id, recorders, fmt.Sprintf(k.values, id), values)
			fmt.Fprintf(&setup, "INSERT INTO exploration_anchors VALUES (3, %d);\n", id)
		}
	}
	setup.WriteString(`INSERT INTO exploration_anchors SELECT 1, id FROM assets WHERE task_ids = '{}';
CREATE TABLE before_upgrade AS SELECT a.id, to_jsonb(a) - '{task_ids,auth}'::text[] AS a FROM assets a;
INSERT INTO task_scope (task_id, kind, company_id) VALUES (2, 'company', 2);`)
	s := upgraded(t, CredentialKeys{}, setup.String())

	load := func(query string, args ...any) map[string]any {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal([]byte(queryStrings(t, s, query, args...)[0]), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	for i, k := range kinds {
		for j, group := range []struct{ recorders, citers []int64 }{{[]int64{1, 2}, []int64{3}}, {nil, []int64{1, 3}}} {
			id := 10*(j+1) + i
			want := load(`SELECT a::text FROM before_upgrade WHERE id = $1`, id)
			row := func(taskID int64) map[string]any {
				match := map[string]any{}
				for _, c := range k.identity {
					match[c] = want[c]
				}
				raw, _ := json.Marshal(match)
				return load(`SELECT (to_jsonb(a) - '{auth}'::text[])::text FROM assets a WHERE task_id = $1 AND to_jsonb(a) @> $2::jsonb`, taskID, string(raw))
			}
			for _, taskID := range group.recorders {
				got := row(taskID)
				company := want["company_id"]
				if taskID != 2 {
					company = nil
				}
				for c, v := range want {
					if c == "id" && taskID != 1 {
						continue
					}
					if c == "company_id" {
						v = company
					}
					if !reflect.DeepEqual(got[c], v) {
						t.Errorf("%s, engagement %d recorded it: %s = %v, want %v", k.name, taskID, c, got[c], v)
					}
				}
			}
			for _, taskID := range group.citers {
				got := row(taskID)
				for c, v := range got {
					switch {
					case c == "id" || c == "task_id" || slices.Contains(k.identity, c) || c == "created_at" || c == "last_seen" || c == "updated_at":
					case c == "company_source":
						if v != "explicit" {
							t.Errorf("%s, engagement %d only refers to it: company_source = %v", k.name, taskID, v)
						}
					case v == nil || reflect.DeepEqual(v, []any{}) || reflect.DeepEqual(v, map[string]any{}):
					default:
						t.Errorf("%s, engagement %d only refers to it: %s = %v", k.name, taskID, c, v)
					}
				}
			}
		}
	}
}

// Without its login, a shared URL can be one the engagement has already.
func TestMigrationJoinsAssetsWithOneCleanURL(t *testing.T) {
	t.Parallel()
	s := upgraded(t, CredentialKeys{}, `
INSERT INTO assets (id, type, service_type, method, url, task_ids, extra) VALUES
	(1, 'endpoint', NULL, 'GET', 'http://u:p@e.example/', '{1,2}', '{}'),
	(2, 'endpoint', NULL, 'GET', 'http://e.example/', '{2}', '{}'),
	(3, 'endpoint', NULL, 'POST', 'http://e.example/', '{2}', '{}'),
	(4, 'service', 'http', NULL, 'http://u:p@h.example/', '{1,2}', '{"page_title":"recorded"}'),
	(5, 'service', 'http', NULL, 'http://h.example/', '{3}', '{"page_title":"of 3"}');
INSERT INTO exploration_anchors VALUES (2, 5);`)
	wantStrings(t, s, "assets of engagement 2", []string{"GET http://e.example/", "POST http://e.example/", "http://h.example/ recorded"},
		`SELECT concat_ws(' ', method, url, extra->>'page_title') FROM assets WHERE task_id = 2 ORDER BY type, method`)
	wantStrings(t, s, "what its reference to the asset of 3 names", []string{"2 recorded"},
		`SELECT concat_ws(' ', a.task_id, a.extra->>'page_title') FROM exploration_anchors an JOIN assets a ON a.id = an.asset_id WHERE an.node_id = 2`)
}

func TestMigrationFindsWhoHasAnAsset(t *testing.T) {
	t.Parallel()
	s := upgraded(t, CredentialKeys{}, `
INSERT INTO assets (id, type, ip, task_ids, extra) SELECT g, 'ip', '192.0.2.' || g, '{2}', '{"auth":[{"pass":"own"}]}' FROM generate_series(1, 9) g;
UPDATE assets SET created_at = (SELECT created_at FROM tasks WHERE id = 2) WHERE id = 1;
UPDATE assets SET created_at = (SELECT created_at - interval '1 microsecond' FROM tasks WHERE id = 2) WHERE id = 2;
UPDATE tasks SET created_at = now() + interval '1 day' WHERE id = 3;
INSERT INTO findings (id, task_id, vulnclass, asset_ids) VALUES
	(1, 1, 'xss', '[9,3,"4",5.0]'), (2, 1, 'xss', '"6"'), (3, 1, 'xss', '{"a":6}'), (4, 1, 'xss', '[-7,7.5,"x",null,[7],99999999999999999999,777]'), (5, 3, 'xss', '[9,3]');
UPDATE exploration_nodes SET payload = '{"asset_ids":["8",3]}' WHERE id = 1;
UPDATE exploration_nodes SET payload = '{"asset_ids":"8"}' WHERE id = 3;`)

	wantStrings(t, s, "assets of engagement 2, which recorded them and keeps their ids", []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"},
		`SELECT id::text FROM assets WHERE task_id = 2 ORDER BY id`)
	wantStrings(t, s, "assets the others refer to", []string{"1 192.0.2.3", "1 192.0.2.4", "1 192.0.2.5", "1 192.0.2.8", "1 192.0.2.9", "3 192.0.2.3", "3 192.0.2.9"},
		`SELECT task_id || ' ' || ip FROM assets WHERE task_id <> 2 ORDER BY 1`)
	wantStrings(t, s, "references", []string{
		"finding 1 number 1 192.0.2.9", "finding 1 number 1 192.0.2.3", "finding 1 string 1 192.0.2.4", "finding 1 number 1 192.0.2.5",
		"finding 5 number 3 192.0.2.9", "finding 5 number 3 192.0.2.3", "node 1 string 1 192.0.2.8", "node 1 number 1 192.0.2.3",
	}, `SELECT concat_ws(' ', what, r.id, jsonb_typeof(e), a.task_id, a.ip) FROM (
			SELECT 'finding' AS what, id, asset_ids AS ids FROM findings WHERE id IN (1, 5)
			UNION ALL SELECT 'node', id, payload->'asset_ids' FROM exploration_nodes WHERE id = 1) r,
		jsonb_array_elements(ids) WITH ORDINALITY x(e, n) LEFT JOIN assets a ON a.id = (e #>> '{}')::numeric ORDER BY what, r.id, n`)
	wantStrings(t, s, "values that are no ids", []string{`"6"`, `{"a": 6}`, `[-7, 7.5, "x", null, [7], 99999999999999999999, 777]`, `"8"`},
		`SELECT v FROM (SELECT id, asset_ids::text AS v FROM findings WHERE id IN (2, 3, 4) UNION ALL SELECT 10, payload->>'asset_ids' FROM exploration_nodes WHERE id = 99
			UNION ALL SELECT 11, (payload->'asset_ids')::text FROM exploration_nodes WHERE id = 3) x ORDER BY id`)
	// An import creates the engagement and its assets at the same time, and how
	// old an engagement is that only refers to an asset says nothing.
	wantStrings(t, s, "set aside", []string{"2 former {2}"}, `SELECT concat_ws(' ', asset_id, reason, task_ids) FROM asset_set_aside`)
	wantStrings(t, s, "login of the asset as old as its engagement", []string{`{"{\"pass\": \"own\"}"}`}, `SELECT auth::text FROM assets WHERE id = 1`)
}

// Not parallel: it replaces the default logger.
func TestMigrationRedoesFingerprints(t *testing.T) {
	loc := func(path string) tools.FindingLocation { return tools.FindingLocation{Method: "GET", Path: path} }
	fp := func(vulnclass, path string, ids ...int64) string {
		return tools.FindingFingerprint(vulnclass, ids, loc(path))
	}
	var setup strings.Builder
	setup.WriteString(`INSERT INTO assets (id, type, ip, task_ids) SELECT g, 'ip', '192.0.2.' || g, CASE g WHEN 9 THEN '{2}' ELSE '{1,2}' END::bigint[] FROM generate_series(1, 9) g;`)
	finding := func(id int, taskID int64, vulnclass, ids, path, fingerprint, more string) {
		fmt.Fprintf(&setup, "INSERT INTO findings (id, task_id, vulnclass, asset_ids, method, path, fingerprint, merged_into, dismissed, updated_at) VALUES (%d, %d, '%s', '%s', 'GET', '%s', '%s', %s, now() - interval '3 days');\n",
			id, taskID, vulnclass, ids, path, fingerprint, more)
	}
	const live = "NULL, false"
	finding(1, 2, "xss", "[1]", "/plain", fp("xss", "/plain", 1), live)
	finding(2, 2, "xss", "[3,2,3,4]", "/primary", fp("xss", "/primary", 3, 2), live)
	finding(3, 2, "xss", "[4]", "/secondary", fp("xss", "/secondary", 4), "2, false")
	finding(4, 2, "xss", "[4,5]", "/taken", fp("idor", "/taken", 5), live)
	finding(5, 2, "idor", "[5]", "/taken", fp("idor", "/taken", 5), "4, false")
	finding(6, 2, "xss", "[6,9]", "/unchanged", fp("idor", "/unchanged", 9), live)
	finding(7, 2, "idor", "[9]", "/unchanged", fp("idor", "/unchanged", 9), "6, false")
	finding(8, 2, "xss", "[7,8]", "/unknown", "feed", live)
	finding(9, 2, "xss", `[8,"3"]`, "/text", "feed2", live)
	finding(10, 2, "xss", `[8,99999999999999999999]`, "/huge", "feed3", live)
	finding(11, 2, "xss", "[1]", "/plain", "feed4", live)
	finding(12, 2, "xss", "[1]", "/plain", "feed5", "NULL, true")
	finding(13, 1, "xss", "[1]", "/plain", fp("xss", "/plain", 1), live)
	finding(14, 2, "", "[1]", "/noclass", "feed6", live)

	var log bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(logger)
	s := upgraded(t, CredentialKeys{}, setup.String())
	slog.SetDefault(logger)
	ctx := context.Background()

	ids := map[int64]int64{9: 9}
	for i := int64(1); i <= 8; i++ {
		var id int64
		if err := s.QueryRowContext(ctx, `SELECT id FROM assets WHERE task_id = 2 AND ip = $1`, fmt.Sprintf("192.0.2.%d", i)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	want := []string{
		"1 " + fp("xss", "/plain", ids[1]), "2 " + fp("xss", "/primary", ids[3], ids[2]), "3 " + fp("xss", "/secondary", ids[4]),
		"4 " + fp("idor", "/taken", ids[5]), "5 " + fp("idor", "/taken", ids[5]), "6 " + fp("idor", "/unchanged", 9), "7 " + fp("idor", "/unchanged", 9),
		"8 " + fp("xss", "/unknown", ids[7], ids[8]), "9 -", "10 -", "11 -", "12 " + fp("xss", "/plain", ids[1]), "13 " + fp("xss", "/plain", 1), "14 -",
	}
	wantStrings(t, s, "fingerprints", want, `SELECT id || ' ' || COALESCE(fingerprint, '-') FROM findings ORDER BY id`)
	wantStrings(t, s, "findings that look changed", []string{}, `SELECT id::text FROM findings WHERE updated_at > now() - interval '2 days'`)
	for _, want := range []string{`cover all of each finding's","findings":4,"finding_ids":"8 11 12 14"`, `is not refused","findings":2,"finding_ids":"9 10"`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log lacks %s:\n%s", want, log.String())
		}
	}

	for finding, in := range map[int64]tools.FindingInput{
		1: {VulnClass: "xss", AssetIDs: []int64{ids[1]}, Location: loc("/plain")},
		2: {VulnClass: "xss", AssetIDs: []int64{ids[2], ids[3]}, Location: loc("/primary")},
		4: {VulnClass: "idor", AssetIDs: []int64{ids[5]}, Location: loc("/taken")},
		6: {VulnClass: "idor", AssetIDs: []int64{9}, Location: loc("/unchanged")},
	} {
		in.TaskID, in.ExplorationID, in.Severity, in.Summary = 2, 2, "high", "again"
		in.Fingerprint = tools.FindingFingerprint(in.VulnClass, in.AssetIDs, in.Location)
		_, _, err := s.AddFinding(ctx, in)
		if dup := (*tools.DuplicateFindingError)(nil); !errors.As(err, &dup) || dup.Existing.ID != finding {
			t.Errorf("reporting finding %d again: %v", finding, err)
		}
	}
}

// What insert_assets or an import once stored must not keep serve from
// starting, now that no earlier version can open the database either.
func TestBackfillsGetPastBadData(t *testing.T) {
	t.Parallel()
	keys := CredentialKeys{Current: testKey(1)}
	s := upgraded(t, keys, `
INSERT INTO assets (id, type, service_type, url, task_ids, extra) VALUES
	(1, 'service', 'http', 'http://nul%00:pa%00ss@nul.example/', '{1}', '{}'),
	(2, 'service', 'http', 'http://latin%e9:%ff@latin.example/', '{1}', '{}'),
	(3, 'service', 'http', 'http://%zz:%@[bad.example/', '{1}', '{"auth":[{"pass":"\u0001"},"enc:v2:x","enc:plain:x",[],{},0,false,""]}'),
	(4, 'service', 'http', '://', '{1}', '"text"');`)
	wantStrings(t, s, "credentials", []string{"latin.example latin%e9", "nul.example nul%00"},
		`SELECT domain || ' ' || username FROM task_credentials WHERE domain NOT LIKE '%bad%' ORDER BY 1`)
	creds, err := s.ListCredentials(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range creds {
		if want := map[string]string{"nul.example": "pa%00ss", "latin.example": "%ff"}[c.Domain]; want != "" && c.Password != want {
			t.Errorf("%s: password %q, want %q", c.Domain, c.Password, want)
		}
	}
	got := assetData(t, s, 1, 3)
	want := []any{map[string]any{"pass": "\u0001"}, "enc:v2:x", "enc:plain:x", []any{}, map[string]any{}, float64(0), false, ""}
	if !reflect.DeepEqual(got["auth"], want) || got["auth_error"] != nil {
		t.Errorf("logins = %#v, %v, want %#v", got["auth"], got["auth_error"], want)
	}

	tx, err := s.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck
	r := rand.New(rand.NewSource(1))
	long := make([]byte, 20000)
	for i := range long {
		long[i] = byte('!' + r.Intn(90))
	}
	if ok, err := updateAssetURL(context.Background(), tx, 4, "http://long.example/"+string(long)); ok || err != nil {
		t.Errorf("a URL too long for the index: %v, %v, want it left as it is", ok, err)
	}
	if ok, err := updateAssetURL(context.Background(), tx, 4, "http://short.example/"); !ok || err != nil {
		t.Errorf("the next URL: %v, %v", ok, err)
	}
}

func TestBackfillEncryptsEveryLogin(t *testing.T) {
	t.Parallel()
	const n = 2500
	s := upgraded(t, CredentialKeys{Current: testKey(1)}, fmt.Sprintf(`
INSERT INTO assets (type, app_name, task_ids, extra) SELECT 'app', 'app ' || g, '{1}', jsonb_build_object('auth', jsonb_build_array(g)) FROM generate_series(1, %d) g;
INSERT INTO assets (type, app_name, task_ids, extra) SELECT 'app', 'gone ' || g, '{}', jsonb_build_object('auth', jsonb_build_array(g)) FROM generate_series(1, %[1]d) g;`, n))
	if left := plaintextLogins(t, s); left != 0 {
		t.Errorf("%d of %d logins in plaintext", left, 2*n)
	}
	assets, _, err := s.ListAssets(context.Background(), tools.AssetFilter{TaskID: 1, DSL: `app_name=="app 1777"`})
	if err != nil || len(assets) != 1 || fmt.Sprint(assets[0].Data["auth"]) != "[1777]" {
		t.Errorf("asset = %+v, %v", assets, err)
	}
}

func TestSetAsideCountsNameTheEngagements(t *testing.T) {
	t.Parallel()
	s, _ := databaseAt(t, 21)
	ctx := context.Background()
	count := func(want SetAsideCounts) {
		t.Helper()
		if got, err := s.CountSetAside(ctx); err != nil || got != want {
			t.Errorf("counts = %+v, %v, want %+v", got, err, want)
		}
	}
	count(SetAsideCounts{})
	if _, err := s.ExecContext(ctx, `INSERT INTO asset_set_aside (asset_id, reason, task_ids, asset, auth) VALUES
		(1, 'shared', '{7,3}', '{}', '{a,b}'), (2, 'former', '{3}', '{}', '{c}'), (3, 'orphaned', '{}', '{}', '{d}'), (4, 'shared', '{8,9}', '{}', '{}')`); err != nil {
		t.Fatal(err)
	}
	count(SetAsideCounts{Entries: 4, Shared: 2, Former: 1, Orphaned: 1, Logins: 4, Engagements: "3, 7"})
	if _, err := s.ExecContext(ctx, `INSERT INTO asset_set_aside (asset_id, reason, task_ids, asset, auth) SELECT g, 'former', ARRAY[g], '{}', '{x}' FROM generate_series(1, 25) g`); err != nil {
		t.Fatal(err)
	}
	count(SetAsideCounts{Entries: 29, Shared: 2, Former: 26, Orphaned: 1, Logins: 29,
		Engagements: "1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20 and 5 more"})
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Not parallel: it replaces the default logger.
func TestStartSaysThatItWaitsForAnother(t *testing.T) {
	ctx := context.Background()
	old, dsn := databaseAt(t, 20)
	conn, err := old.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, schemaMigrationLockKey); err != nil {
		t.Fatal(err)
	}

	var log lockedBuffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(logger)
	done := make(chan error, 1)
	go func() {
		s, err := Open(ctx, dsn)
		if err == nil {
			s.Close()
		}
		done <- err
	}()
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(log.String(), "waiting for another artex-cc"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no line about waiting:\n%s", log.String())
		}
	}
	select {
	case err := <-done:
		t.Fatalf("it started while another held the lock: %v", err)
	default:
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, schemaMigrationLockKey); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Both read a login, encrypt it and write it back. One recorded in between
// must not be overwritten.
func TestEncryptingLoginsKeepsOneRecordedMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, second := testKey(1), testKey(2)
	for name, encrypt := range map[string]func(*Store) error{
		"first encryption": func(s *Store) error { return s.BackfillAssetAuth(ctx) },
		"rekey": func(s *Store) error {
			_, err := s.RekeyAssetAuth(ctx, false)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := databaseAt(t, 21)
			taskID, _ := testEngagement(t, s, "meanwhile")
			in := tools.AssetInput{Type: AssetIP, IP: "192.0.2.1", Auth: []map[string]any{{"pass": "before"}}}
			id, err := s.InsertAsset(ctx, taskID, in)
			if err != nil {
				t.Fatal(err)
			}
			s.SetCredentialKeys(CredentialKeys{Current: second, Previous: first})

			tx, err := s.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback() //nolint:errcheck
			if err := s.addAssetAuth(tx, taskID, id, []string{`{"pass":"meanwhile"}`}); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- encrypt(s) }()
			waitForLock(t, s)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			s.SetCredentialKeys(CredentialKeys{Current: second})
			got := assetData(t, s, taskID, id)
			if want := []any{map[string]any{"pass": "before"}, map[string]any{"pass": "meanwhile"}}; !reflect.DeepEqual(got["auth"], want) || got["auth_error"] != nil {
				t.Errorf("logins = %v, %v, want %v", got["auth"], got["auth_error"], want)
			}
			if n := plaintextLogins(t, s); n != 0 {
				t.Errorf("%d logins in plaintext", n)
			}
		})
	}
}

// A delete locks the engagement and then its assets in any order.
func TestEncryptingLoginsWaitsForADelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := databaseAt(t, 21)
	taskID, _ := testEngagement(t, s, "delete")
	var ids []int64
	for i := range 2 {
		id, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetIP, IP: fmt.Sprintf("192.0.2.%d", i), Auth: []map[string]any{{"pass": "x"}}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	s.SetCredentialKeys(CredentialKeys{Current: testKey(1)})
	for name, encrypt := range map[string]func() error{
		"rekey":            func() error { _, err := s.RekeyAssetAuth(ctx, false); return err },
		"first encryption": func() error { return s.BackfillAssetAuth(ctx) },
	} {
		tx, err := s.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		exec := func(q string, id int64) {
			t.Helper()
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		exec(`SELECT id FROM tasks WHERE id = $1 FOR UPDATE`, taskID)
		exec(`SELECT id FROM assets WHERE id = $1 FOR UPDATE`, ids[1])
		done := make(chan error, 1)
		go func() { done <- encrypt() }()
		waitForLock(t, s)
		exec(`SELECT id FROM assets WHERE id = $1 FOR UPDATE`, ids[0])
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Errorf("%s: %v", name, err)
		}
		// So that the next one has something to encrypt.
		if _, err := s.ExecContext(ctx, `UPDATE assets SET auth = '{1}'`); err != nil {
			t.Fatal(err)
		}
	}
}

// A delete also locks the logins set aside for its engagement.
func TestEncryptingSetAsideLoginsWaitsForADelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := databaseAt(t, 21)
	s.SetCredentialKeys(CredentialKeys{Current: testKey(1)})
	for name, encrypt := range map[string]func() error{
		"rekey":            func() error { _, err := s.RekeyAssetAuth(ctx, false); return err },
		"first encryption": func() error { return s.BackfillAssetAuth(ctx) },
	} {
		taskID, _ := testEngagement(t, s, "delete")
		var last int64
		if err := s.QueryRowContext(ctx, `
			WITH kept AS (INSERT INTO asset_set_aside (asset_id, reason, task_ids, asset, auth)
				SELECT g, 'shared', ARRAY[$1::bigint, 0], '{}', '{1}' FROM generate_series(1, 2) g RETURNING id)
			SELECT max(id) FROM kept`, taskID).Scan(&last); err != nil {
			t.Fatal(err)
		}
		blocker, err := s.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := blocker.ExecContext(ctx, `SELECT id FROM asset_set_aside WHERE id = $1 FOR UPDATE`, last); err != nil {
			t.Fatal(err)
		}
		deleted, encrypted := make(chan error, 1), make(chan error, 1)
		go func() { deleted <- s.DeleteEngagement(ctx, taskID) }()
		waitForLocks(t, s, 1)
		go func() { encrypted <- encrypt() }()
		waitForLocks(t, s, 2)
		if err := blocker.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := <-deleted; err != nil {
			t.Errorf("%s: delete: %v", name, err)
		}
		if err := <-encrypted; err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func waitForLock(t *testing.T, s *Store) {
	t.Helper()
	waitForLocks(t, s, 1)
}

// waitForLocks returns once n queries on the database of s wait for a lock.
func waitForLocks(t *testing.T, s *Store, n int) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := s.QueryRowContext(context.Background(), `SELECT count(*) >= $1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`, n).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fewer than %d queries wait", n)
		}
	}
}
