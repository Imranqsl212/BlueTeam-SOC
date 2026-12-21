package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/localmodel"
)

type fakeSelector func(context.Context, string, []string) (localmodel.Result, error)

func (f fakeSelector) Select(ctx context.Context, key string, kinds []string) (localmodel.Result, error) {
	return f(ctx, key, kinds)
}

const testInferenceModel = "qwen2.5-coder:1.5b"
const modelRoute = "questions/model"

func inferenceFixture(t *testing.T) (*Store, questionRequest) {
	t.Helper()
	s := automationStore(t)
	if _, err := s.DB.Exec(`UPDATE events SET data=json_set(data,'$.attrs.message','PRIVATE_INPUT request approval') WHERE id='e06'`); err != nil {
		t.Fatal(err)
	}
	var q questionRequest
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		cs, err := cases(tx, Demo)
		if err != nil {
			return err
		}
		ev, err := evidence(tx, cs[0])
		if err != nil {
			return err
		}
		b, err := briefFor(cs[0], ev)
		if err != nil {
			return err
		}
		q = questionRequest{CaseID: cs[0].ID, Version: cs[0].Version, Snapshot: b.Snapshot, Question: "gap"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Constructor validation is exercised, but the client is replaced before
	// any requests can run. All tests are in-process and require no service.
	if err := s.EnableInference(t.Context(), "http://127.0.0.1:18434", testInferenceModel, Demo); err != nil {
		t.Fatal(err)
	}
	s.model.client = fakeSelector(func(context.Context, string, []string) (localmodel.Result, error) {
		t.Fatal("unexpected selection")
		return localmodel.Result{}, nil
	})
	return s, q
}

func inferenceRequest(ctx context.Context, h http.Handler, workspace, method, route, token string, body any) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1/api/v1/"+route, strings.NewReader(encode(body)))
	r.Header.Set("X-Workspace", workspace)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://127.0.0.1")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	return out
}

func inferenceAudit(t *testing.T, s *Store, actor, status string) string {
	t.Helper()
	rows, err := s.DB.Query("SELECT actor,action FROM audit WHERE w=? AND action LIKE 'model.%' ORDER BY seq", Demo)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var who, action string
		if err := rows.Scan(&who, &action); err != nil || who != actor || strings.Contains(action, "PRIVATE_") {
			t.Fatal("invalid audit identity or private data", err)
		}
		actions = append(actions, action)
	}
	if err := rows.Err(); err != nil || len(actions) != 2 {
		t.Fatal(err, actions)
	}
	fields := strings.Fields(actions[0])
	if len(fields) != 3 || fields[0] != "model.request" || fields[2] != "gap" || !strings.HasPrefix(actions[1], "model."+status+" "+fields[1]+" ") {
		t.Fatal(actions)
	}
	return actions[1]
}

func TestInferenceVerified(t *testing.T) {
	s, q := inferenceFixture(t)
	h := s.Handler("127.0.0.1", nil)
	token := hash("synthetic analyst")
	viewer := hash("synthetic viewer")
	path := filepath.Join(t.TempDir(), "access.json")
	file := []obj{
		{"id": "test-reader", "token_sha256": hash(token), "role": "analyst", "workspaces": []string{Demo}},
		{"id": "test-viewer", "token_sha256": hash(viewer), "role": "viewer", "workspaces": []string{Demo}},
	}
	if err := os.WriteFile(path, []byte(encode(file)), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := access.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	secured := policy.Wrap(h)
	if denied := inferenceRequest(t.Context(), secured, Demo, "POST", modelRoute, viewer, q); denied.Code != 403 {
		t.Fatal(denied.Code)
	}
	if s.modelName(Demo, "viewer") != "" || s.modelName("local-other", "analyst") != "" {
		t.Fatal("model visible outside scope")
	}
	plain := inferenceRequest(t.Context(), secured, Demo, "POST", "questions", token, q)
	var expected questionAnswer
	if plain.Code != 200 || json.Unmarshal(plain.Body.Bytes(), &expected) != nil || expected.Provider != "deterministic-local" || expected.Usage != nil {
		t.Fatal(plain.Code, plain.Body.String())
	}
	calls := 0
	s.model.client = fakeSelector(func(ctx context.Context, key string, kinds []string) (localmodel.Result, error) {
		calls++
		if key != "gap" || !slices.Equal(kinds, []string{"Correlation", "Alternative", "Uncertainty"}) {
			t.Fatal("unexpected model input")
		}
		return localmodel.Result{Model: testInferenceModel, Index: 2, InputTokens: 81, OutputTokens: 9, ElapsedMS: 202}, nil
	})
	got := inferenceRequest(t.Context(), secured, Demo, "POST", modelRoute, token, q)
	expected.Provider = "ollama-local"
	expected.Usage = &modelUsage{Model: testInferenceModel, Input: 81, Output: 9, Elapsed: 202}
	if calls != 1 || got.Code != 200 || strings.TrimSpace(got.Body.String()) != encode(expected) || strings.Contains(got.Body.String(), "PRIVATE_") || !strings.Contains(got.Body.String(), `"cost":null`) {
		t.Fatal(got.Code, got.Body.String())
	}
	log := inferenceAudit(t, s, "test-reader", "verified")
	if !strings.HasSuffix(log, testInferenceModel+" input=81 output=9 ms=202") || strings.Contains(log, token) {
		t.Fatal("invalid audit summary")
	}
	var runs int
	if err := s.DB.QueryRow("SELECT count(*) FROM assistance").Scan(&runs); err != nil || runs != 0 {
		t.Fatal("unexpected simulation", err)
	}
}

func TestInferenceDeniedBeforeDispatch(t *testing.T) {
	s, q := inferenceFixture(t)
	h := s.Handler("127.0.0.1", nil)
	if err := s.EnableInference(t.Context(), "http://127.0.0.1:18434", testInferenceModel, "local-other"); err == nil {
		t.Fatal("enabled in absent workspace")
	}
	try := func(scope string, body any, code int) {
		t.Helper()
		got := inferenceRequest(t.Context(), h, scope, "POST", modelRoute, "", body)
		if got.Code != code || strings.Contains(got.Body.String(), "PRIVATE_") {
			t.Fatal(got.Code, got.Body.String())
		}
	}
	try("local-other", q, 403)
	try(Demo, obj{"question": "gap", "case_id": q.CaseID, "version": q.Version, "snapshot": q.Snapshot, "prompt": "PRIVATE_INPUT"}, 400)
	old := q
	old.Snapshot = strings.Repeat("0", 64)
	try(Demo, old, 409)
	s.model = nil
	try(Demo, q, 403)
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM audit WHERE action LIKE 'model.%'").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestInferenceRejectSelection(t *testing.T) {
	for _, tc := range []struct {
		name          string
		index, status int
		result        string
	}{
		{"wrong category", 1, 400, "rejected"}, {"negative", -1, 503, "unavailable"},
		{"out of range", 3, 503, "unavailable"}, {"service error", 2, 503, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, q := inferenceFixture(t)
			h := s.Handler("127.0.0.1", nil)
			calls := 0
			s.model.client = fakeSelector(func(context.Context, string, []string) (localmodel.Result, error) {
				calls++
				if tc.name == "service error" {
					return localmodel.Result{}, errors.New("PRIVATE_FAILURE")
				}
				return localmodel.Result{Model: testInferenceModel, Index: tc.index}, nil
			})
			got := inferenceRequest(t.Context(), h, Demo, "POST", modelRoute, "", q)
			if calls != 1 || got.Code != tc.status || strings.Contains(got.Body.String(), "PRIVATE_") || strings.Contains(got.Body.String(), `"answer"`) {
				t.Fatal(calls, got.Code, got.Body.String())
			}
			inferenceAudit(t, s, "local", tc.result)
			if fallback := inferenceRequest(t.Context(), h, Demo, "POST", "questions", "", q); fallback.Code != 200 || calls != 1 {
				t.Fatal("built-in checks unavailable")
			}
		})
	}
}

func TestInferenceRechecksWhileUnlocked(t *testing.T) {
	for _, change := range []string{"case", "evidence"} {
		t.Run(change, func(t *testing.T) {
			s, q := inferenceFixture(t)
			h := s.Handler("127.0.0.1", nil)
			calls := 0
			s.model.client = fakeSelector(func(ctx context.Context, key string, kinds []string) (localmodel.Result, error) {
				calls++
				if calls > 1 {
					t.Fatal("concurrent selection was admitted")
				}
				// SQLite has a single connection. These writes can finish before
				// Select returns only if the first transaction has released it.
				limit, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				if busy := inferenceRequest(limit, h, Demo, "POST", modelRoute, "", q); busy.Code != 503 {
					t.Fatal("second model request was queued", busy.Code)
				}
				if change == "case" {
					edit := inferenceRequest(limit, h, Demo, "PATCH", "cases/"+q.CaseID, "", obj{"version": q.Version, "note": "PRIVATE_NOTE"})
					if edit.Code != 200 {
						t.Fatal("operator blocked during inference", edit.Code)
					}
				} else if _, err := s.DB.ExecContext(limit, `UPDATE events SET data=json_set(data,'$.attrs.test','PRIVATE_CHANGE') WHERE id='e01'`); err != nil {
					t.Fatal(err)
				}
				return localmodel.Result{Index: 2, Model: testInferenceModel}, nil
			})
			got := inferenceRequest(t.Context(), h, Demo, "POST", modelRoute, "", q)
			if calls != 1 || got.Code != 409 || strings.Contains(got.Body.String(), "PRIVATE_") || strings.Contains(got.Body.String(), `"answer"`) {
				t.Fatal(got.Code, got.Body.String())
			}
			inferenceAudit(t, s, "local", "rejected")
		})
	}
}

func TestInferenceCancellation(t *testing.T) {
	s, q := inferenceFixture(t)
	h := s.Handler("127.0.0.1", nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	s.model.client = fakeSelector(func(ctx context.Context, key string, kinds []string) (localmodel.Result, error) {
		calls++
		cancel()
		if ctx.Err() != context.Canceled {
			t.Fatal("request cancellation did not reach provider")
		}
		// Even a successful late reply must be discarded.
		return localmodel.Result{Index: 2, Model: testInferenceModel}, nil
	})
	got := inferenceRequest(ctx, h, Demo, "POST", modelRoute, "", q)
	if calls != 1 || len(s.model.slot) != 0 || (got.Code != 408 && got.Code != 503) || strings.Contains(got.Body.String(), `"answer"`) {
		t.Fatal(calls, got.Code, got.Body.String())
	}
	inferenceAudit(t, s, "local", "cancelled")
}
