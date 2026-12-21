package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"bluesoc/internal/analyst"
)

func TestRoleReviewBoundariesAndMemory(t *testing.T) {
	a := newAnalysisAPI(t)
	c := a.incident(Demo)
	var calls atomic.Int32
	lab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req obj
		if r.URL.Path != "/api/generate" || json.NewDecoder(r.Body).Decode(&req) != nil || req["model"] != labModel || !strings.Contains(encode(req), "decision") {
			t.Error("unexpected inference")
			http.Error(w, "test service", 400)
			return
		}
		for _, v := range []string{"PRIVATE_INPUT", "e03", c.Host, c.ID, "LedgerExport"} {
			if strings.Contains(encode(req), v) {
				t.Error("case data in provider request")
			}
		}
		decision := "parent_start"
		if calls.Add(1) > 1 {
			decision = "PRIVATE_REPLY"
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(obj{"model": labModel, "done": true, "done_reason": "stop", "response": encode(obj{"decision": decision}), "prompt_eval_count": 21, "eval_count": 5})
	}))
	t.Cleanup(lab.Close)
	external := newOllamaLab(t, "outside", true)
	cfg := providerConfig{Workspace: Demo, Tokens: 512, Budget: 50, Providers: []providerSpec{
		{ID: "desk", Kind: "ollama", Base: lab.URL, Models: []string{labModel}}, external.spec,
	}}
	if err := a.store.configureServices(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	var available struct {
		Roles []string `json:"review_roles"`
	}
	a.call("jade", Demo, "analyst?case="+c.ID, nil, 200, &available)
	if !slices.Equal(available.Roles, analyst.ReviewRoles()) {
		t.Fatal("unexpected role list")
	}
	local := choice{"desk", labModel}
	request := func(roles obj, limit int) obj {
		return obj{"case": c.ID, "question": "Who launched e03? PRIVATE_INPUT", "review_budget": limit, "reviewers": roles}
	}
	for _, bad := range []obj{
		request(obj{"triage": local}, 0),
		request(obj{"triage": local}, 7),
		request(obj{"triage": local, "response": local}, 1),
		request(obj{"unknown": local}, 1),
		request(obj{"triage": local, "response": choice{"desk", "other"}}, 2),
	} {
		a.call("jade", Demo, "analyst/run", bad, 400, nil)
	}
	denied := request(obj{"triage": local, "response": choice{"outside", labModel}}, 2)
	denied["routes"] = []choice{local}
	a.call("ops", Demo, "analyst/run", denied, 403, nil)
	a.call("read", Demo, "analyst/run", request(obj{"triage": local}, 1), 403, nil)
	if calls.Load() != 0 || external.runs.Load() != 0 {
		t.Fatal("inference before preflight")
	}
	var turn conversation
	body := a.call("jade", Demo, "analyst/run", request(obj{"response": local, "triage": local}, 2), 200, &turn)
	if strings.Contains(body, "PRIVATE_REPLY") || calls.Load() != 2 || len(turn.Reviews) != 1 || turn.ReviewGaps["response"] != "unverified" {
		t.Fatal("unverified answer was stored or a request was skipped")
	}
	review := turn.Reviews[0]
	if review.Role != "triage" || review.Model != labModel || review.Provider != "ollama" || review.Usage.RouteID != "desk" || !review.Verified || !slices.Contains(review.EventIDs, "e03") || review.Usage.OutputTokens != 5 {
		t.Fatal("missing role identity, usage or citations")
	}
	if encode(a.journal("jade", Demo, c.ID).History) != encode([]conversation{turn}) || len(a.journal("teal", Demo, c.ID).History) != 0 || encode(a.incident(Demo)) != encode(c) {
		t.Fatal("review changed evidence or escaped case memory")
	}
	cfg.Tokens = 47
	if err := a.store.configureServices(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	var short conversation
	a.call("jade", Demo, "analyst/run", request(obj{"triage": local}, 1), 200, &short)
	if len(short.Reviews) > 0 || short.ReviewGaps["triage"] != "budget" || calls.Load() != 2 || !short.Report.Verified {
		t.Fatalf("unexpected charge or lost deterministic report: %v", short.ReviewGaps)
	}
}
