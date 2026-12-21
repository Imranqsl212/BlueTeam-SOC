package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestIngestionHealthHTTPIsWorkspaceScoped(t *testing.T) {
	store := snapshotFixture(t, filepath.Join(t.TempDir(), "health.db"))
	handler := store.Handler("127.0.0.1:8124", http.NotFoundHandler())
	request := func(workspace string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8124/api/v1/ingestion/health", nil)
		req.Header.Set("X-Workspace", workspace)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		return out
	}
	out := request(Demo)
	if out.Code != http.StatusOK {
		t.Fatalf("health endpoint returned %d: %s", out.Code, out.Body.String())
	}
	var report IngestionHealth
	if err := json.Unmarshal(out.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Workspace != Demo || report.EventCount != 8 || report.AlertCount != 3 {
		t.Fatalf("wrong workspace health: %+v", report)
	}
	if missing := request("missing-workspace"); missing.Code != http.StatusNotFound {
		t.Fatalf("missing workspace returned %d: %s", missing.Code, missing.Body.String())
	}
}
