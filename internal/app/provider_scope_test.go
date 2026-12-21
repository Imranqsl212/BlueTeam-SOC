package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestThreeWorkspaceAndPersonalPools(t *testing.T) {
	const third = "local-drift"
	a := newAnalysisAPI(t, third)
	b, c, second := newOllamaLab(t, "lab", false), newOllamaLab(t, "lab", false), newOllamaLab(t, "private", false)
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte(b.spec.Key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	spec := b.spec
	spec.KeyFile = key
	spec.Key = ""
	profiles := []providerConfig{
		{Workspace: Demo, Disabled: true},
		{Workspace: otherAnalysisSpace, Tokens: 512, LocalOnly: true, Providers: []providerSpec{spec}},
		{Workspace: otherAnalysisSpace, Actor: "teal", Tokens: 512, Providers: []providerSpec{second.spec}},
		{Workspace: otherAnalysisSpace, Actor: "review", Disabled: true},
		{Workspace: third, Actor: "jade", Tokens: 48, Providers: []providerSpec{c.spec}},
	}
	file := filepath.Join(dir, "services")
	if err := os.WriteFile(file, []byte(encode(obj{"profiles": profiles})), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.store.EnableProviders(t.Context(), file); err != nil {
		t.Fatal(err)
	}
	remote := newOllamaLab(t, "paid", true)
	for _, bad := range [][]providerConfig{
		append(profiles, providerConfig{Workspace: otherAnalysisSpace, Actor: "ops", Tokens: 500, Providers: []providerSpec{remote.spec}}),
		append(profiles, profiles[1]),
		append(profiles, providerConfig{Workspace: Demo, Actor: "jade", Tokens: 100, Providers: []providerSpec{second.spec}}),
	} {
		if a.store.configureProfiles(t.Context(), bad, false) == nil {
			t.Fatal("conflicting or wider policy accepted")
		}
	}
	for _, tc := range []struct {
		actor, space       string
		disabled, personal bool
	}{
		{"jade", Demo, true, false},
		{"review", otherAnalysisSpace, true, true},
		{"jade", otherAnalysisSpace, false, false},
		{"teal", otherAnalysisSpace, false, true},
		{"teal", third, false, false},
	} {
		var response struct{ Disabled, Personal bool }
		a.call(tc.actor, tc.space, "providers", nil, 200, &response)
		if response.Disabled != tc.disabled || response.Personal != tc.personal {
			t.Fatalf("wrong provider state for %s in %s: %+v", tc.actor, tc.space, response)
		}
	}
	bInfo := a.call("jade", otherAnalysisSpace, "providers", nil, 200, nil)
	if strings.Contains(bInfo, key) || strings.Contains(bInfo, b.spec.Key) || strings.Contains(bInfo, second.spec.ID+"\"") {
		t.Fatal("private settings disclosed")
	}
	if !strings.Contains(a.call("teal", otherAnalysisSpace, "providers", nil, 200, nil), `"personal":true`) {
		t.Fatal("missing personal route")
	}
	c1, c2, c3 := a.incident(Demo), a.incident(otherAnalysisSpace), a.incident(third)
	q := func(id, route string) obj {
		v := obj{"case": id, "question": "Does e06 prove a transfer?"}
		if route != "" {
			v["routes"] = []choice{{route, labModel}}
		}
		return v
	}
	a.call("jade", Demo, "analyst/run", q(c1.ID, "lab"), 400, nil)
	a.call("review", otherAnalysisSpace, "analyst/run", q(c2.ID, "lab"), 400, nil)
	a.call("teal", otherAnalysisSpace, "analyst/run", q(c2.ID, "lab"), 400, nil)
	a.call("jade", otherAnalysisSpace, "analyst/run", q(c2.ID, "private"), 400, nil)
	a.call("teal", third, "providers/test", obj{"id": "lab"}, 404, nil)
	hold := make(chan struct{})
	ready := make(chan struct{})
	b.beforeReply <- func() {
		close(ready)
		select {
		case <-hold:
		case <-time.After(6 * time.Second):
			t.Error("private route blocked behind shared work")
		}
	}
	active := make(chan int, 1)
	go func() {
		active <- inferenceRequest(t.Context(), a.handler, otherAnalysisSpace, "POST", "analyst/run", a.tokens["jade"], q(c2.ID, "lab")).Code
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("model never started")
	}
	a.call("jade", Demo, "analyst/run", q(c1.ID, ""), 200, nil)
	a.call("teal", otherAnalysisSpace, "analyst/run", q(c2.ID, "private"), 200, nil)
	a.call("jade", third, "providers/compare", obj{"choices": []choice{{"lab", labModel}}}, 200, nil)
	result := a.call("jade", third, "providers/compare", obj{"choices": []choice{{"lab", labModel}}}, 200, nil)
	if !strings.Contains(result, `"status":"blocked"`) {
		t.Fatal("strict personal budget exceeded")
	}
	close(hold)
	if <-active != 200 {
		t.Fatal("concurrent local investigation failed")
	}
	b.offline.Store(true)
	a.call("jade", otherAnalysisSpace, "analyst/run", q(c2.ID, "lab"), 400, nil)
	a.call("jade", Demo, "analyst/run", q(c1.ID, ""), 200, nil)
	a.call("jade", otherAnalysisSpace, "analyst/run", q(c2.ID, ""), 200, nil)
	if remote.runs.Load() != 0 || b.runs.Load() != 2 || c.runs.Load() != 1 || second.runs.Load() != 1 {
		t.Fatal("unexpected routing")
	}
	if len(a.journal("teal", otherAnalysisSpace, c2.ID).History) != 1 || len(a.journal("jade", otherAnalysisSpace, c2.ID).History) != 2 || len(a.journal("jade", third, c3.ID).History) != 0 {
		t.Fatal("memory overlap")
	}
}

func TestPrivateTrialStream(t *testing.T) {
	a := newAnalysisAPI(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["stream"] != true || !strings.Contains(encode(body), "synthetic case") {
			t.Error("unexpected stream body")
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		for _, part := range []string{`{"transfer_`, `established":false}`} {
			json.NewEncoder(w).Encode(obj{"model": labModel, "response": part, "done": false})
			w.(http.Flusher).Flush()
		}
		json.NewEncoder(w).Encode(obj{"model": labModel, "response": "", "done": true, "done_reason": "stop", "prompt_eval_count": 25, "eval_count": 8})
	}))
	t.Cleanup(server.Close)
	cfg := providerConfig{Workspace: Demo, Actor: "jade", Tokens: 48, Providers: []providerSpec{{ID: "one", Kind: "ollama", Base: server.URL, Models: []string{labModel}}}}
	if err := a.store.configureServices(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	path := "providers/stream"
	input := obj{"choice": choice{"one", labModel}}
	a.call("read", Demo, path, input, 403, nil)
	a.call("jade", Demo, path, obj{"choice": input["choice"], "prompt": "PRIVATE_INPUT"}, 400, nil)
	a.call("teal", Demo, path, input, 400, nil)
	raw := a.call("jade", Demo, path, input, 200, nil)
	if strings.Contains(raw, "transfer_") || strings.Contains(raw, "established") || !strings.Contains(raw, `"chunks":2`) || !strings.Contains(raw, `"verified":true`) || strings.Count(raw, "\n") != 3 {
		t.Fatal("stream exposed raw model text or omitted verification")
	}
	a.call("jade", Demo, path, input, 400, nil)
	var count int
	if err := a.store.DB.QueryRow("SELECT count(*) FROM audit WHERE actor='jade' AND action='providers/stream'").Scan(&count); err != nil || count != 1 {
		t.Fatal("uncommitted trial in audit")
	}
}
