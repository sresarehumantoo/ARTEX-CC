package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func TestReportFindingExactDuplicateDB(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "fingerprint-tool")
	asset, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: "root_domain", Domain: fmt.Sprintf("fp-tool-%d.test", taskID)})
	if err != nil {
		t.Fatalf("InsertAsset: %v", err)
	}
	reg := tools.NewRegistry()
	tools.RegisterFindingTools(reg, s, taskID, expID)
	tool, _ := reg.Lookup("report_finding")
	report := func(in string) map[string]any {
		t.Helper()
		r, err := tool.Run(ctx, json.RawMessage(fmt.Sprintf(in, asset)))
		if err != nil || r.IsError {
			t.Fatalf("report_finding: %v %s", err, r.Content)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(r.Content), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	first := report(`{"vulnclass": "IDOR", "severity": "high", "summary": "Any profile by id", "evidence": "` + strings.Repeat("x", 600) + `",
		"asset_ids": [%d], "method": "GET", "path": "/api/users/7"}`)
	firstID, ok := first["finding_id"].(float64)
	if !ok {
		t.Fatalf("first report not recorded: %v", first)
	}
	dup := report(`{"vulnclass": "Insecure Direct Object Reference", "severity": "medium", "summary": "Other users' profiles",
		"asset_ids": [%d], "method": "get", "path": "https://app.test/api/users/{userId}"}`)
	if dup["duplicate_of"] != firstID || dup["node_id"] != first["node_id"] {
		t.Errorf("want duplicate_of %v, got %v", firstID, dup)
	}
	if existing, _ := dup["existing"].(map[string]any); existing["evidence_excerpt"] != strings.Repeat("x", 500) {
		t.Errorf("want the first 500 characters of the existing evidence, got %v", existing["evidence_excerpt"])
	}
	if other := report(`{"vulnclass": "IDOR", "severity": "high", "summary": "Delete any user", "asset_ids": [%d], "method": "DELETE", "path": "/api/users/7"}`); other["finding_id"] == nil {
		t.Errorf("another method was not recorded: %v", other)
	}

	alg := report(`{"vulnclass": "JWT", "severity": "critical", "summary": "alg none accepted", "asset_ids": [%d], "method": "GET", "path": "/api/me", "parameter": "Authorization"}`)
	if alg["finding_id"] == nil {
		t.Fatalf("not recorded: %v", alg)
	}
	secret := `{"vulnclass": "JWT", "severity": "high", "summary": "HMAC secret cracked", "asset_ids": [%d], "method": "GET", "path": "/api/me", "parameter": "authorization"`
	if refused := report(secret + `}`); refused["duplicate_of"] != alg["finding_id"] {
		t.Errorf("the same declared vulnclass and endpoint should point to %v, got %v", alg["finding_id"], refused)
	}
	distinct := report(secret + `, "distinct": true}`)
	if _, ok := distinct["finding_id"]; !ok {
		t.Errorf("distinct: true was not recorded: %v", distinct)
	}
	if _, ok := distinct["possible_duplicates"]; !ok {
		t.Errorf("distinct: true lost the possible_duplicates hint: %v", distinct)
	}

	findings, err := s.ListFindings(ctx, expID)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 4 {
		t.Errorf("%d findings recorded, want 4", len(findings))
	}
}
