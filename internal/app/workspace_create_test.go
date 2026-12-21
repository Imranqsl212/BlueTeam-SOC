package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmptyWorkspaceIsIsolated(t *testing.T) {
	a := newAnalysisAPI(t)
	for _, actor := range []string{"ops", "jade", "read"} {
		a.call(actor, Demo, "workspaces", obj{"name": "office"}, 403, nil)
	}
	handler := a.store.Handler("127.0.0.1", http.NotFoundHandler())
	create := func(name string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "http://127.0.0.1/api/v1/workspaces", strings.NewReader(encode(obj{"name": name})))
		req.Header.Set("Origin", "http://127.0.0.1")
		req.Header.Set("X-Workspace", Demo)
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("unexpected result %d %s", out.Code, out.Body.String())
		}
	}
	create("../office", 400)
	create("office", 200)
	create("office", 400)
	var events, logs int
	if err := a.store.DB.QueryRow("SELECT count(*),(SELECT count(*) FROM audit WHERE w='local-office' AND action='workspace/create') FROM events WHERE w='local-office'").Scan(&events, &logs); err != nil || events != 0 || logs != 1 {
		t.Fatal(events, logs, err)
	}
	if len(a.incident(Demo).Alerts) != 3 {
		t.Fatal("sample state changed")
	}
}
