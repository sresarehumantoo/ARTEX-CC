package store

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func companyMatches(t *testing.T, s *Store, taskID, companyID int64) (equal, notEqual, untested []int64) {
	t.Helper()
	ctx := context.Background()
	ids := func(assets []tools.Asset, err error) []int64 {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, a := range assets {
			out = append(out, a.ID)
		}
		slices.Sort(out)
		return out
	}
	list := func(dsl string) []int64 {
		t.Helper()
		assets, _, err := s.ListAssets(ctx, tools.AssetFilter{DSL: dsl, TaskID: taskID})
		return ids(assets, err)
	}
	assets, _, err := s.ListUntestedAssets(ctx, taskID, "", 50, 0)
	return list(fmt.Sprintf("company_id=%d", companyID)), list(fmt.Sprintf("company_id!=%d", companyID)), ids(assets, err)
}

func TestInsertAssetCompany(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "asset-company")
	name := fmt.Sprintf("Asset Company %d", taskID)
	companyID, err := s.GetOrCreateCompany(ctx, name, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTaskScope(ctx, taskID, "company", name, "", "manual"); err != nil {
		t.Fatal(err)
	}
	record := func(app string, company *int64) int64 {
		t.Helper()
		id, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetApp, AppName: fmt.Sprintf("%s-%d", app, taskID), CompanyID: company})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	check := func(step string, companyID int64, wantEqual, wantNotEqual, wantUntested []int64) {
		t.Helper()
		equal, notEqual, untested := companyMatches(t, s, taskID, companyID)
		if !slices.Equal(equal, wantEqual) || !slices.Equal(notEqual, wantNotEqual) || !slices.Equal(untested, wantUntested) {
			t.Errorf("%s: company_id= %v, company_id!= %v, untested %v, want %v, %v, %v",
				step, equal, notEqual, untested, wantEqual, wantNotEqual, wantUntested)
		}
	}

	shop := record("shop", &companyID)
	missing := int64(1) << 40
	stray := record("stray", &missing)
	check("inserted", companyID, []int64{shop}, []int64{stray}, []int64{shop, stray})
	check("company that does not exist", missing, []int64{}, []int64{shop, stray}, []int64{shop, stray})

	record("shop", nil)
	check("recorded again without a company", companyID, []int64{shop}, []int64{stray}, []int64{shop, stray})

	if _, err := s.ExecContext(ctx, `UPDATE assets SET company_source = 'scope' WHERE id = $1`, shop); err != nil {
		t.Fatal(err)
	}
	record("shop", &missing)
	check("known company, then an unknown one", companyID, []int64{shop}, []int64{stray}, []int64{shop, stray})
	if got := assetData(t, s, taskID, stray); got["company_id"] != nil || got["unverified_company_id"] != float64(missing) {
		t.Errorf("data = %v, want only unverified_company_id %d", got, missing)
	}
	var source, extra string
	if err := s.QueryRowContext(ctx, `SELECT company_source, extra::text FROM assets WHERE id = $1`, shop).Scan(&source, &extra); err != nil {
		t.Fatal(err)
	}
	if source != "scope" || extra != "{}" {
		t.Errorf("company_source = %s, extra = %s, want scope and {}", source, extra)
	}

	record("stray", &companyID)
	check("unknown company, then a known one", companyID, []int64{shop, stray}, []int64{}, []int64{shop, stray})
	for _, id := range []int64{shop, stray} {
		if got := assetData(t, s, taskID, id); got["company_id"] != companyID || got["unverified_company_id"] != nil {
			t.Errorf("asset %d: data = %v, want only company_id %d", id, got, companyID)
		}
	}
}

// The steps of #777 with an id no company has yet.
func TestCompanyCreatedLaterDoesNotTakeAsset(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "company-later")
	later := time.Now().UnixNano()
	id, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: AssetApp, AppName: fmt.Sprintf("later-%d", taskID), CompanyID: &later})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecContext(ctx, `INSERT INTO companies(id, name, nkey) VALUES ($1, $2, $2)`, later, fmt.Sprintf("later company %d", taskID)); err != nil {
		t.Fatal(err)
	}
	equal, notEqual, _ := companyMatches(t, s, taskID, later)
	if len(equal) != 0 || !slices.Equal(notEqual, []int64{id}) {
		t.Errorf("company_id= %v, company_id!= %v, want none and %d", equal, notEqual, id)
	}
}

// Not parallel: the migration updates assets across the whole database.
func TestMigrationUnverifiesAssetCompany(t *testing.T) {
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "unverified-company")
	companyID, err := s.GetOrCreateCompany(ctx, fmt.Sprintf("Unverified Company %d", taskID), "")
	if err != nil {
		t.Fatal(err)
	}
	stored := func(company any, extra string) int64 {
		t.Helper()
		var id int64
		if err := s.QueryRowContext(ctx, `INSERT INTO assets(type, app_name, task_ids, company_id, extra)
			VALUES ('app', $1, ARRAY[$2::bigint], $3, $4) RETURNING id`,
			fmt.Sprintf("unverified-%d-%d", taskID, time.Now().UnixNano()), taskID, company, extra).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	want := map[int64]string{
		stored(nil, fmt.Sprintf(`{"company_id": %d, "icp": "x"}`, companyID)): fmt.Sprintf(`{"icp": "x", "unverified_company_id": %d}`, companyID),
		stored(nil, `{"company_id": 1e300}`):                                  "",
		stored(nil, `{"company_id": "n/a"}`):                                  `{"unverified_company_id": "n/a"}`,
		stored(nil, `{"company_id": null}`):                                   `{"unverified_company_id": null}`,
		stored(nil, `{"company_id": [{"id": 1}]}`):                            `{"unverified_company_id": [{"id": 1}]}`,
		stored(companyID, `{"company_id": 7, "icp": "x"}`):                    `{"icp": "x"}`,
		stored(nil, `{"icp": "x"}`):                                           `{"icp": "x"}`,
		stored(nil, `["company_id"]`):                                         `["company_id"]`,
		stored(nil, `"company_id"`):                                           `"company_id"`,
	}

	sqlText, err := fs.ReadFile(migrationsFS(), "0019_unverified_asset_company.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.ExecContext(ctx, string(sqlText)); err != nil {
			t.Fatal(err)
		}
		companies := 0
		for id, extra := range want {
			var got string
			var company *int64
			if err := s.QueryRowContext(ctx, `SELECT extra::text, company_id FROM assets WHERE id = $1`, id).Scan(&got, &company); err != nil {
				t.Fatal(err)
			}
			if extra != "" && got != extra {
				t.Errorf("asset %d: extra = %s, want %s", id, got, extra)
			}
			if company != nil {
				companies++
			}
		}
		if companies != 1 {
			t.Errorf("%d assets have a company, want only the one that had it before", companies)
		}
	}
}

func TestExportLeavesOutOtherClientsCompany(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskB, _ := testEngagement(t, s, "export-client-b")
	name := fmt.Sprintf("ClientB %d", taskB)
	secret := fmt.Sprintf("secret-b-%d.com", taskB)
	companyID, err := s.GetOrCreateCompany(ctx, name, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, invalid, errs, err := s.AddCompanyScope(ctx, companyID, []string{secret}, "client list"); err != nil || invalid != 0 {
		t.Fatalf("AddCompanyScope: %v %v", errs, err)
	}
	if _, err := s.AddTaskScope(ctx, taskB, "company", name, "", "manual"); err != nil {
		t.Fatal(err)
	}
	other, _ := testEngagement(t, s, "export-other-client")
	own, _ := testEngagement(t, s, "export-own-company")
	if _, err := s.ExecContext(ctx, `UPDATE tasks SET company_id = $1 WHERE id = $2`, companyID, own); err != nil {
		t.Fatal(err)
	}
	shared := tools.AssetInput{Type: AssetApp, AppName: fmt.Sprintf("shared-%d", taskB)}
	for _, task := range []int64{taskB, other, own} {
		in := shared
		if task == taskB {
			in.CompanyID = &companyID
		}
		if _, err := s.InsertAsset(ctx, task, in); err != nil {
			t.Fatal(err)
		}
	}

	for task, linked := range map[int64]bool{taskB: true, other: false, own: true} {
		export, err := s.ExportEngagementData(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(export)
		if err != nil {
			t.Fatal(err)
		}
		if len(export.Assets) != 1 {
			t.Fatalf("task %d: %d assets, want 1", task, len(export.Assets))
		}
		_, hasID := export.Assets[0]["company_id"]
		if hasName := strings.Contains(string(raw), name); hasID != linked || hasName != linked || strings.Contains(string(raw), secret) != linked {
			t.Errorf("task %d: company in export = %v, on the asset = %v, want %v: %s", task, hasName, hasID, linked, raw)
		}
	}
}

func TestImportMapsOnlyExportedAssetCompany(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	app := fmt.Sprintf("import-company-%d", time.Now().UnixNano())
	data := &tools.EngagementExport{
		Version: 1, Goal: "import company",
		Companies: []map[string]any{{"id": float64(7), "name": app}},
		Assets: []map[string]any{
			{"id": float64(1), "type": AssetApp, "app_name": app, "company_id": float64(7), "extra": map[string]any{"company_id": float64(8), "unverified_company_id": float64(8)}},
			{"id": float64(2), "type": AssetApp, "app_name": app + "-extra-only", "extra": map[string]any{"company_id": float64(7), "unverified_company_id": float64(7)}},
		},
	}
	for range 2 {
		taskID, _, err := s.ImportEngagementData(ctx, data)
		if err != nil {
			t.Fatal(err)
		}
		companyID, err := s.GetOrCreateCompany(ctx, app, "")
		if err != nil {
			t.Fatal(err)
		}
		assets, _, err := s.ListAssets(ctx, tools.AssetFilter{DSL: "app_name=" + app, TaskID: taskID})
		if err != nil {
			t.Fatal(err)
		}
		if len(assets) != 2 {
			t.Fatalf("got %d assets, want 2", len(assets))
		}
		for _, a := range assets {
			var want any
			if a.Label == app {
				want = companyID
			}
			if got := a.Data["company_id"]; got != want {
				t.Errorf("%s: company_id = %v, want %v", a.Label, got, want)
			}
			if got := a.Data["unverified_company_id"]; got != nil {
				t.Errorf("%s: unverified_company_id = %v, want none", a.Label, got)
			}
		}
	}
}
