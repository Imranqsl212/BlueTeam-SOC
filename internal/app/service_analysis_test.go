package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/localmodel"
)

func analysisFixture(t *testing.T, enable bool) (*serviceTest, serviceIncident, string, serviceAnalysis) {
	t.Helper()
	f := liveFixture(t, "app", "nginx")
	c := f.incidentTraining()
	path := "services/shop/cases/" + c.ID + "/analysis"
	if enable {
		if err := f.s.EnableInference(t.Context(), "http://127.0.0.1:18434", testInferenceModel, serviceTestSpace); err != nil {
			t.Fatal(err)
		}
		f.s.model.client = fakeSelector(func(context.Context, string, []string) (localmodel.Result, error) {
			t.Fatal("unexpected model call")
			return localmodel.Result{}, nil
		})
	}
	var a serviceAnalysis
	f.call(serviceTestSpace, path, nil, 200, &a)
	return f, c, path, a
}
func (a serviceAnalysis) request(question string) obj {
	return obj{"question": question, "version": a.Version, "snapshot": a.Snapshot}
}

func TestServiceAnalysisEvidenceOnlyAndNoModel(t *testing.T) {
	f, c, path, a := analysisFixture(t, false)
	const w = serviceTestSpace
	if !a.Training || a.Model != "" || a.Provider != "built-in" || a.Focus != "" || a.Usage != nil || a.Rule != c.Rule ||
		a.Service != c.Service || a.Workspace != w || a.CaseID != c.ID || a.Version != c.Case.Version || len(a.Snapshot) != 64 ||
		!slices.Contains(a.Unknowns, "example") || !slices.Contains(a.Unknowns, "intent") || !slices.Contains(a.Unknowns, "cause") || a.Next != c.Rule {
		t.Fatal("wrong scope, disclosure or assessment")
	}
	expected := map[string][2]int{"records": {18, 18}, "trigger": {1, 1}, "paired_denials": {6, 12}, "successful_sign_ins": {2, 2}, "successful_orders": {1, 2}}
	for _, fact := range a.Facts {
		if [2]int{fact.Count, len(fact.EventIDs)} != expected[fact.Kind] {
			t.Fatalf("unexpected %s count=%d links=%d", fact.Kind, fact.Count, len(fact.EventIDs))
		}
		seen := map[string]bool{}
		for _, id := range fact.EventIDs {
			if seen[id] || !slices.Contains(c.Case.EventIDs, id) {
				t.Fatal("unverified link")
			}
			seen[id] = true
		}
		delete(expected, fact.Kind)
	}
	if len(expected) != 0 {
		t.Fatal(expected)
	}
	f.call(w, path, a.request("lineage"), 403, nil)
	f.setup("svc-other")
	f.call("svc-other", path, nil, 404, nil)
	f.call(w, strings.Replace(path, "/shop/", "/other/", 1), nil, 404, nil)
	f.call(w, path+"?role=admin", nil, 400, nil)
	edit := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+c.ID, "", obj{"version": a.Version, "note": "SYNTHETIC_NOTE_SHOULD_STAY_LOCAL", "disposition": "closed"})
	if edit.Code != 200 {
		t.Fatal(edit.Code)
	}
	var next serviceAnalysis
	raw := f.call(w, path, nil, 200, &next)
	if strings.Contains(raw, "SYNTHETIC_NOTE") || next.Snapshot == a.Snapshot || next.Version == a.Version || next.Status != "closed" || next.Next != "review_history" || !slices.Contains(next.Unknowns, "changed") {
		t.Fatal("stale or unscoped answer")
	}
}

func TestServiceAnalysisModelOnlyHighlightsExistingClaims(t *testing.T) {
	f, _, path, a := analysisFixture(t, true)
	const w = serviceTestSpace
	if a.Model != testInferenceModel {
		t.Fatal("model unavailable")
	}
	for _, q := range []obj{a.request("not-a-question"), {"question": "next"}, {"question": "gap", "snapshot": a.Snapshot, "version": a.Version, "prompt": "SYNTHETIC_PRIVATE"}} {
		f.call(w, path, q, 400, nil)
	}
	for _, input := range []struct {
		key, focus string
		index      int
	}{
		{"lineage", "evidence", 0}, {"contrast", "alternative", 1}, {"gap", "limits", 2}, {"next", "limits", 2},
	} {
		count := 0
		f.s.model.client = fakeSelector(func(ctx context.Context, key string, kinds []string) (localmodel.Result, error) {
			count++
			if key != input.key || !slices.Equal(kinds, []string{"Correlation", "Alternative", "Uncertainty"}) {
				t.Fatal("unexpected model payload")
			}
			return localmodel.Result{Model: testInferenceModel, Index: input.index, InputTokens: 102, OutputTokens: 6, ElapsedMS: 72}, nil
		})
		var res serviceAnalysis
		f.call(w, path, a.request(input.key), 200, &res)
		if count != 1 || res.Focus != input.focus || res.Question != input.key || res.Provider != "ollama-local" || res.Usage == nil || res.Usage.Model != a.Model || res.Usage.Cost != nil {
			t.Fatal(input.key)
		}
		res.Focus, res.Question, res.Provider, res.Usage = "", "", "built-in", nil
		if encode(res) != encode(a) {
			t.Fatal("selection changed the facts")
		}
	}
	var n int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM service_actions WHERE w=?", w).Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected action")
	}
}

func TestServiceAnalysisVerifiesScopeAndRecoversFromModelFailure(t *testing.T) {
	f, _, path, a := analysisFixture(t, true)
	const w = serviceTestSpace
	viewer := hash("synthetic service reader")
	token := hash("synthetic service analyst")
	file := filepath.Join(t.TempDir(), "test.json")
	roles := []obj{{"id": "reader", "token_sha256": hash(viewer), "role": "viewer", "workspaces": []string{w}},
		{"id": "reviewer", "token_sha256": hash(token), "role": "analyst", "workspaces": []string{w}}}
	if err := os.WriteFile(file, []byte(encode(roles)), 0600); err != nil {
		t.Fatal(err)
	}
	rules, err := access.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	h := rules.Wrap(f.h)
	get := inferenceRequest(t.Context(), h, w, "GET", path, viewer, nil)
	var visible serviceAnalysis
	if get.Code != 200 || json.Unmarshal(get.Body.Bytes(), &visible) != nil || visible.Model != "" || visible.Snapshot == a.Snapshot {
		t.Fatal("viewer scope")
	}
	if got := inferenceRequest(t.Context(), h, w, "POST", path, viewer, a.request("gap")); got.Code != 403 {
		t.Fatal(got.Code)
	}
	for _, index := range []int{-1, 0, 3, 42} {
		f.s.model.client = fakeSelector(func(ctx context.Context, key string, kinds []string) (localmodel.Result, error) {
			if index == 42 {
				return localmodel.Result{}, errors.New("SYNTHETIC_PRIVATE")
			}
			return localmodel.Result{Index: index, Model: testInferenceModel}, nil
		})
		got := inferenceRequest(t.Context(), h, w, "POST", path, token, a.request("gap"))
		if got.Code != 503 || strings.Contains(got.Body.String(), "SYNTHETIC_PRIVATE") || strings.Contains(got.Body.String(), "event_ids") {
			t.Fatal("failed selection leaked result", got.Code)
		}
		var plain serviceAnalysis
		f.call(w, path, nil, 200, &plain)
		if encode(plain) != encode(a) {
			t.Fatal("manual review changed")
		}
	}
}

func TestServiceAnalysisReauthorizesAfterCancellationOrEdit(t *testing.T) {
	for _, change := range []string{"edit", "cancel", "evidence"} {
		t.Run(change, func(t *testing.T) {
			f, c, path, a := analysisFixture(t, true)
			const w = serviceTestSpace
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			calls := 0
			f.s.model.client = fakeSelector(func(request context.Context, key string, kinds []string) (localmodel.Result, error) {
				calls++
				if calls != 1 {
					t.Fatal("unexpected nested inference")
				}
				if got := inferenceRequest(ctx, f.h, w, "POST", path, "", a.request("lineage")); got.Code != 503 {
					t.Fatal(got.Code)
				}
				switch change {
				case "edit":
					if response := inferenceRequest(ctx, f.h, w, "PATCH", "cases/"+c.ID, "", obj{"version": a.Version, "note": "SYNTHETIC_PRIVATE"}); response.Code != 200 {
						t.Fatal(response.Code)
					}
				case "cancel":
					cancel()
					if request.Err() == nil {
						t.Fatal("request cancellation not propagated")
					}
				case "evidence":
					if err := f.s.transaction(ctx, func(tx *sql.Tx) error {
						_, err := tx.Exec(`UPDATE events SET data=json_set(data,'$.host','other') WHERE w=? AND id=?`, w, c.Case.EventIDs[0])
						return err
					}); err != nil {
						t.Fatal(err)
					}
				}
				return localmodel.Result{Index: 0, Model: testInferenceModel}, nil
			})
			got := inferenceRequest(ctx, f.h, w, "POST", path, "", a.request("lineage"))
			if calls != 1 || got.Code != map[string]int{"edit": 409, "cancel": 503, "evidence": 400}[change] || strings.Contains(got.Body.String(), "event_ids") {
				t.Fatal("incorrect stale response", got.Code)
			}
			var actions int
			if err := f.s.DB.QueryRow("SELECT count(*) FROM audit WHERE w=? AND action LIKE 'model.verified %'", w).Scan(&actions); err != nil || actions != 0 {
				t.Fatal("stale output authorized")
			}
		})
	}
}
func TestServiceAnalysisSelectorHasNoGeneralProvider(t *testing.T) {
	f, _, path, before := analysisFixture(t, false)
	const w = serviceTestSpace
	const origin = "http://127.0.0.1:18434"
	for _, bad := range [][3]string{
		{origin, testInferenceModel, Demo},
		{origin, testInferenceModel, "svc-unconfigured"},
		{"http://localhost:18434", testInferenceModel, w},
		{origin, "other", w},
	} {
		if err := f.s.EnableServiceSelector(bad[0], bad[1], bad[2]); err == nil || f.s.model != nil {
			t.Fatal("unexpected selection configuration")
		}
	}
	if err := f.s.EnableServiceSelector(origin, testInferenceModel, w); err != nil {
		t.Fatal(err)
	}
	if f.s.EnableServiceSelector(origin, testInferenceModel, w) == nil || len(f.s.providers) != 0 ||
		f.s.serviceModelName(w, "viewer") != "" || f.s.serviceModelName("svc-unconfigured", "admin") != "" || f.s.modelName(w, "analyst") != "" {
		t.Fatal("service selector must keep its role, workspace and task boundaries")
	}
	f.call(w, "questions/model", obj{}, http.StatusForbidden, nil)
	var a serviceAnalysis
	f.call(w, path, nil, 200, &a)
	if a.Model != testInferenceModel || a.Snapshot == before.Snapshot {
		t.Fatal("expected review with local selection enabled")
	}
	f.s.model.client = fakeSelector(func(_ context.Context, q string, kinds []string) (localmodel.Result, error) {
		if q != "gap" || !slices.Equal(kinds, []string{"Correlation", "Alternative", "Uncertainty"}) {
			t.Fatal("unexpected case content in local selection")
		}
		return localmodel.Result{Index: 2}, nil
	})
	var focused serviceAnalysis
	f.call(w, path, a.request("gap"), 200, &focused)
	if focused.Focus != "limits" || focused.Snapshot != a.Snapshot {
		t.Fatal("selection must preserve the exact case")
	}
}
