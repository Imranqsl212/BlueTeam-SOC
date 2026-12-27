package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestNeedsDisclosureReauthorization(t *testing.T) {
	tests := []struct {
		method string
		path   string
		body   string
		want   bool
	}{
		{http.MethodGet, "/api/v1/events/detail", "", true},
		{http.MethodPost, "/api/v1/preview", "", true},
		{http.MethodPost, "/api/v1/questions", "", true},
		{http.MethodPost, "/api/v1/questions/model", "", true},
		{http.MethodPost, "/api/v1/analyst/run", "", true},
		{http.MethodPost, "/api/v1/fleet/grants", "", true},
		{http.MethodPost, "/api/v1/fleet/revoke", "", false},
		{http.MethodPost, "/api/v1/bundles/preview", "", true},
		{http.MethodPost, "/api/v1/bundles/inspect", "", true},
		{http.MethodPost, "/api/v1/tests/regression/run", "", true},
		{http.MethodPost, "/api/v1/library", "", false},
		{http.MethodPost, "/api/v1/services/shop/routes/preview", "", true},
		{http.MethodPost, "/api/v1/services/shop/routes/apply", "", false},
		{http.MethodPost, "/api/v1/services/shop/storage/preview", "", true},
		{http.MethodPost, "/api/v1/services/shop/notifications/preview", "", true},
		{http.MethodPost, "/api/v1/services/shop/notifications/configure", "", false},
		{http.MethodPost, "/api/v1/services/shop/rules/preview", "", true},
		{http.MethodPost, "/api/v1/bundles/open", "", false},
		{http.MethodPost, "/api/v1/assist", `{"op":"inspect","case_id":"case-1","version":1}`, true},
		{http.MethodPost, "/api/v1/assist", `{"op":"prepare","case_id":"case-1","version":1,"id":"run-1","snapshot":"s","target":"h","condition":"reviewed","action":"ticket"}`, false},
		{http.MethodPatch, "/api/v1/cases/case-1", "", false},
	}
	for _, test := range tests {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "http://blue.test"+test.path, strings.NewReader(test.body))
			if got := needsDisclosureReauthorization(request); got != test.want {
				t.Fatalf("needsDisclosureReauthorization() = %v, want %v", got, test.want)
			}
			if got := func() string { data, _ := io.ReadAll(request.Body); return string(data) }(); got != test.body {
				t.Fatalf("body changed while classifying disclosure: %q", got)
			}
		})
	}
}

// A Team read is authorized once before its local query and once at the
// disclosure boundary. This fixture removes the grant on the second lookup:
// without the final check the buffered evidence would be returned with 200.
func TestTeamHTTPResponseDropsBufferedEvidenceAfterRevocation(t *testing.T) {
	tests := []struct {
		name    string
		request func(*testing.T, *Store) *http.Request
		secret  []string
	}{
		{
			name: "GET event detail",
			request: func(_ *testing.T, _ *Store) *http.Request {
				return httptest.NewRequest(http.MethodGet, "http://blue.test/api/v1/events/detail?id=e01", nil)
			},
			secret: []string{`"event"`, `"raw"`, "e01"},
		},
		{
			name: "POST rule preview",
			request: func(t *testing.T, store *Store) *http.Request {
				var caseID, rule string
				if err := store.DB.QueryRow("SELECT id FROM incidents WHERE w=? ORDER BY id LIMIT 1", Demo).Scan(&caseID); err != nil {
					t.Fatal(err)
				}
				if err := store.DB.QueryRow("SELECT a FROM spaces WHERE w=?", Demo).Scan(&rule); err != nil {
					t.Fatal(err)
				}
				body, err := json.Marshal(obj{"case_id": caseID, "rule": rule})
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(http.MethodPost, "http://blue.test/api/v1/preview", bytes.NewReader(body))
				request.Header.Set("Origin", "http://blue.test")
				request.Header.Set("Content-Type", "application/json")
				return request
			},
			secret: []string{`"matches"`, `"traces"`, `"actual"`},
		},
		{
			name: "POST assistance inspect",
			request: func(t *testing.T, store *Store) *http.Request {
				var caseID string
				var version int
				if err := store.DB.QueryRow("SELECT id, json_extract(data,'$.version') FROM incidents WHERE w=? ORDER BY id LIMIT 1", Demo).Scan(&caseID, &version); err != nil {
					t.Fatal(err)
				}
				payload, err := json.Marshal(obj{"op": "inspect", "case_id": caseID, "version": version})
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(http.MethodPost, "http://blue.test/api/v1/assist", bytes.NewReader(payload))
				request.Header.Set("Origin", "http://blue.test")
				request.Header.Set("Content-Type", "application/json")
				return request
			},
			secret: []string{`"findings"`, `"case_id"`, `"snapshot"`},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := snapshotFixture(t, filepath.Join(t.TempDir(), "query-revocation.db"))
			defer store.DB.Close()
			teamState := &revocationTeamDB{role: "analyst", revokeAt: 2}
			teamDB := sql.OpenDB(revocationConnector{db: teamState})
			defer teamDB.Close()
			store.teamDB = teamDB

			token := strings.Repeat("b", 64)
			policy := revocationPolicy(t, token, "analyst", Demo)
			handler := policy.Wrap(store.Handler("blue.test", http.NotFoundHandler()))
			request := test.request(t, store)
			request.Header.Set("X-Workspace", Demo)
			request.Header.Set("Authorization", "Bearer "+token)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusForbidden {
				t.Fatalf("revoked response returned status %d: %s", response.Code, response.Body.String())
			}
			if teamState.checks.Load() != 2 {
				t.Fatalf("expected initial and disclosure grant checks, got %d", teamState.checks.Load())
			}
			body := response.Body.String()
			for _, secret := range test.secret {
				if strings.Contains(body, secret) {
					t.Fatalf("revoked response disclosed buffered evidence marker %q: %s", secret, body)
				}
			}
			if !strings.Contains(body, "access denied") {
				t.Fatalf("revoked response did not return an actionable denial: %s", body)
			}
		})
	}
}

// A mutation is authorized before it starts and commits atomically. It must
// not be checked again after commit: a denial at that point would report an
// apparent failure even though retrying could repeat the operator's action.
func TestTeamHTTPMutationDoesNotBecomeDenialAfterCommit(t *testing.T) {
	store := snapshotFixture(t, filepath.Join(t.TempDir(), "mutation-reauthorization.db"))
	defer store.DB.Close()
	teamState := &revocationTeamDB{role: "analyst", revokeAt: 2}
	teamDB := sql.OpenDB(revocationConnector{db: teamState})
	defer teamDB.Close()
	store.teamDB = teamDB

	token := strings.Repeat("c", 64)
	policy := revocationPolicy(t, token, "analyst", Demo)
	handler := policy.Wrap(store.Handler("blue.test", http.NotFoundHandler()))
	body := bytes.NewBufferString(`{"kind":"bookmark","name":"e01"}`)
	request := httptest.NewRequest(http.MethodPost, "http://blue.test/api/v1/library", body)
	request.Header.Set("X-Workspace", Demo)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Origin", "http://blue.test")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("committed mutation returned status %d: %s", response.Code, response.Body.String())
	}
	if checks := teamState.checks.Load(); checks != 1 {
		t.Fatalf("mutation performed %d grant checks; want only the pre-commit check", checks)
	}
	var saved int
	if err := store.DB.QueryRow("SELECT count(*) FROM saved WHERE w=? AND name=?", Demo, "bookmark:e01").Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if saved != 1 {
		t.Fatalf("mutation response succeeded but committed row count is %d", saved)
	}
}
func TestTeamHTTPVerifiedRoleOnSession(t *testing.T) {
	for _, v := range []struct {
		policy, grant string
		revokeAt      int32
		status        int
	}{
		{"analyst", "analyst", 0, 200},
		{"viewer", "viewer", 0, 200},
		{"approver", "approver", 0, 200},
		{"admin", "admin", 0, 200},
		{"analyst", "viewer", 0, 403},
		{"analyst", "analyst", 2, 403},
	} {
		t.Run(v.policy+"-"+v.grant, func(t *testing.T) {
			store := snapshotFixture(t, filepath.Join(t.TempDir(), "session.db"))
			defer store.DB.Close()
			grant := &revocationTeamDB{role: v.grant, revokeAt: v.revokeAt}
			store.teamDB = sql.OpenDB(revocationConnector{db: grant})
			defer store.teamDB.Close()
			token := strings.Repeat("b", 64)
			policy := revocationPolicy(t, token, v.policy, Demo)
			handler := policy.Wrap(store.Handler("blue.test", http.NotFoundHandler()))
			req := httptest.NewRequest(http.MethodGet, "http://blue.test/api/v1/session", nil)
			req.Header.Set("X-Workspace", Demo)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			var out map[string]string
			if rec.Code != v.status || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
				t.Fatalf("unexpected session response %d", rec.Code)
			}
			if v.status == 200 {
				if len(out) != 3 || out["actor"] != "live-reviewer" || out["workspace"] != Demo || out["role"] != v.grant || grant.checks.Load() != 2 {
					t.Fatal("session omitted or did not re-verify active grant")
				}
			} else if out["actor"] != "" || out["role"] != "" || out["workspace"] != "" {
				t.Fatal("revoked session returned its identity")
			}
		})
	}
}
