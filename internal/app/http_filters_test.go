package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchEncodingDoesNotDropBrokenFilters(t *testing.T) {
	store := snapshotFixture(t, filepath.Join(t.TempDir(), "filters.db"))
	defer store.DB.Close()
	handler := store.Handler("blue.test", http.NotFoundHandler())
	for _, query := range []string{"device=%zz", "id=e06&host=%", "kind=login;rule=foo", "q=%2", "rule=&rule=one"} {
		req := httptest.NewRequest("GET", "http://blue.test/api/v1/events?"+query, nil)
		req.Header.Set("X-Workspace", Demo)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusBadRequest || strings.Contains(resp.Body.String(), `"events"`) {
			t.Fatalf("invalid query %q returned %d", query, resp.Code)
		}
	}
}
