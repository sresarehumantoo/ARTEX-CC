package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// Engagement 99 was deleted, and 2 created after it recorded the same assets.
const recreatedEngagement = `
INSERT INTO task_scope (task_id, kind, value, company_id) VALUES (3, 'company', 'Company 3', 3);
INSERT INTO assets (id, type, service_type, service_name, domain, root_domain, port, record_type, url, method, bundle_id, app_name, task_ids, extra, company_id, created_at) VALUES
	(1, 'service', 'http', NULL, NULL, NULL, NULL, NULL, 'HTTP://Box.example:80/', NULL, NULL, NULL, '{99,2}', '{"page_title":"old title","auth":[{"user":"a","pass":"pw-old"},{"user":"b","pass":"pw-mine"}]}', NULL, now() - interval '30 days'),
	(2, 'subdomain', NULL, NULL, 'box.example', 'box.example', NULL, 'MX', NULL, NULL, NULL, NULL, '{2}', '{"auth":[{"pass":"pw-mx"}]}', NULL, now() - interval '30 days'),
	(3, 'service', 'other', 'ssh', 'box.example', NULL, NULL, NULL, NULL, NULL, NULL, NULL, '{2}', '{"auth":["root:pw-ssh"]}', NULL, now() - interval '30 days'),
	(4, 'endpoint', NULL, NULL, NULL, NULL, NULL, NULL, 'http://shared.example/x', 'GET', NULL, NULL, '{2,3}', '{"auth":[{"pass":"pw-shared"}]}', 3, now()),
	(5, 'app', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, 'example.gone', 'Gone', '{99}', '{"category":"dead","auth":[{"pass":"pw-gone"}]}', 2, now() - interval '30 days'),
	(6, 'subdomain', NULL, NULL, 'gone.example', 'gone.example', NULL, NULL, NULL, NULL, NULL, NULL, '{}', '{"record_type":"txt","record_value":["v=1"]}', NULL, now() - interval '30 days');
`

func setAsideRows(t *testing.T, s *Store) []string {
	t.Helper()
	return queryStrings(t, s, `SELECT concat_ws(' ', id, asset_id, reason, task_ids, cardinality(auth)) FROM asset_set_aside ORDER BY id`)
}

func TestRecreatedEngagementGetsItsLoginsBack(t *testing.T) {
	t.Parallel()
	for name, keys := range map[string]CredentialKeys{"plaintext": {}, "encrypted": {Current: testKey(1)}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := upgraded(t, keys, recreatedEngagement)
			for id := range int64(4) {
				if auth := assetData(t, s, 2, max(id+1, 1))["auth"]; auth != nil {
					t.Fatalf("asset %d shows %v before anything is assigned", id+1, auth)
				}
			}
			// What the engagement recorded since the upgrade wins.
			if _, err := s.InsertAsset(ctx, 2, tools.AssetInput{Type: AssetService, URL: "http://box.example/", PageTitle: "new title",
				Auth: []map[string]any{{"pass": "pw-new"}, {"pass": "pw-mine", "user": "b"}}}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.InsertAsset(ctx, 2, tools.AssetInput{Type: AssetApp, BundleID: "example.gone", Category: "new category"}); err != nil {
				t.Fatal(err)
			}
			entries, err := s.ListSetAside(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var listed []string
			for _, e := range entries {
				listed = append(listed, fmt.Sprintf("%s %v %v %d: %s", e.Reason, e.TaskIDs, e.GoneTaskIDs, e.Logins, e.Asset))
			}
			if want := []string{
				"former [2] [99] 2: service HTTP://Box.example:80/",
				"former [2] [] 1: subdomain MX box.example",
				"former [2] [] 1: service ssh box.example",
				"shared [2 3] [] 1: endpoint GET http://shared.example/x",
				"orphaned [] [99] 1: app example.gone",
				"orphaned [] [] 0: subdomain gone.example",
			}; !slices.Equal(listed, want) {
				t.Fatalf("listed:\n%s", strings.Join(listed, "\n"))
			}
			other := assetData(t, s, 3, assetByURL(t, s, 3, "http://shared.example/x"))

			before := databaseState(t, s)
			for _, e := range entries {
				if _, err := s.AssignSetAside(ctx, e.ID, 2, true); err != nil {
					t.Fatalf("dry run of entry %d: %v", e.ID, err)
				}
			}
			if databaseState(t, s) != before || len(setAsideRows(t, s)) != len(entries) {
				t.Error("a dry run changed the database")
			}
			for _, e := range entries {
				left, err := s.AssignSetAside(ctx, e.ID, 2, false)
				if err != nil {
					t.Fatalf("entry %d: %v", e.ID, err)
				}
				if want := e.Reason == "shared"; slices.Equal(left.TaskIDs, []int64{3}) != want || !want && len(left.TaskIDs) != 0 {
					t.Errorf("entry %d stays for %v", e.ID, left.TaskIDs)
				}
			}

			wantStrings(t, s, "assets", []string{
				"1 http://box.example/ new title", "2 MX", "3 ssh", "4 http://shared.example/x 3", "Gone new category 2", "TXT",
			}, `SELECT concat_ws(' ', CASE WHEN id < 5 THEN id END, url, record_type, service_name, app_name, extra->>'page_title', extra->>'category', company_id)
				FROM assets WHERE task_id = 2 ORDER BY id`)
			ids := queryStrings(t, s, `SELECT id::text FROM assets WHERE task_id = 2 ORDER BY id`)
			for i, want := range []any{
				[]any{map[string]any{"pass": "pw-new"}, map[string]any{"user": "b", "pass": "pw-mine"}, map[string]any{"user": "a", "pass": "pw-old"}},
				[]any{map[string]any{"pass": "pw-mx"}}, []any{"root:pw-ssh"}, []any{map[string]any{"pass": "pw-shared"}}, []any{map[string]any{"pass": "pw-gone"}}, nil,
			} {
				var id int64
				_, _ = fmt.Sscan(ids[i], &id)
				if got := assetData(t, s, 2, id); !reflect.DeepEqual(got["auth"], want) || got["auth_error"] != nil {
					t.Errorf("asset %d: logins %v, %v, want %v", id, got["auth"], got["auth_error"], want)
				}
			}
			if keys.Current != nil {
				if n := plaintextLogins(t, s); n != 0 {
					t.Errorf("%d logins in plaintext", n)
				}
			}
			if got := assetData(t, s, 3, assetByURL(t, s, 3, "http://shared.example/x")); !reflect.DeepEqual(got, other) {
				t.Errorf("the asset of engagement 3 changed: %v, was %v", got, other)
			}

			shared := entries[3].ID
			if got, want := setAsideRows(t, s), []string{fmt.Sprintf("%d 4 shared {3} 1", shared)}; !slices.Equal(got, want) {
				t.Errorf("still set aside: %q, want %q", got, want)
			}
			if _, err := s.AssignSetAside(ctx, entries[0].ID, 2, false); !errors.Is(err, ErrNotSetAside) {
				t.Errorf("assigning a deleted entry again: %v", err)
			}
			// Engagement 2 has the shared one already.
			if left, err := s.AssignSetAside(ctx, shared, 2, false); err != nil || !slices.Equal(left.TaskIDs, []int64{3}) {
				t.Errorf("assigning a kept entry again: %v, %v", left.TaskIDs, err)
			}
			if got := assetData(t, s, 2, 4)["auth"]; len(got.([]any)) != 1 {
				t.Errorf("logins twice: %v", got)
			}
			if _, err := s.AssignSetAside(ctx, shared, 3, false); err != nil {
				t.Error(err)
			}
			if got := setAsideRows(t, s); len(got) != 0 {
				t.Errorf("still set aside after every candidate has it: %q", got)
			}
		})
	}
}

func assetByURL(t *testing.T, s *Store, taskID int64, url string) int64 {
	t.Helper()
	var id int64
	if err := s.QueryRowContext(context.Background(), `SELECT id FROM assets WHERE task_id = $1 AND url = $2`, taskID, url).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAssignSetAsideRefuses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := upgraded(t, CredentialKeys{Current: testKey(1)}, recreatedEngagement)
	if _, err := s.ExecContext(ctx, `INSERT INTO asset_set_aside (id, asset_id, reason, asset, auth) VALUES
		(50, 50, 'orphaned', '{"type":"ip","ip":"192.0.2.1","extra":"text"}', '{}'), (51, 51, 'orphaned', '{"type":"ip"}', '{}')`); err != nil {
		t.Fatal(err)
	}
	// The second login is damaged, the first is not.
	if _, err := s.ExecContext(ctx, `UPDATE asset_set_aside SET auth[2] = auth[1] || '00' WHERE asset_id = 1`); err != nil {
		t.Fatal(err)
	}
	before, rows := databaseState(t, s), setAsideRows(t, s)
	refused := func(what string, id, taskID int64, want string) {
		t.Helper()
		_, err := s.AssignSetAside(ctx, id, taskID, false)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "pw-") {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}
	refused("one damaged login", 1, 2, "login 2 of 2 cannot be decrypted")
	refused("unknown entry", 1000, 2, "no such set-aside entry")
	refused("unknown engagement", 2, 1000, "engagement 1000 does not exist")
	refused("extra that is no object", 50, 2, "not an object")
	refused("no identity", 51, 2, "ip requires ip")
	for name, keys := range map[string]CredentialKeys{"another key": {Current: testKey(2)}, "no key": {}} {
		s.SetCredentialKeys(keys)
		refused(name, 2, 2, "cannot be decrypted")
	}
	if databaseState(t, s) != before || !slices.Equal(setAsideRows(t, s), rows) {
		t.Error("a refused entry changed the database")
	}
	s.SetCredentialKeys(CredentialKeys{Current: testKey(2), Previous: testKey(1)})
	if _, err := s.AssignSetAside(ctx, 2, 2, false); err != nil {
		t.Fatal(err)
	}
	s.SetCredentialKeys(CredentialKeys{Current: testKey(2)})
	if got := assetData(t, s, 2, 2); fmt.Sprint(got["auth"]) != "[map[pass:pw-mx]]" {
		t.Errorf("logins sealed during a key change: %v, %v", got["auth"], got["auth_error"])
	}
}

// A delete locks the engagement, its assets and then the entries.
func TestAssignSetAsideLockOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := upgraded(t, CredentialKeys{}, recreatedEngagement)
	for _, tc := range []struct {
		what          string
		entry         int64
		first, second string
	}{
		{"engagement first", 1, `SELECT id FROM tasks WHERE id = 2 FOR UPDATE`, `SELECT 1 FROM assets a, asset_set_aside e WHERE a.id = 1 AND e.id = 1 FOR UPDATE NOWAIT`},
		{"asset before the entry", 3, `SELECT id FROM assets WHERE id = 3 FOR UPDATE`, `SELECT id FROM asset_set_aside WHERE id = 3 FOR UPDATE NOWAIT`},
		{"with inserts of the domain", 2, `SELECT pg_advisory_xact_lock(hashtextextended('subdomain 2 box.example', 0))`, `SELECT id FROM assets WHERE id = 2 FOR UPDATE NOWAIT`},
	} {
		tx, err := s.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, tc.first); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := s.AssignSetAside(ctx, tc.entry, 2, false); done <- err }()
		waitForLock(t, s)
		if _, err := tx.ExecContext(ctx, tc.second); err != nil {
			t.Errorf("%s: %v", tc.what, err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Errorf("%s: %v", tc.what, err)
		}
	}
}

func TestAssignSetAsideWhileInUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := databaseAt(t, 21)
	s.SetCredentialKeys(CredentialKeys{Current: testKey(1)})
	keep, _ := testEngagement(t, s, "keep")
	const rounds, entries = 15, 8
	for i := range rounds {
		gone, _ := testEngagement(t, s, "gone")
		ids := queryStrings(t, s, `INSERT INTO asset_set_aside (asset_id, reason, task_ids, asset, auth)
			SELECT g, 'shared', ARRAY[$1::bigint, $2], '{"type":"service","service_type":"http","url":"http://race.example/"}', ARRAY[jsonb_build_object('pass', $3::int * 100 + g)::text]
			FROM generate_series(1, $4::int) g RETURNING id::text`, keep, gone, i, entries)
		var wg sync.WaitGroup
		for w, text := range ids {
			var id int64
			_, _ = fmt.Sscan(text, &id)
			// Two for the same engagement: one login, whoever is first.
			for range 2 {
				wg.Go(func() {
					if _, err := s.AssignSetAside(ctx, id, keep, false); err != nil && !errors.Is(err, ErrNotSetAside) {
						t.Errorf("assign: %v", err)
					}
				})
			}
			wg.Go(func() {
				if _, err := s.AssignSetAside(ctx, id, gone, false); err != nil && !errors.Is(err, ErrNotSetAside) && err.Error() != fmt.Sprintf("engagement %d does not exist", gone) {
					t.Errorf("assign to the engagement being deleted: %v", err)
				}
			})
			wg.Go(func() {
				if _, err := s.InsertAsset(ctx, keep, tools.AssetInput{Type: AssetService, URL: "http://race.example/", Auth: []map[string]any{{"insert": i*100 + w}}}); err != nil {
					t.Errorf("insert: %v", err)
				}
			})
		}
		wg.Go(func() {
			if err := s.DeleteEngagement(ctx, gone); err != nil {
				t.Errorf("delete: %v", err)
			}
		})
		wg.Wait()
	}
	if got := setAsideRows(t, s); len(got) != 0 {
		t.Errorf("still set aside: %q", got)
	}
	got, _, err := s.ListAssets(ctx, tools.AssetFilter{TaskID: keep})
	if err != nil || len(got) != 1 {
		t.Fatalf("%d assets, %v", len(got), err)
	}
	if logins, _ := got[0].Data["auth"].([]any); len(logins) != 2*rounds*entries {
		t.Errorf("%d logins, want %d", len(logins), 2*rounds*entries)
	}
}

func TestPurgeSetAside(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := upgraded(t, CredentialKeys{}, recreatedEngagement)
	rows := setAsideRows(t, s)
	purge := func(ids []int64, dryRun bool, wantPurged int, wantLeft []string) {
		t.Helper()
		purged, err := s.PurgeSetAside(ctx, ids, dryRun)
		if (err != nil) != (wantPurged == 0) || len(purged) != wantPurged {
			t.Errorf("purge %v: %d entries, %v, want %d", ids, len(purged), err, wantPurged)
		}
		if got := setAsideRows(t, s); !slices.Equal(got, wantLeft) {
			t.Errorf("purge %v leaves %q, want %q", ids, got, wantLeft)
		}
	}
	purge([]int64{1, 1000}, false, 0, rows)
	purge([]int64{1, 2}, true, 2, rows)
	purge([]int64{1, 2}, false, 2, rows[2:])
	purge(nil, true, 4, rows[2:])
	purge(nil, false, 4, []string{})
}

// The delete takes the entries in the order they are stored, not by id.
func TestPurgeSetAsideWaitsForADelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := databaseAt(t, 21)
	taskID, _ := testEngagement(t, s, "delete")
	if _, err := s.ExecContext(ctx, `INSERT INTO asset_set_aside (id, asset_id, reason, task_ids, asset)
		SELECT 3 - g, g, 'shared', ARRAY[$1::bigint, 0], '{}' FROM generate_series(1, 2) g`, taskID); err != nil {
		t.Fatal(err)
	}
	blocker, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.ExecContext(ctx, `SELECT id FROM asset_set_aside WHERE id = 1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	purged, deleted := make(chan error, 1), make(chan error, 1)
	go func() { _, err := s.PurgeSetAside(ctx, nil, false); purged <- err }()
	waitForLocks(t, s, 1)
	go func() { deleted <- s.DeleteEngagement(ctx, taskID) }()
	waitForLocks(t, s, 2)
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(<-purged, <-deleted); err != nil {
		t.Error(err)
	}
}
