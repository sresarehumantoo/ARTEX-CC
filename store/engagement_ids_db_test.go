package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/evidence"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
	"github.com/SREsAreHumanToo/ARTEX-CC/traffic"
)

func TestToolsRefuseOtherEngagementsIDs(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "engagement-ids")
	otherTask, otherExp := testEngagement(t, s, "engagement-ids-other")

	tr, err := traffic.Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	if _, err := tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
		VALUES('ex-1',1,'t','GET','/api/me','http://t/api/me',200,'application/json',0,0,'')`); err != nil {
		t.Fatal(err)
	}
	es := evidence.NewStore(t.TempDir())
	reg := tools.NewRegistry()
	tools.RegisterAll(reg, s, taskID, expID)
	tools.RegisterEvidenceTools(reg, es, s, taskID, expID, tools.ExecConfig{}, nil)
	tools.RegisterTrafficTools(reg, tr, s, taskID, expID, nil)
	run := func(name string, in map[string]any) tools.Result {
		t.Helper()
		tool, ok := reg.Lookup(name)
		if !ok {
			t.Fatalf("%s not registered", name)
		}
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		r, err := tool.Run(ctx, raw)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	node := func(exp int64, kind string) int64 {
		t.Helper()
		state := "open"
		if kind == KindFact {
			state = "confirmed"
		}
		id, err := s.AddNode(ctx, exp, kind, map[string]any{"summary": kind, "text": kind}, 5, state, "agent", nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	finding := func(task, exp int64) (int64, int64) {
		t.Helper()
		id, nodeID, err := s.AddFinding(ctx, tools.FindingInput{TaskID: task, ExplorationID: exp, VulnClass: "idor", Severity: "high", Summary: "idor", Evidence: "proof"})
		if err != nil {
			t.Fatal(err)
		}
		return id, nodeID
	}
	snapshot := func(task, exp int64) string {
		t.Helper()
		var out string
		if err := s.QueryRowContext(ctx, `SELECT json_build_array(
			(SELECT json_agg(n ORDER BY n.id) FROM exploration_nodes n WHERE n.exploration_id = $2),
			(SELECT json_agg(e ORDER BY e.src_id, e.rel, e.dst_id) FROM exploration_edges e WHERE e.exploration_id = $2),
			(SELECT json_agg(f ORDER BY f.id) FROM findings f WHERE f.task_id = $1),
			(SELECT json_agg(b ORDER BY b.id) FROM finding_traffic_bindings b JOIN findings f ON f.id = b.finding_id WHERE f.task_id = $1))::text`,
			task, exp).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	goal, fact, intent := node(expID, KindGoal), node(expID, KindFact), node(expID, KindIntent)
	own, ownNode := finding(taskID, expID)
	otherGoal, otherFact, otherIntent := node(otherExp, KindGoal), node(otherExp, KindFact), node(otherExp, KindIntent)
	other, otherNode := finding(otherTask, otherExp)
	otherMerged, _ := finding(otherTask, otherExp)
	if _, err := s.MergeFindings(ctx, otherTask, other, []int64{otherMerged}); err != nil {
		t.Fatal(err)
	}
	otherDone, err := s.AddNode(ctx, otherExp, KindIntent, map[string]any{"summary": "done"}, 5, "done", "agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	content := base64.StdEncoding.EncodeToString([]byte("poc"))

	before, otherBefore := snapshot(taskID, expID), snapshot(otherTask, otherExp)
	for _, c := range []struct {
		tool string
		id   int64
		args func(id int64) map[string]any
	}{
		{"node_detail", otherNode, func(id int64) map[string]any { return map[string]any{"id": id} }},
		{"prove_goal", otherGoal, func(id int64) map[string]any { return map[string]any{"goal_id": id, "evidence_id": ownNode} }},
		{"prove_goal", otherNode, func(id int64) map[string]any { return map[string]any{"goal_id": goal, "evidence_id": id} }},
		{"start_intent", otherIntent, func(id int64) map[string]any { return map[string]any{"node_id": id, "owner": "sess-a"} }},
		{"complete_intent", otherIntent, func(id int64) map[string]any {
			return map[string]any{"node_id": id, "result": "done", "owner": "sess-a"}
		}},
		{"cancel_intent", otherIntent, func(id int64) map[string]any {
			return map[string]any{"node_id": id, "reason": "stale", "owner": "sess-a"}
		}},
		{"start_intent", otherDone, func(id int64) map[string]any { return map[string]any{"node_id": id, "owner": "sess-a"} }},
		{"complete_intent", otherDone, func(id int64) map[string]any {
			return map[string]any{"node_id": id, "result": "done", "owner": "sess-a"}
		}},
		{"cancel_intent", otherDone, func(id int64) map[string]any {
			return map[string]any{"node_id": id, "reason": "stale", "owner": "sess-a"}
		}},
		{"add_intent", otherFact, func(id int64) map[string]any { return map[string]any{"summary": "next", "parent_ids": []int64{id}} }},
		{"add_intent", otherGoal, func(id int64) map[string]any { return map[string]any{"summary": "next", "parent_ids": []int64{id}} }},
		{"record_fact", otherIntent, func(id int64) map[string]any {
			return map[string]any{"facts": []map[string]any{{"summary": "seen", "intent_id": id}}}
		}},
		{"report_finding", otherIntent, func(id int64) map[string]any {
			return map[string]any{"vulnclass": "xss", "severity": "low", "summary": "xss", "intent_id": id}
		}},
		{"dismiss_finding", other, func(id int64) map[string]any { return map[string]any{"finding_id": id, "reason": "false positive"} }},
		{"merge_findings", other, func(id int64) map[string]any {
			return map[string]any{"primary_id": id, "finding_ids": []int64{id, own}}
		}},
		{"merge_findings", other, func(id int64) map[string]any {
			return map[string]any{"primary_id": own, "finding_ids": []int64{own, id}}
		}},
		{"merge_findings", otherMerged, func(id int64) map[string]any {
			return map[string]any{"primary_id": id, "finding_ids": []int64{id, own}}
		}},
		{"bind_finding_traffic", other, func(id int64) map[string]any { return map[string]any{"finding_id": id, "snapshot_id": "ex-1"} }},
		{"save_evidence", other, func(id int64) map[string]any {
			return map[string]any{"finding_id": id, "kind": "other", "filename": "poc.txt", "content_base64": content}
		}},
		{"capture_command_output", other, func(id int64) map[string]any { return map[string]any{"finding_id": id, "command": "true"} }},
	} {
		errOf := func(id int64) string {
			t.Helper()
			r := run(c.tool, c.args(id))
			if !r.IsError {
				t.Errorf("%s accepted id %d: %s", c.tool, id, r.Content)
			}
			return strings.ReplaceAll(r.Content, strconv.FormatInt(id, 10), "ID")
		}
		if foreign, missing := errOf(c.id), errOf(c.id+1_000_000); foreign != missing {
			t.Errorf("%s: other engagement's id gets %q, a missing id %q", c.tool, foreign, missing)
		}
	}
	if after := snapshot(otherTask, otherExp); after != otherBefore {
		t.Errorf("refused calls changed the other engagement:\nbefore %s\nafter  %s", otherBefore, after)
	}
	if after := snapshot(taskID, expID); after != before {
		t.Errorf("refused calls changed this engagement:\nbefore %s\nafter  %s", before, after)
	}
	if saved, err := es.List(ctx, taskID, nil); err != nil || len(saved) != 0 {
		t.Errorf("refused calls saved evidence: %v, %v", saved, err)
	}

	merged, _ := finding(taskID, expID)
	dismissed, _ := finding(taskID, expID)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"node_detail", map[string]any{"id": ownNode}},
		{"add_intent", map[string]any{"summary": "next", "parent_ids": []int64{fact}}},
		{"start_intent", map[string]any{"node_id": intent, "owner": "sess-a"}},
		{"record_fact", map[string]any{"facts": []map[string]any{{"summary": "seen", "intent_id": intent}}}},
		{"report_finding", map[string]any{"vulnclass": "xss", "severity": "low", "summary": "xss", "intent_id": intent}},
		{"complete_intent", map[string]any{"node_id": intent, "result": "done", "owner": "sess-a"}},
		{"cancel_intent", map[string]any{"node_id": node(expID, KindIntent), "reason": "stale", "owner": "sess-a"}},
		{"prove_goal", map[string]any{"goal_id": goal, "evidence_id": ownNode}},
		{"bind_finding_traffic", map[string]any{"finding_id": own, "snapshot_id": "ex-1"}},
		{"save_evidence", map[string]any{"finding_id": own, "kind": "other", "filename": "poc.txt", "content_base64": content}},
		{"capture_command_output", map[string]any{"finding_id": own, "command": "true"}},
		{"merge_findings", map[string]any{"primary_id": own, "finding_ids": []int64{own, merged}}},
		{"dismiss_finding", map[string]any{"finding_id": dismissed, "reason": "false positive"}},
	} {
		if r := run(c.tool, c.args); r.IsError {
			t.Errorf("%s on this engagement's ids: %s", c.tool, r.Content)
		}
	}
	if after := snapshot(otherTask, otherExp); after != otherBefore {
		t.Errorf("calls on this engagement changed the other one:\nbefore %s\nafter  %s", otherBefore, after)
	}
}

func TestRecordCoverageRenewsOnlyThisEngagementsClaims(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "engagement-ids-renew")
	_, otherExp := testEngagement(t, s, "engagement-ids-renew-other")
	reg := tools.NewRegistry()
	tools.RegisterAll(reg, s, taskID, expID)
	tool, _ := reg.Lookup("record_coverage")
	holder, err := tools.ClaimOwner(ctx, "sess-a")
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name    string
		exp     int64
		renewed bool
	}{{"other engagement's", otherExp, false}, {"this engagement's", expID, true}} {
		intent := addIntent(t, s, c.exp, c.name)
		if _, err := s.ClaimIntent(ctx, c.exp, intent, holder, time.Minute); err != nil {
			t.Fatal(err)
		}
		in, _ := json.Marshal(map[string]any{"surface": "/login", "risk_area": "sqli", "outcome": "needs_follow_up", "intent_id": intent, "owner": "sess-a"})
		if r, err := tool.Run(ctx, in); err != nil || r.IsError {
			t.Fatalf("record_coverage: %v %+v", err, r)
		}
		_, expires := claimExpiry(t, s, intent)
		if renewed := time.Until(expires.Time) > 2*time.Minute; renewed != c.renewed {
			t.Errorf("%s intent: claim expires in %s, renewed %v, want %v", c.name, time.Until(expires.Time), renewed, c.renewed)
		}
	}
}

func TestStoreWritesRefuseOtherEngagementsIDs(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "engagement-ids-store")
	otherTask, otherExp := testEngagement(t, s, "engagement-ids-store-other")

	goal, err := s.AddNode(ctx, expID, KindGoal, map[string]any{"text": "g"}, 5, "open", "agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	own, ownNode, err := s.AddFinding(ctx, tools.FindingInput{TaskID: taskID, ExplorationID: expID, VulnClass: "idor", Severity: "high", Summary: "idor"})
	if err != nil {
		t.Fatal(err)
	}
	otherGoal, err := s.AddNode(ctx, otherExp, KindGoal, map[string]any{"text": "g"}, 5, "open", "agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherIntent, err := s.AddNode(ctx, otherExp, KindIntent, map[string]any{"summary": "i"}, 5, "open", "agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, otherNode, err := s.AddFinding(ctx, tools.FindingInput{TaskID: otherTask, ExplorationID: otherExp, VulnClass: "idor", Severity: "high", Summary: "idor"})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.ProveGoal(ctx, expID, otherGoal, ownNode); err == nil {
		t.Error("ProveGoal accepted another engagement's goal")
	}
	if err := s.ProveGoal(ctx, expID, goal, otherNode); err == nil {
		t.Error("ProveGoal accepted another engagement's evidence")
	}
	recordOn(t, s, otherExp, otherIntent, `C:\other.conf`)
	if _, err := s.ClaimIntent(ctx, expID, otherIntent, "sess-a", time.Hour); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("ClaimIntent of another engagement's intent: %v", err)
	}
	if changes, err := s.ListTargetChanges(ctx, otherExp, true); err != nil || len(changes) != 1 || changes[0].MaxUnownedSeconds != 0 {
		t.Errorf("other engagement's target changes = %+v, %v", changes, err)
	}
	if err := s.UpdateNodeFields(ctx, expID, otherIntent, "done", map[string]any{"result": "x"}); !errors.Is(err, tools.ErrNodeNotFound) {
		t.Errorf("UpdateNodeFields of another engagement's intent: %v", err)
	}
	res, err := s.AddIntents(ctx, expID, []tools.IntentInput{{Summary: "next", Priority: 5, ParentIDs: []int64{otherNode}}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Errors[0] != fmt.Sprintf("parent_id %d does not exist", otherNode) {
		t.Errorf("AddIntents with another engagement's parent: %+v", res)
	}
	if err := s.DismissFinding(ctx, taskID, other, "false positive"); err == nil {
		t.Error("DismissFinding accepted another engagement's finding")
	}
	if _, err := s.MergeFindings(ctx, taskID, own, []int64{other}); err == nil {
		t.Error("MergeFindings accepted another engagement's finding")
	}
	legacy, _, err := s.AddFinding(ctx, tools.FindingInput{TaskID: taskID, ExplorationID: expID, VulnClass: "xss", Severity: "low", Summary: "xss"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecContext(ctx, `UPDATE findings SET merged_into = $1 WHERE id = $2`, other, legacy); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("primary finding %d was merged into finding %d, which is not a finding of this engagement", legacy, other)
	if _, err := s.MergeFindings(ctx, taskID, legacy, []int64{own}); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("MergeFindings into a finding merged across engagements: %v", err)
	}
	if err := s.BindFindingTraffic(ctx, taskID, other, "ex-1", "proof", "", 0); err == nil {
		t.Error("BindFindingTraffic accepted another engagement's finding")
	}
	if exists, err := s.FindingExists(ctx, taskID, other); err != nil || exists {
		t.Errorf("FindingExists of another engagement's finding = %v, %v", exists, err)
	}

	if n, err := s.NodeDetail(ctx, otherGoal); err != nil || n.State != "open" {
		t.Errorf("other engagement's goal = %+v, %v", n, err)
	}
	if n, err := s.NodeDetail(ctx, otherIntent); err != nil || n.State != "open" || n.Payload["result"] != nil {
		t.Errorf("other engagement's intent = %+v, %v", n, err)
	}
	if owner, exp := claimExpiry(t, s, otherIntent); owner != "" || exp.Valid {
		t.Errorf("other engagement's intent claimed by %q until %v", owner, exp)
	}
	if f, err := s.GetFinding(other); err != nil || f.Dismissed || f.MergedInto != nil {
		t.Errorf("other engagement's finding = %+v, %v", f, err)
	}
	if bindings, err := s.ListFindingTraffic(ctx, other); err != nil || len(bindings) != 0 {
		t.Errorf("other engagement's finding bindings = %v, %v", bindings, err)
	}
	if edges, err := s.Edges(ctx, expID, 0); err != nil || len(edges) != 0 {
		t.Errorf("this engagement's edges = %v, %v", edges, err)
	}
}
