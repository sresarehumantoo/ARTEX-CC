package main

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/store"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func TestAssetsSetAsideUsage(t *testing.T) {
	const dsn = "postgres://127.0.0.1:1/none?connect_timeout=1"
	for _, tc := range []struct {
		args, env string
		code      int
		want      string
	}{
		{"", "", 1, "usage: artex-cc assets set-aside"},
		{"--help", "", 0, "usage: artex-cc assets set-aside"},
		{"rekey", "", 1, "unknown assets command: rekey"},
		{"set-aside help", "", 0, "purge ID...|--all"},
		{"set-aside delete", "", 1, "unknown assets set-aside command: delete"},
		{"set-aside", "", 1, "--pg or ARTEX_PG is required"},
		{"set-aside --pg " + dsn, "", 1, "failed to open store"},
		{"set-aside --pg " + dsn, "zz", 1, "ARTEX_CREDENTIAL_KEY: not valid hex"},
		{"set-aside --pg x 1", "", 2, "unexpected argument: 1"},
		{"set-aside show", "", 2, "usage: artex-cc assets set-aside show ID"},
		{"set-aside show x", "", 2, `not the id of an entry: "x"`},
		{"set-aside assign 1", "", 2, "--task N"},
		{"set-aside assign --task 1", "", 2, "ID...|--all"},
		{"set-aside assign 1 --all --task 1", "", 2, "ID...|--all"},
		{"set-aside assign 0 --task 1", "", 2, "not the id of an entry"},
		{"set-aside purge", "", 2, "ID...|--all"},
		{"set-aside purge 1 --all", "", 2, "ID...|--all"},
		{"set-aside purge --all --force", "", 2, "not defined"},
	} {
		var stdout, stderr bytes.Buffer
		code := runAssets(context.Background(), strings.Fields(tc.args), func(k string) string {
			return map[string]string{"ARTEX_CREDENTIAL_KEY": tc.env}[k]
		}, &stdout, &stderr)
		if code != tc.code || !strings.Contains(stderr.String(), tc.want) || stdout.Len() > 0 {
			t.Errorf("assets %s = %d %q %q, want %d and %q", tc.args, code, stdout.String(), stderr.String(), tc.code, tc.want)
		}
	}
}

func TestAssetsSetAside(t *testing.T) {
	ctx := context.Background()
	admin, err := store.Open(ctx, testPGDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(testPGDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("artex_set_aside_cli_%d", time.Now().UnixNano())
	u.Path = "/" + name
	s, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		_, _ = admin.ExecContext(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
		admin.Close()
	})
	for _, goal := range []string{"recreated\n\x1b[31mgoal", "other goal"} {
		if _, _, err := s.CreateEngagement(ctx, goal, ""); err != nil {
			t.Fatal(err)
		}
	}
	const many = 500
	if _, err := s.ExecContext(ctx, `
		INSERT INTO asset_set_aside (asset_id, reason, task_ids, gone_task_ids, asset, auth) VALUES
			(1, 'former', '{1}', '{99}', '{"type":"ip","ip":"192.0.2.1"}', ARRAY['{"user":"u","pass":"pw-<&>"}', '"pw-2\u009b2J\u202e\ud83d\ude00\udb40\udc01"']),
			(2, 'shared', '{1,2}', '{}', '{"type":"service","service_type":"http","url":"http://shared.example/"}', ARRAY['"pw-3"']),
			(3, 'orphaned', '{}', '{99}', '{"type":"app","app_name":"Dead\u001b[2J\u009b app","extra":{"category":"old"}}', '{}'),
			(4, 'shared', '{2,1}', '{}', '{"type":"ip","ip":"192.0.2.4"}', ARRAY['"pw-4"']);
		INSERT INTO asset_set_aside (asset_id, reason, task_ids, asset, auth)
			SELECT 100 + g, 'former', '{1}', jsonb_build_object('type', 'subdomain', 'domain', 'h' || g || '.example'), ARRAY['"pw-many"'] FROM generate_series(1, `+fmt.Sprint(many)+`) g`); err != nil {
		t.Fatal(err)
	}
	key, other := strings.Repeat("01", 32), strings.Repeat("02", 32)
	if s.SetCredentialKeys(testCredentialKeys(t, key)); s.BackfillAssetAuth(ctx) != nil {
		t.Fatal("logins not encrypted")
	}

	env := map[string]string{"ARTEX_PG": u.String(), "ARTEX_CREDENTIAL_KEY": key}
	run := func(wantCode int, args string, want ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := runAssets(ctx, strings.Fields("set-aside "+args), func(k string) string { return env[k] }, &stdout, &stderr)
		out := stdout.String() + stderr.String()
		if code != wantCode {
			t.Errorf("%s = %d, want %d", args, code, wantCode)
		}
		squeezed := strings.Join(strings.Fields(out), " ")
		for _, w := range want {
			if !strings.Contains(squeezed, w) {
				t.Errorf("%s lacks %q:\n%.2000s", args, w, out)
			}
		}
		if strings.ContainsAny(out, "\x1b\u009b\u202e\U000e0001") {
			t.Errorf("%s prints a control character", args)
		}
		if !strings.Contains(args, "--logins") && (strings.Contains(out, "pw-") || strings.Contains(out, "enc:")) {
			t.Errorf("%s shows a login:\n%.2000s", args, out)
		}
		return out
	}

	run(0, "", "1 former 2 1 ip 192.0.2.1", "2 shared 1 1, 2 service http://shared.example/", "3 orphaned 0 - app Dead [2J app",
		"ENGAGEMENT GOAL 1 recreated [31mgoal 2 other goal", "504 entries with 504 logins")
	run(0, "show 1", "1 former 2 1 ip 192.0.2.1", "Deleted engagements that recorded it: 99", `"ip": "192.0.2.1"`)
	run(0, "show 3 --logins", `"category": "old"`)
	run(0, "show 1 --logins", `{"pass":"pw-<&>","user":"u"} "pw-2\u009b2J\u202e😀\udb40\udc01"`)
	run(1, "show 9999", "entry 9999: no such set-aside entry")
	run(0, "assign --all --task 2 --dry-run", "Left out: 1 entry with 0 logins that no engagement is named for. If they are engagement 2's, assign them by id.")
	env["ARTEX_CREDENTIAL_KEY"] = other
	run(1, "show 1 --logins", "entry 1: login 1 of 2 cannot be decrypted")
	run(1, "assign 1 3 --task 1", "Assigned 1 entry with 0 logins to engagement 1", "entry 1: login 1 of 2 cannot be decrypted", "1 not assigned")
	env["ARTEX_CREDENTIAL_KEY"] = key

	run(1, "assign 1 --task 77", "engagement 77 does not exist")
	run(1, "assign --all --task 77", "engagement 77 does not exist")
	run(1, "assign 9999 --task 1", "Assigned 0 entries", "entry 9999: no such set-aside entry")
	run(0, "assign 1 2 1 --task 1 --dry-run", "nothing was changed. 2 entries with 3 logins to assign to engagement 1",
		"1 entry with 1 login would stay set aside for the other engagements that recorded the asset (2)")
	run(0, "", "503 entries")
	run(0, "assign --task 1 --all", "Assigned 503 entries with 504 logins to engagement 1.",
		"2 entries with 2 logins stay set aside for the other engagements that recorded the asset (2)", "engagement 1 can get theirs")
	run(0, "assign --task 1 --all", "Assigned 0 entries with 0 logins")
	assets, total, err := s.ListAssets(ctx, tools.AssetFilter{TaskID: 1, DSL: `ip=="192.0.2.1"`})
	if err != nil || total != 1 || fmt.Sprint(assets[0].Data["auth"]) != "[map[pass:pw-<&> user:u] pw-2\u009b2J\u202e😀\U000e0001]" {
		t.Errorf("assigned asset: %+v, %v", assets, err)
	}

	run(1, "purge 2 9999", "nothing was deleted: entry 9999: no such set-aside entry")
	run(0, "purge 2 --dry-run", "2 shared 1 2 service http://shared.example/", "nothing was deleted. 1 entry with 1 login to delete")
	run(0, "purge 2", "2 shared 1 2 service http://shared.example/", "Deleted 1 entry with 1 login.")
	run(0, "", "4 shared 1 2 ip 192.0.2.4", "1 entry with 1 login")

	// Interrupted while it waits for a delete of the engagement.
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT id FROM tasks WHERE id = 2 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for waiting := false; !waiting && ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
			_ = s.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting)
		}
		cancel()
	}()
	var stdout, stderr bytes.Buffer
	if code := runAssets(interrupted, []string{"set-aside", "assign", "4", "--task", "2"}, func(k string) string { return env[k] }, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "stopped before the last entry: context canceled") {
		t.Errorf("an interrupted run = %d\n%s%s", code, stdout.String(), stderr.String())
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	run(0, "purge --all", "Deleted 1 entry with 1 login.")
	run(0, "purge --all", "Nothing is set aside.")
	run(0, "", "Nothing is set aside.")
}

func testCredentialKeys(t *testing.T, key string) store.CredentialKeys {
	t.Helper()
	keys, err := store.LoadCredentialKeys(func(name string) string {
		return map[string]string{"ARTEX_CREDENTIAL_KEY": key}[name]
	})
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestBashCompletesAssets(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for line, want := range map[string]string{
		"asse":                       "assets",
		"assets ":                    "set-aside",
		"assets set-aside ":          "show assign purge --pg",
		"assets set-aside show ":     "--logins --pg",
		"assets set-aside assign --": "--task --all --dry-run --pg",
		"assets set-aside purge 1 ":  "--all --dry-run --pg",
	} {
		words := strings.Split("artex-cc "+line, " ")
		script := bashCompletion + fmt.Sprintf("\nCOMP_WORDS=(\"$@\"); COMP_CWORD=%d; _artex_cc; echo \"${COMPREPLY[*]}\"", len(words)-1)
		out, err := exec.Command(bash, append([]string{"-c", script, "bash"}, words...)...).CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("%q completes to %q, %v, want %q", line, got, err, want)
		}
	}
}
