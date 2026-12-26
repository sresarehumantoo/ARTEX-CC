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

// A subdomain without a record type takes the first one it is given, but not
// one that another engagement gave its own.
func TestSubdomainRecordTypeStaysInItsEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	first, _ := testEngagement(t, s, "record type first")
	second, _ := testEngagement(t, s, "record type second")
	domain := fmt.Sprintf("www.own-type-%d.example", first)
	id, err := s.InsertAsset(ctx, first, tools.AssetInput{Type: AssetSubdomain, Domain: domain})
	if err != nil {
		t.Fatal(err)
	}
	before := assetData(t, s, first, id)
	if _, err := s.InsertAsset(ctx, second, tools.AssetInput{Type: AssetSubdomain, Domain: domain, RecordType: "CNAME", RecordValue: []string{"cdn.example"}}); err != nil {
		t.Fatal(err)
	}
	if after := assetData(t, s, first, id); !maps.EqualFunc(before, after, func(a, b any) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("data = %v, was %v", after, before)
	}
}

func TestInsertAssetWhileDeletingEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	keep, _ := testEngagement(t, s, "race keep")
	url := fmt.Sprintf("http://race-%d.example/", keep)
	const rounds, workers = 10, 6
	for i := range rounds {
		gone, _ := testEngagement(t, s, "race gone")
		var wg sync.WaitGroup
		for w := range workers {
			wg.Go(func() {
				// Fails once the engagement is gone.
				_, _ = s.InsertAsset(ctx, gone, tools.AssetInput{Type: AssetService, URL: url})
				if _, err := s.InsertAsset(ctx, keep, tools.AssetInput{Type: AssetService, URL: url, Auth: []map[string]any{{"pass": fmt.Sprintf("%d-%d", i, w)}}}); err != nil {
					t.Error(err)
				}
			})
		}
		if err := s.DeleteEngagement(ctx, gone); err != nil {
			t.Error(err)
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

	// Copied to another asset, an encrypted login does not decrypt.
	otherTask, _ := testEngagement(t, shared, "asset logins copy")
	copied, err := keyed.InsertAsset(ctx, otherTask, tools.AssetInput{Type: AssetService, URL: url})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shared.ExecContext(ctx, `UPDATE assets SET auth = $2::text[] WHERE id = $1`, copied, stringArray(auth[1:])); err != nil {
		t.Fatal(err)
	}
	if got := assetData(t, keyed, otherTask, copied); got["auth"] != nil || got["auth_error"] == nil {
		t.Errorf("copied login: auth = %v, auth_error = %v", got["auth"], got["auth_error"])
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
	for taskID, want := range map[int64]int{first: 2, second: 1, 0: 0} {
		companies, err := s.ListCompanies(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(companies, func(c tools.Company) bool { return c.ID == companyID })
		if i < 0 || companies[i].AssetCount != want {
			t.Errorf("engagement %d: %+v, want %d assets", taskID, companies, want)
		}
	}
}
