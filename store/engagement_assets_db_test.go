package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// assetModel is what an engagement should have for one asset.
type assetModel struct {
	title  string
	techs  []string
	logins []string
}

// Random operations on several engagements that share hosts, each compared
// with a model that knows only its own.
func TestAssetsAreSeparatePerEngagement(t *testing.T) {
	t.Parallel()
	shared := testDB(t)
	s := &Store{DB: shared.DB, credentialKeys: CredentialKeys{Current: testKey(3)}}
	ctx := context.Background()
	seed := time.Now().UnixNano()
	r := rand.New(rand.NewSource(seed))
	run := fmt.Sprintf("iso%d.example", seed)

	input := func(n int) (tools.AssetInput, string) {
		host := fmt.Sprintf("h%d.%s", n/6, run)
		switch n % 6 {
		case 0:
			return tools.AssetInput{Type: AssetRootDomain, Domain: host}, host
		case 1:
			return tools.AssetInput{Type: AssetSubdomain, Domain: "www." + host, RecordType: "A"}, "www." + host
		case 2:
			return tools.AssetInput{Type: AssetIP, IP: fmt.Sprintf("192.0.2.%d", n)}, fmt.Sprintf("192.0.2.%d", n)
		case 3:
			return tools.AssetInput{Type: AssetService, URL: "https://" + host + "/"}, "https://" + host + "/"
		case 4:
			return tools.AssetInput{Type: AssetEndpoint, URL: "https://" + host + "/x", Method: "GET"}, "GET https://" + host + "/x"
		}
		return tools.AssetInput{Type: AssetApp, AppName: "app " + host}, "app " + host
	}

	models := map[int64]map[string]*assetModel{}
	explorations := map[int64]int64{}
	var ids []int64
	create := func() {
		taskID, expID := testEngagement(t, s, "separate")
		ids = append(ids, taskID)
		models[taskID], explorations[taskID] = map[string]*assetModel{}, expID
	}
	for range 4 {
		create()
	}

	observe := func(data map[string]any) assetModel {
		var m assetModel
		m.title, _ = data["page_title"].(string)
		switch v := data["technologies"].(type) {
		case []string:
			m.techs = slices.Sorted(slices.Values(v))
		}
		list, _ := data["auth"].([]any)
		for _, l := range list {
			login, _ := l.(map[string]any)
			m.logins = append(m.logins, fmt.Sprint(login["pass"]))
		}
		return m
	}
	check := func(op int) {
		t.Helper()
		summaries, err := s.ListEngagements(ctx)
		if err != nil {
			t.Fatal(err)
		}
		counts := map[int64]int{}
		for _, e := range summaries {
			counts[e.ID] = e.AssetCount
		}
		for _, taskID := range ids {
			want := map[string]assetModel{}
			for label, m := range models[taskID] {
				want[label] = assetModel{m.title, slices.Sorted(slices.Values(m.techs)), m.logins}
			}
			compare := func(where string, got map[string]assetModel) {
				t.Helper()
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("seed %d, operation %d, engagement %d, %s:\ngot  %+v\nwant %+v", seed, op, taskID, where, got, want)
				}
			}
			byLabel := func(assets []tools.Asset) map[string]assetModel {
				out := map[string]assetModel{}
				for _, a := range assets {
					out[a.Label] = observe(a.Data)
				}
				return out
			}
			list, total, err := s.ListAssets(ctx, tools.AssetFilter{TaskID: taskID, Limit: 1000})
			if err != nil {
				t.Fatal(err)
			}
			compare("list_assets", byLabel(list))
			untested, untestedTotal, err := s.ListUntestedAssets(ctx, taskID, "", 1000, 0)
			if err != nil {
				t.Fatal(err)
			}
			compare("list_untested_assets", byLabel(untested))
			gaps, err := s.ListCoverageGaps(ctx, taskID, explorations[taskID])
			if err != nil {
				t.Fatal(err)
			}
			compare("list_coverage_gaps", byLabel(gaps.UntargetedAssets))
			changes, err := s.ListChanges(ctx, explorations[taskID], taskID, tools.ChangeCursor{}, 1000)
			if err != nil {
				t.Fatal(err)
			}
			changed := map[string]assetModel{}
			for _, c := range changes {
				if c.Kind == "asset" {
					changed[c.Fields["label"].(string)] = observe(c.Fields["data"].(map[string]any))
				}
			}
			compare("list_changes", changed)
			byType, err := s.CountAssetsByType(ctx, taskID)
			if err != nil {
				t.Fatal(err)
			}
			sum := 0
			for _, n := range byType {
				sum += n
			}
			export, err := s.ExportEngagementData(ctx, taskID)
			if err != nil {
				t.Fatal(err)
			}
			for where, n := range map[string]int{"list_assets total": total, "untested total": untestedTotal, "report counts": sum,
				"list_engagements": counts[taskID], "export": len(export.Assets)} {
				if n != len(want) {
					t.Fatalf("seed %d, operation %d, engagement %d: %s = %d, want %d", seed, op, taskID, where, n, len(want))
				}
			}
		}
	}

	for op := range 400 {
		i := r.Intn(len(ids))
		taskID := ids[i]
		switch n := r.Intn(100); {
		case n < 93:
			in, label := input(r.Intn(18))
			m := models[taskID][label]
			if m == nil {
				m = &assetModel{}
				models[taskID][label] = m
			}
			mark := fmt.Sprintf("e%d-%d", taskID, op)
			if r.Intn(2) == 0 {
				in.PageTitle, m.title = mark, mark
			}
			if in.Type == AssetService && r.Intn(2) == 0 {
				in.Technologies = []string{mark}
				m.techs = append(m.techs, mark)
			}
			if r.Intn(3) == 0 {
				in.Auth = []map[string]any{{"user": "admin", "pass": mark}}
				m.logins = append(m.logins, mark)
			}
			if _, err := s.InsertAsset(ctx, taskID, in); err != nil {
				t.Fatal(err)
			}
		case n < 95:
			if err := s.CompleteEngagement(ctx, taskID, ""); err != nil {
				t.Fatal(err)
			}
		case n < 98:
			if err := s.DeleteEngagement(ctx, taskID); err != nil {
				t.Fatal(err)
			}
			delete(models, taskID)
			ids = slices.Delete(ids, i, i+1)
			create()
		default:
			export, err := s.ExportEngagementData(ctx, taskID)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(export)
			if err != nil {
				t.Fatal(err)
			}
			var bundle tools.EngagementExport
			if err := json.Unmarshal(raw, &bundle); err != nil {
				t.Fatal(err)
			}
			copyID, copyExp, err := s.ImportEngagementData(ctx, &bundle)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, copyID)
			explorations[copyID] = copyExp
			models[copyID] = map[string]*assetModel{}
			for label, m := range models[taskID] {
				models[copyID][label] = &assetModel{m.title, slices.Clone(m.techs), slices.Clone(m.logins)}
			}
		}
		if op%40 == 0 {
			check(op)
		}
	}
	check(400)
}

// A subdomain without a record type takes the first one it is given, looking
// only at the records of its own engagement.
func TestSubdomainRecordTypeStaysInItsEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	first, _ := testEngagement(t, s, "record type first")
	second, _ := testEngagement(t, s, "record type second")
	insert := func(taskID int64, domain, recordType string, value ...string) int64 {
		t.Helper()
		id, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetSubdomain, Domain: domain, RecordType: recordType, RecordValue: value})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	domain := fmt.Sprintf("www.own-type-%d.example", first)
	untyped := insert(first, domain, "")
	before := assetData(t, s, first, untyped)
	cname := insert(second, domain, "CNAME", "cdn.example")
	if after := assetData(t, s, first, untyped); !maps.EqualFunc(before, after, func(a, b any) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("data = %v, was %v", after, before)
	}
	if again := insert(second, domain, ""); again != cname {
		t.Errorf("without a type: asset %d, want the engagement's CNAME %d", again, cname)
	}
	if again := insert(first, domain, "CNAME", "own.example"); again != untyped {
		t.Errorf("the first type given is asset %d, want the untyped %d", again, untyped)
	}

	domain = "mail." + domain
	insert(first, domain, "MX", "mx.example")
	if got := assetData(t, s, second, insert(second, domain, "")); got["record_type"] != nil {
		t.Errorf("record_type = %v, taken from another engagement", got["record_type"])
	}
}

func TestInsertAssetWhileDeletingEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	keep, _ := testEngagement(t, s, "race keep")
	url := fmt.Sprintf("http://race-%d.example/", keep)
	companyID, err := s.GetOrCreateCompany(ctx, fmt.Sprintf("Race %d", keep), "")
	if err != nil {
		t.Fatal(err)
	}
	const rounds, workers = 20, 6
	for i := range rounds {
		gone, _ := testEngagement(t, s, "race gone")
		var wg sync.WaitGroup
		for w := range workers {
			wg.Go(func() {
				for j := range 5 {
					_, err := s.InsertAsset(ctx, gone, tools.AssetInput{Type: AssetService, URL: url, CompanyID: &companyID, Auth: []map[string]any{{"pass": fmt.Sprintf("%d-%d-%d", i, w, j)}}})
					if err != nil && err.Error() != fmt.Sprintf("engagement %d does not exist", gone) {
						t.Errorf("insert for the engagement being deleted: %v", err)
					}
				}
				if _, err := s.InsertAsset(ctx, keep, tools.AssetInput{Type: AssetService, URL: url, Auth: []map[string]any{{"pass": fmt.Sprintf("%d-%d", i, w)}}}); err != nil {
					t.Error(err)
				}
			})
		}
		time.Sleep(time.Duration(i) * time.Millisecond)
		if err := s.DeleteEngagement(ctx, gone); err != nil {
			t.Errorf("delete: %v", err)
		}
		wg.Wait()
		var left int
		if err := s.QueryRowContext(ctx, `SELECT count(*) FROM assets WHERE task_id = $1`, gone).Scan(&left); err != nil || left != 0 {
			t.Fatalf("%d assets of the deleted engagement, %v", left, err)
		}
	}
	assets, _, err := s.ListAssets(ctx, tools.AssetFilter{TaskID: keep, Limit: 10})
	if err != nil || len(assets) != 1 {
		t.Fatalf("%d assets, %v", len(assets), err)
	}
	if logins, _ := assets[0].Data["auth"].([]any); len(logins) != rounds*workers {
		t.Errorf("%d logins, want %d", len(logins), rounds*workers)
	}
}

func TestListAssetsWithoutEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "without engagement")
	id, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetIP, IP: "192.0.2.200"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []tools.AssetFilter{{ID: id}, {IDs: []int64{id}}, {DSL: "ip=192"}, {Limit: 10}} {
		if got, total, err := s.ListAssets(ctx, f); err != nil || len(got) != 0 || total != 0 {
			t.Errorf("%+v: %d assets of %d, %v", f, len(got), total, err)
		}
	}
}

func TestAssetLoginsAreEncrypted(t *testing.T) {
	t.Parallel()
	shared := testDB(t)
	withKeys := func(k CredentialKeys) *Store { return &Store{DB: shared.DB, credentialKeys: k} }
	plain, keyed := withKeys(CredentialKeys{}), withKeys(CredentialKeys{Current: testKey(1)})
	ctx := context.Background()
	taskID, _ := testEngagement(t, shared, "asset logins")
	url := fmt.Sprintf("http://logins-%d.example/", taskID)
	insert := func(s *Store, pass string) int64 {
		t.Helper()
		id, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetService, URL: url, Auth: []map[string]any{{"user": "admin", "pass": pass}}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	stored := func(id int64) []string {
		t.Helper()
		var auth stringArray
		if err := shared.QueryRowContext(ctx, `SELECT auth FROM assets WHERE id = $1`, id).Scan(&auth); err != nil {
			t.Fatal(err)
		}
		return auth
	}

	id := insert(plain, "hunter-one")
	insert(keyed, "hunter-one")
	insert(keyed, "hunter-two")
	auth := stored(id)
	if len(auth) != 2 || !strings.Contains(auth[0], "hunter-one") || !strings.HasPrefix(auth[1], boundPrefix) {
		t.Fatalf("stored = %q, want a plaintext and an encrypted login", auth)
	}
	want := []any{map[string]any{"user": "admin", "pass": "hunter-one"}, map[string]any{"user": "admin", "pass": "hunter-two"}}
	if got := assetData(t, keyed, taskID, id); !reflect.DeepEqual(got["auth"], want) || got["auth_error"] != nil {
		t.Errorf("auth = %v, auth_error = %v, want %v", got["auth"], got["auth_error"], want)
	}

	for name, s := range map[string]*Store{"no key": plain, "another key": withKeys(CredentialKeys{Current: testKey(2)})} {
		got := assetData(t, s, taskID, id)
		msg, _ := got["auth_error"].(string)
		if !reflect.DeepEqual(got["auth"], want[:1]) || !strings.HasPrefix(msg, "1 of 2 logins cannot be decrypted: ") {
			t.Errorf("%s: auth = %v, auth_error = %q", name, got["auth"], msg)
		}
	}
	insert(withKeys(CredentialKeys{Current: testKey(2)}), "hunter-three")
	if after := stored(id); len(after) != 3 || !slices.Equal(after[:2], auth) {
		t.Errorf("a login recorded with another key changed those it cannot read: %q", after)
	}

	// Copied to another asset, of the same engagement too, an encrypted login
	// does not decrypt.
	otherTask, _ := testEngagement(t, shared, "asset logins copy")
	for _, copyTask := range []int64{taskID, otherTask} {
		copied, err := keyed.InsertAsset(ctx, copyTask, tools.AssetInput{Type: AssetService, URL: url + "copy"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := shared.ExecContext(ctx, `UPDATE assets SET auth = $2::text[] WHERE id = $1`, copied, stringArray(auth[1:])); err != nil {
			t.Fatal(err)
		}
		if got := assetData(t, keyed, copyTask, copied); got["auth"] != nil || got["auth_error"] == nil {
			t.Errorf("copied login: auth = %v, auth_error = %v", got["auth"], got["auth_error"])
		}
	}

	var kept int
	if err := shared.QueryRowContext(ctx, `SELECT count(*) FROM assets a WHERE task_id = $1 AND (a.extra ? 'auth' OR (to_jsonb(a) - 'auth')::text LIKE '%hunter%')`, taskID).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept > 0 {
		t.Error("a login is stored outside auth")
	}

	for _, dsl := range []string{"hunter", `"hunter-one"`, "auth=hunter", "page_title=hunter", "admin"} {
		if got, total, err := keyed.ListAssets(ctx, tools.AssetFilter{TaskID: taskID, DSL: dsl}); err != nil || total != 0 {
			t.Errorf("%s finds %v, %v", dsl, got, err)
		}
	}
}

func TestListCompaniesCountsTheEngagementsAssets(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	first, _ := testEngagement(t, s, "company count")
	second, _ := testEngagement(t, s, "company count other")
	companyID, err := s.GetOrCreateCompany(ctx, fmt.Sprintf("Counted %d", first), "")
	if err != nil {
		t.Fatal(err)
	}
	for taskID, n := range map[int64]int{first: 2, second: 1} {
		for i := range n {
			if _, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetApp, AppName: fmt.Sprintf("app %d", i), CompanyID: &companyID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for taskID, want := range map[int64]int{first: 2, second: 1} {
		companies, err := s.ListCompanies(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		if len(companies) != 1 || companies[0].ID != companyID || companies[0].AssetCount != want {
			t.Errorf("engagement %d: %+v, want company %d with %d assets", taskID, companies, companyID, want)
		}
	}
}

func TestListCompaniesOfTheEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	company := func(name string) int64 {
		t.Helper()
		id, err := s.GetOrCreateCompany(ctx, fmt.Sprintf("%s %d", name, stamp), "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	own, scoped, pending, ofAsset, foreign := company("a own"), company("b scoped"), company("c pending"), company("d asset"), company("e foreign")
	task, err := s.CreateTask(ctx, "companies", "", "", &own)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := testEngagement(t, s, "other companies")
	for id, taskID := range map[int64]int64{scoped: task.ID, pending: task.ID, foreign: other} {
		if _, err := s.AddTaskScope(ctx, taskID, "company", fmt.Sprint(id), "", "manual"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ExecContext(ctx, `UPDATE task_scope SET pending = true WHERE task_id = $1 AND company_id = $2`, task.ID, pending); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertAsset(ctx, task.ID, tools.AssetInput{Type: AssetApp, AppName: "app", CompanyID: &ofAsset}); err != nil {
		t.Fatal(err)
	}
	for taskID, want := range map[int64][]int64{task.ID: {own, scoped, pending, ofAsset}, other: {foreign}, 0: nil} {
		companies, err := s.ListCompanies(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, c := range companies {
			got = append(got, c.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("companies of engagement %d = %v, want %v", taskID, got, want)
		}
	}
}

// An export can give auth as anything an older version stored.
func TestImportTakesLoginsOutOfExtra(t *testing.T) {
	t.Parallel()
	shared := testDB(t)
	s := &Store{DB: shared.DB, credentialKeys: CredentialKeys{Current: testKey(1)}}
	ctx := context.Background()
	login := map[string]any{"pass": "import-pw"}
	for name, tt := range map[string]struct {
		extra map[string]any
		want  []any
	}{
		"list":           {map[string]any{"auth": []any{login, nil, login, "x"}, "icp": "1"}, []any{login, "x"}},
		"object":         {map[string]any{"auth": login, "icp": "1"}, []any{login}},
		"text":           {map[string]any{"auth": "import-pw", "icp": "1"}, []any{"import-pw"}},
		"null":           {map[string]any{"auth": nil, "icp": "1"}, nil},
		"only nulls":     {map[string]any{"auth": []any{nil}, "icp": "1"}, nil},
		"unreadable":     {map[string]any{"auth_error": "1 of 1 logins cannot be decrypted", "icp": "1"}, nil},
		"one unreadable": {map[string]any{"auth": []any{login}, "auth_error": "1 of 2 logins cannot be decrypted", "icp": "1"}, []any{login}},
	} {
		taskID, _, err := s.ImportEngagementData(ctx, &tools.EngagementExport{Version: 1, Goal: "logins", Assets: []map[string]any{{"type": AssetIP, "ip": "192.0.2.1", "extra": tt.extra}}})
		if err != nil {
			t.Fatal(err)
		}
		assets, _, err := s.ListAssets(ctx, tools.AssetFilter{TaskID: taskID, Limit: 10})
		if err != nil || len(assets) != 1 {
			t.Fatalf("%s: %d assets, %v", name, len(assets), err)
		}
		var auth any = tt.want
		if tt.want == nil {
			auth = nil
		}
		if d := assets[0].Data; !reflect.DeepEqual(d["auth"], auth) || d["auth_error"] != nil || d["icp"] != "1" {
			t.Errorf("%s: data = %v, want auth %v", name, d, tt.want)
		}
		var extra string
		if err := s.QueryRowContext(ctx, `SELECT extra::text FROM assets WHERE task_id = $1`, taskID).Scan(&extra); err != nil || extra != `{"icp": "1"}` {
			t.Errorf("%s: extra = %s, %v", name, extra, err)
		}
	}
}
