package traffic

import (
	"strings"
	"testing"
)

func queryPlan(t *testing.T, tr *Traffic, q string, args ...any) string {
	t.Helper()
	rows, err := tr.db.Query("EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, detail)
	}
	return strings.Join(plan, "\n")
}

func TestHostQueriesUseHostTSIndex(t *testing.T) {
	tr := openTestTraffic(t)

	plan := queryPlan(t, tr, `SELECT id FROM exchanges WHERE host=? ORDER BY ts DESC LIMIT 3`, "a.example")
	if !strings.Contains(plan, "idx_ex_host_ts") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("host lookup should walk idx_ex_host_ts without a sort:\n%s", plan)
	}
	plan = queryPlan(t, tr, `SELECT host, COUNT(*) AS n, MAX(ts) AS last FROM exchanges GROUP BY host ORDER BY last DESC`)
	if !strings.Contains(plan, "COVERING INDEX idx_ex_host_ts") {
		t.Fatalf("Hosts() should read only idx_ex_host_ts:\n%s", plan)
	}
}

func TestRawTCPHostQueriesReadOnlyTheIndex(t *testing.T) {
	tr := openTestTraffic(t)
	for _, q := range []string{hostsSQL, `SELECT COUNT(*) FROM raw_tcp_streams WHERE host LIKE '%a%'`} {
		if plan := queryPlan(t, tr, q); !strings.Contains(plan, "raw_tcp_streams USING COVERING INDEX idx_raw_tcp_host_started") {
			t.Errorf("%s should not read the previews:\n%s", q, plan)
		}
	}
}

// A data directory from 0.15.0 has an index on host alone.
func TestOpenReplacesRawTCPHostIndex(t *testing.T) {
	dir := t.TempDir()
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.RecordRawTCPStream(RawTCPCapture{Host: "h", Port: 1}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`DROP INDEX idx_raw_tcp_host_started; CREATE INDEX idx_raw_tcp_host ON raw_tcp_streams(host)`); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	if tr, err = Open(dir, "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	var names string
	if err := tr.db.QueryRow(`SELECT group_concat(name) FROM (SELECT name FROM sqlite_master WHERE tbl_name='raw_tcp_streams' AND name LIKE 'idx_raw_tcp_host%')`).Scan(&names); err != nil || names != "idx_raw_tcp_host_started" {
		t.Errorf("host indexes = %q, %v", names, err)
	}
	if hosts, err := tr.Hosts(); err != nil || len(hosts) != 1 || hosts[0].TCPStreams != 1 {
		t.Errorf("Hosts = %+v, %v", hosts, err)
	}
}
