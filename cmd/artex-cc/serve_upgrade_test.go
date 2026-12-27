package main

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/store"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// serve does in Go what the migrations leave to it, and says what was set aside.
func TestServeFinishesTheUpgrade(t *testing.T) {
	if args := os.Getenv("ARTEX_TEST_SERVE_UPGRADE_ARGS"); args != "" {
		cmdServe(strings.Fields(args))
		os.Exit(0)
	}
	ctx := context.Background()
	admin, err := store.Open(ctx, testPGDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	u, err := url.Parse(testPGDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("artex_serve_upgrade_%d", time.Now().UnixNano())
	u.Path = "/" + name
	s, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.Close()
		_, _ = admin.ExecContext(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	}()
	taskID, _, err := s.CreateEngagement(ctx, "upgrade", "")
	if err != nil {
		t.Fatal(err)
	}
	loc := tools.FindingLocation{Method: "GET", Path: "/"}
	if _, err := s.ExecContext(ctx, `INSERT INTO task_credentials (task_id, domain, username) VALUES ($1, 'BÜCHER.example', 'u')`, taskID); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO assets (id, type, service_type, url, task_id, auth) VALUES (70, 'service', 'http', 'HTTP://admin:pw-of-url@Box.example:80/', $1, '{"{\"pass\":\"pw-of-asset\"}"}')`,
		`INSERT INTO asset_set_aside (asset_id, reason, task_ids, asset, auth) VALUES (7, 'former', ARRAY[$1::bigint], '{}', '{"{\"pass\":\"pw-set-aside\"}"}')`,
		`INSERT INTO findings (id, task_id, vulnclass, asset_ids, method, path, fingerprint) VALUES (1, $1, 'xss', '[70]', 'GET', '/', '` + tools.FindingFingerprint("xss", []int64{7}, loc) + `')`,
	} {
		if _, err := s.ExecContext(ctx, q, taskID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ExecContext(ctx, `INSERT INTO finding_fingerprint_redo VALUES (1, '[7]')`); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestServeFinishesTheUpgrade$")
	cmd.Env = append(os.Environ(), "ARTEX_TEST_SERVE_UPGRADE_ARGS=--stdio --no-plugins --data "+t.TempDir(), "ARTEX_PG="+u.String(), "ARTEX_CREDENTIAL_KEY="+strings.Repeat("ab", 32))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("serve: %v\n%s", err, stderr.String())
	}
	var got string
	if err := s.QueryRowContext(ctx, `SELECT concat_ws(' ',
		(SELECT url FROM assets), (SELECT left(auth[1], 7) FROM assets), (SELECT left(auth[1], 7) FROM asset_set_aside),
		(SELECT string_agg(domain || '=' || left(password, 7), ',' ORDER BY domain) FROM task_credentials),
		(SELECT fingerprint FROM findings), COALESCE(to_regclass('finding_fingerprint_redo')::text, 'done'))`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "http://box.example/ enc:v2: enc:v2: box.example=enc:v2:,bücher.example= " + tools.FindingFingerprint("xss", []int64{70}, loc) + " done"; got != want {
		t.Errorf("after serve:\ngot  %s\nwant %s", got, want)
	}
	log := stderr.String()
	if !strings.Contains(log, "are set aside") || !strings.Contains(log, "artex-cc assets set-aside lists them") || !strings.Contains(log, fmt.Sprintf("entries=1 logins=1 engagements=%d", taskID)) {
		t.Errorf("no warning that names the engagement:\n%s", log)
	}
	if strings.Contains(log, "pw-") {
		t.Errorf("the log holds a login:\n%s", log)
	}
}
