package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/mcpserver"
	"github.com/SREsAreHumanToo/ARTEX-CC/store"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// An engagement that is over shows the same when it is picked up again,
// whatever another one recorded on the same assets since.
func TestFinishedEngagementKeepsItsAssets(t *testing.T) {
	dsn := os.Getenv("ARTEX_TEST_PG")
	if dsn == "" {
		t.Skip("ARTEX_TEST_PG not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	for _, end := range []string{"completed", "failed", "left open"} {
		t.Run(end, func(t *testing.T) {
			run := fmt.Sprintf("%d", time.Now().UnixNano())
			host := "app." + run + ".example"
			first, firstExp, err := s.CreateEngagement(ctx, "first "+run, "")
			if err != nil {
				t.Fatal(err)
			}
			second, _, err := s.CreateEngagement(ctx, "second "+run, "")
			if err != nil {
				t.Fatal(err)
			}

			reg := tools.NewRegistry()
			tools.RegisterAll(reg, s, first, firstExp)
			srv := mcpserver.New(reg, mcpserver.WithEngagement(s, first, firstExp))
			calls := 0
			call := func(name string, args map[string]any) string {
				t.Helper()
				calls++
				msg, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0", "id": calls, "method": "tools/call",
					"params": map[string]any{"name": name, "arguments": args},
				})
				out, _ := json.Marshal(srv.MCPServer().HandleMessage(ctx, msg))
				var r struct {
					Result struct {
						IsError bool `json:"isError"`
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"result"`
				}
				if err := json.Unmarshal(out, &r); err != nil || r.Result.IsError || len(r.Result.Content) == 0 {
					t.Fatalf("%s: %s", name, out)
				}
				return r.Result.Content[0].Text
			}
			insert := func(who string, status int) []int64 {
				t.Helper()
				login := []map[string]any{{"user": who, "pass": who + "-secret"}}
				var res struct {
					Results []struct {
						ID int64 `json:"id"`
					} `json:"results"`
					Errors []any `json:"errors"`
				}
				out := call("insert_assets", map[string]any{"assets": []map[string]any{
					{"type": "root_domain", "domain": run + ".example", "icp": who},
					{"type": "subdomain", "domain": host, "ip": fmt.Sprintf("192.0.2.%d", status%200)},
					{"type": "subdomain", "domain": "www." + run + ".example", "record_type": map[string]string{"first": "", "second": "CNAME"}[who], "record_value": map[string][]string{"second": {"cdn." + run + ".example"}}[who]},
					{"type": "ip", "ip": "192.0.2.10", "bound_domains": []string{who + "." + run + ".example"}},
					{"type": "service", "url": "https://" + host + "/", "page_title": who + " portal", "status_code": status, "technologies": []string{who + "-tech"}, "auth": login},
					{"type": "service", "service_name": "ssh", "port": 22, "domain": host, "auth": login},
					{"type": "endpoint", "url": "https://" + host + "/login", "method": "POST", "params": []map[string]any{{"name": who}}},
					{"type": "app", "bundle_id": "example.app" + run, "app_name": who + " app", "description": who},
				}})
				if err := json.Unmarshal([]byte(out), &res); err != nil || len(res.Errors) > 0 || len(res.Results) != 8 {
					t.Fatalf("insert_assets: %s", out)
				}
				ids := make([]int64, len(res.Results))
				for i, r := range res.Results {
					ids[i] = r.ID
				}
				return ids
			}
			intent := func(asset int64) {
				t.Helper()
				call("add_intent", map[string]any{"intents": []map[string]any{{"summary": "probe the portal", "asset_ids": []int64{asset}, "priority": 5}}})
			}
			finding := func(asset int64, summary string) {
				t.Helper()
				call("report_finding", map[string]any{"vulnclass": "stored-xss", "severity": "high", "summary": summary,
					"asset_ids": []int64{asset}, "method": "GET", "path": "/", "distinct": true})
			}

			ids := insert("first", 201)
			intent(ids[4])
			call("record_fact", map[string]any{"facts": []map[string]any{{"summary": "login form", "asset_ids": []int64{ids[6]}}}})
			finding(ids[4], "stored XSS")
			call("record_coverage", map[string]any{"surface": "POST /login", "risk_area": "sqli", "outcome": "no_issue_found", "evidence": "tested"})
			switch end {
			case "completed":
				call("goal_met", map[string]any{"summary": "done"})
			case "failed":
				if err := s.SetTaskStatus(first, "failed"); err != nil {
					t.Fatal(err)
				}
			}

			volatile := regexp.MustCompile(`"exported_at":"[^"]*"|"changes_cursor":"[^"]*"|\*\*Generated at\*\*: [0-9 :-]*`)
			snapshot := func() map[string]string {
				t.Helper()
				out := map[string]string{}
				for label, c := range map[string]struct {
					tool string
					args map[string]any
				}{
					"list_assets":          {"list_assets", map[string]any{"dsl": "url!=none", "limit": 100}},
					"list_assets by id":    {"list_assets", map[string]any{"ids": ids}},
					"list_assets by title": {"list_assets", map[string]any{"dsl": "portal"}},
					"list_untested_assets": {"list_untested_assets", map[string]any{"page_size": 100}},
					"list_changes":         {"list_changes", map[string]any{"since": "2000-01-01T00:00:00Z", "limit": 200}},
					"list_coverage_gaps":   {"list_coverage_gaps", map[string]any{}},
					"export json":          {"export_engagement", map[string]any{"task_id": first}},
					"export csv":           {"export_engagement", map[string]any{"task_id": first, "format": "csv"}},
					"generate_report":      {"generate_report", map[string]any{}},
					"engagement_status":    {"engagement_status", map[string]any{}},
					"engagement_activity":  {"engagement_activity", map[string]any{"limit": 100}},
					"graph_overview":       {"graph_overview", map[string]any{}},
				} {
					out[label] = volatile.ReplaceAllString(call(c.tool, c.args), "")
				}
				list, err := s.ListEngagements(ctx)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range list {
					if e.ID == first {
						out["list_engagements"] = fmt.Sprintf("%+v", e)
					}
				}
				return out
			}
			before := snapshot()
			if !strings.Contains(before["list_assets"], "first-secret") || !strings.Contains(before["export json"], "first-secret") {
				t.Fatalf("the engagement does not show its own logins: %s", before["list_assets"])
			}

			call("switch_engagement", map[string]any{"task_id": second})
			theirs := insert("second", 404)
			insert("second", 500)
			intent(theirs[4])
			finding(theirs[4], "another XSS")
			for _, args := range []map[string]any{{"dsl": "url!=none", "limit": 100}, {"ids": ids}} {
				if out := call("list_assets", args); strings.Contains(out, "first") {
					t.Errorf("the second engagement sees the first one's details: %s", out)
				}
			}

			call("switch_engagement", map[string]any{"task_id": first})
			for name, after := range snapshot() {
				if after != before[name] {
					t.Errorf("%s changed:\nbefore %s\nafter  %s", name, before[name], after)
				}
			}
			if err := s.DeleteEngagement(ctx, second); err != nil {
				t.Fatal(err)
			}
			for name, after := range snapshot() {
				if after != before[name] {
					t.Errorf("%s changed when the other engagement was deleted:\nbefore %s\nafter  %s", name, before[name], after)
				}
			}
		})
	}
}
