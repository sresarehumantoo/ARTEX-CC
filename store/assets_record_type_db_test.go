package store

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func TestSubdomainRecordTypes(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()

	type step func(t *testing.T, taskID int64, domain string)
	record := func(recordType string, values ...string) step {
		return func(t *testing.T, taskID int64, domain string) {
			t.Helper()
			if _, err := s.InsertAsset(ctx, taskID, tools.AssetInput{
				Type: AssetSubdomain, Domain: domain, RecordType: recordType, RecordValue: values,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	imported := func(recordType string, values ...any) step {
		return func(t *testing.T, taskID int64, domain string) {
			t.Helper()
			extra := map[string]any{"record_value": values}
			if recordType != "" {
				extra["record_type"] = recordType
			}
			importTask, _, err := s.ImportEngagementData(ctx, &tools.EngagementExport{
				Version: 1, Goal: "import record type",
				Assets: []map[string]any{{"id": float64(1), "type": AssetSubdomain, "domain": domain, "extra": extra}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ExecContext(ctx, `UPDATE assets SET task_ids = task_ids || $1::bigint WHERE $2 = ANY(task_ids)`, taskID, importTask); err != nil {
				t.Fatal(err)
			}
		}
	}
	stored := func(column any, extra string) step {
		return func(t *testing.T, taskID int64, domain string) {
			t.Helper()
			if _, err := s.ExecContext(ctx, `INSERT INTO assets(type, domain, task_ids, record_type, extra)
				VALUES ('subdomain', $1, ARRAY[$2::bigint], $3, $4)`, domain, taskID, column, extra); err != nil {
				t.Fatal(err)
			}
		}
	}

	const legacyA = `{"record_type":"a","record_value":["192.0.2.1"]}`
	for name, tt := range map[string]struct {
		steps []step
		want  []string // type and value of each asset, oldest first
	}{
		"two types":                          {steps: []step{record("A", "192.0.2.1"), record("CNAME", "cdn.invalid")}, want: []string{"A [192.0.2.1]", "CNAME [cdn.invalid]"}},
		"same type in another case":          {steps: []step{record("cname", "old.invalid"), record(" CNAME ", "new.invalid")}, want: []string{"CNAME [new.invalid]"}},
		"same type without a value":          {steps: []step{record("A", "192.0.2.1"), record("A")}, want: []string{"A [192.0.2.1]"}},
		"typed after untyped":                {steps: []step{record(""), record("A", "192.0.2.1"), record("MX", "mx.invalid")}, want: []string{"A [192.0.2.1]", "MX [mx.invalid]"}},
		"untyped after typed":                {steps: []step{record("MX", "mx.invalid"), record("A", "192.0.2.1"), record("")}, want: []string{"MX [mx.invalid]", "A [192.0.2.1]"}},
		"legacy, same type":                  {steps: []step{stored(nil, legacyA), record("A", "192.0.2.2")}, want: []string{"A [192.0.2.2]"}},
		"legacy, other type":                 {steps: []step{stored(nil, legacyA), record("CNAME", "cdn.invalid"), record("A")}, want: []string{"A [192.0.2.1]", "CNAME [cdn.invalid]"}},
		"legacy, untyped":                    {steps: []step{stored(nil, legacyA), record("")}, want: []string{"A [192.0.2.1]"}},
		"legacy, imported same type":         {steps: []step{stored(nil, legacyA), imported("A", "192.0.2.9")}, want: []string{"A [192.0.2.1]"}},
		"legacy, imported other type":        {steps: []step{stored(nil, legacyA), imported("AAAA", "2001:db8::1")}, want: []string{"A [192.0.2.1]", "AAAA [2001:db8::1]"}},
		"imported over untyped":              {steps: []step{record(""), imported("A", "192.0.2.9")}, want: []string{"A [192.0.2.9]"}},
		"imported untyped over typed":        {steps: []step{record("A", "192.0.2.1"), imported("")}, want: []string{"A [192.0.2.1]"}},
		"typed after untyped value":          {steps: []step{record("", "192.0.2.1"), record("CNAME", "cdn.invalid"), record("CNAME", "new.invalid")}, want: []string{"<nil> [192.0.2.1]", "CNAME [new.invalid]"}},
		"imported after untyped value":       {steps: []step{record("", "192.0.2.1"), imported("CNAME", "cdn.invalid")}, want: []string{"<nil> [192.0.2.1]", "CNAME [cdn.invalid]"}},
		"untyped value after typed":          {steps: []step{record("A", "192.0.2.1"), record("", "zzz"), record("", "yyy"), record("")}, want: []string{"A [192.0.2.1]", "<nil> [yyy]"}},
		"imported untyped value after typed": {steps: []step{record("A", "192.0.2.1"), imported("", "zzz"), imported("", "yyy")}, want: []string{"A [192.0.2.1]", "<nil> [zzz]"}},
		"untyped value after untyped":        {steps: []step{record(""), record("", "192.0.2.1"), record("MX", "mx.invalid")}, want: []string{"<nil> [192.0.2.1]", "MX [mx.invalid]"}},
		"legacy untyped value":               {steps: []step{stored(nil, `{"record_value":["192.0.2.1"]}`), record("A", "192.0.2.2")}, want: []string{"<nil> [192.0.2.1]", "A [192.0.2.2]"}},
		"legacy empty value":                 {steps: []step{stored(nil, `{"record_value":[]}`), record("A", "192.0.2.2")}, want: []string{"A [192.0.2.2]"}},
		"legacy, untyped value":              {steps: []step{stored(nil, legacyA), record("", "zzz")}, want: []string{"A [192.0.2.1]", "<nil> [zzz]"}},
		"legacy, imported untyped value":     {steps: []step{stored(nil, legacyA), imported("", "zzz")}, want: []string{"A [192.0.2.1]", "<nil> [zzz]"}},
		"legacy type with whitespace":        {steps: []step{stored(nil, `{"record_type":"\tA\u000b\r\n ","record_value":["192.0.2.1"]}`), record("A", "192.0.2.2"), record("MX", "mx.invalid")}, want: []string{"A [192.0.2.2]", "MX [mx.invalid]"}},
		"legacy beside a row of its type":    {steps: []step{stored(nil, legacyA), stored("A", `{"record_type":"A"}`), record("A", "192.0.2.3"), record("CNAME", "cdn.invalid")}, want: []string{"a [192.0.2.1]", "A [192.0.2.3]", "CNAME [cdn.invalid]"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			taskID, _ := testEngagement(t, s, "record-type")
			domain := fmt.Sprintf("www.record-type-%d-%d.invalid", taskID, time.Now().UnixNano())
			for _, step := range tt.steps {
				step(t, taskID, domain)
			}
			rows, err := s.QueryContext(ctx, `SELECT id FROM assets WHERE domain = $1 ORDER BY id`, domain)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			got := []string{}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				data := assetData(t, s, taskID, id)
				got = append(got, fmt.Sprint(data["record_type"], " ", data["record_value"]))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("assets = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestListAssetsMatchesRecordType(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "record-type-query")
	domain := fmt.Sprintf("record-type-query-%d.invalid", taskID)
	for _, in := range []tools.AssetInput{
		{Type: AssetSubdomain, Domain: "www." + domain, RecordType: "A"},
		{Type: AssetSubdomain, Domain: "www." + domain, RecordType: "cname"},
		{Type: AssetRootDomain, Domain: domain, RecordType: "mx"},
	} {
		if _, err := s.InsertAsset(ctx, taskID, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ExecContext(ctx, `INSERT INTO assets(type, domain, task_ids, extra)
		VALUES ('subdomain', $1, ARRAY[$2::bigint], '{"record_type":"cname\t"}')`, "old."+domain, taskID); err != nil {
		t.Fatal(err)
	}
	for dsl, want := range map[string]int{
		"record_type==CNAME": 2,
		"record_type==cname": 2,
		"record_type!=cname": 2,
		"record_type==MX":    1,
		"record_type=a":      3,
	} {
		_, total, err := s.ListAssets(ctx, tools.AssetFilter{DSL: dsl, TaskID: taskID})
		if err != nil {
			t.Errorf("%s: %v", dsl, err)
			continue
		}
		if total != want {
			t.Errorf("%s: got %d assets, want %d", dsl, total, want)
		}
	}
}

func TestConcurrentSubdomainInserts(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "record-type-race")
	for i := range 20 {
		domain := fmt.Sprintf("%d.record-type-race-%d.invalid", i, taskID)
		var wg sync.WaitGroup
		for _, recordType := range []string{"", "A", "CNAME", "", "A", "CNAME"} {
			wg.Go(func() {
				if _, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetSubdomain, Domain: domain, RecordType: recordType}); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		_, total, err := s.ListAssets(ctx, tools.AssetFilter{DSL: "domain==" + domain, TaskID: taskID})
		if err != nil {
			t.Fatal(err)
		}
		if total != 2 {
			t.Errorf("%s: %d assets, want one A and one CNAME", domain, total)
		}
	}
}
