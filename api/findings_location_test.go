package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/store"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func TestFindingRoutesShowLocation_Store(t *testing.T) {
	dsn := os.Getenv("ARTEX_TEST_PG")
	if dsn == "" {
		t.Skip("ARTEX_TEST_PG not set")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	taskID, expID, err := s.CreateEngagement(ctx, "api-location goal", "api-location description")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := s.InsertAsset(ctx, taskID, tools.AssetInput{Type: "root_domain", Domain: fmt.Sprintf("api-location-%d.test", taskID)})
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := s.AddFinding(ctx, tools.FindingInput{
		TaskID: taskID, ExplorationID: expID, VulnClass: "idor", Severity: "high", Summary: "idor", AssetIDs: []int64{asset},
		Location: tools.FindingLocation{Method: "GET", Path: "/api/users/{id}", Parameter: "id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := New(s, nil, taskID, expID).Handler()
	want := map[string]any{"method": "GET", "path": "/api/users/{id}", "parameter": "id"}

	for _, path := range []string{"/api/findings", fmt.Sprintf("/api/assets/%d/findings", asset)} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var list []map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
			t.Fatalf("%s: %s (%v)", path, rec.Body.String(), err)
		}
		if !reflect.DeepEqual(list[0]["location"], want) {
			t.Errorf("%s location = %v, want %v", path, list[0]["location"], want)
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/findings/%d", id), nil))
	if body := decodeRecorder(t, rec); !reflect.DeepEqual(body["location"], want) {
		t.Errorf("detail location = %v, want %v", body["location"], want)
	}
}
